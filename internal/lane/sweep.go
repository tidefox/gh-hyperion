package lane

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
)

// SweepPR is a pull request for a head branch, as GitHub reports it.
type SweepPR struct {
	Number    int    `json:"number"`
	State     string `json:"state"` // "OPEN", "CLOSED", "MERGED" (case-insensitive)
	Head      string `json:"head"`  // head commit SHA
	URL       string `json:"url,omitempty"`
	CrossRepo bool   `json:"cross_repo,omitempty"`
}

// SweepOptions configures Repo.Sweep.
type SweepOptions struct {
	// WorkDir is the directory the command runs in; its worktree is never a candidate.
	// Defaults to Repo.Dir when empty.
	WorkDir string
	// DefaultBranch is the repository's default branch (e.g. "main"); never a candidate.
	DefaultBranch string
	// ProtectedBranches are additional branch names (such as project.base) that are never
	// candidates for removal or remote-merged listing.
	ProtectedBranches []string
	// Remote is the remote to prune and inspect (default "origin").
	Remote string
	// DryRun reports what would be removed or pruned without modifying git state.
	DryRun bool
	// LookupPRs reads pull requests for a head branch from GitHub. Nil fails closed.
	LookupPRs func(ctx context.Context, branch string) ([]SweepPR, error)
	// RemoteHeads lists live refs/heads/* (branch -> SHA) on the remote. When nil, Sweep
	// uses `git remote prune` and `git ls-remote --heads` directly against Remote.
	RemoteHeads func(ctx context.Context) (map[string]string, error)
	// Lanes are the open lane records of this project on this host, read from the state
	// directory (never from a worktree). A worktree one of them names, on the branch it names,
	// is closed through CloseLane, and Hyperion's own files in its .hyperion directory (see
	// IsOwnFile) do not make it dirty.
	Lanes []Info
	// CloseLane finishes an open lane the way `hyp lane done` does: cleanup, worktree, branch,
	// journal and slot. Sweep calls it only after its own checks pass. Nil treats every
	// worktree as having no lane.
	CloseLane func(ctx context.Context, in Info) (LaneClosed, error)
}

// LaneClosed says what CloseLane did.
type LaneClosed struct {
	BranchDeleted bool     `json:"branch_deleted,omitempty"`
	Steps         []string `json:"steps,omitempty"` // one line per step, as lane done reports them
}

// SweepAction is the outcome for one swept item.
type SweepAction string

const (
	SweepRemoved      SweepAction = "removed"
	SweepWouldRemove  SweepAction = "would remove"
	SweepClosedLane   SweepAction = "closed lane"
	SweepWouldClose   SweepAction = "would close lane"
	SweepKept         SweepAction = "kept"
	SweepRemoteMerged SweepAction = "remote-merged"
	SweepPruned       SweepAction = "pruned"
	SweepWouldPrune   SweepAction = "would prune"
)

// SweepItem describes one branch, worktree, or remote ref evaluated by Sweep.
type SweepItem struct {
	Action   SweepAction `json:"action"`
	Branch   string      `json:"branch,omitempty"`
	Worktree string      `json:"worktree,omitempty"`
	Remote   string      `json:"remote,omitempty"`
	PR       int         `json:"pr,omitempty"`
	Reason   string      `json:"reason,omitempty"`
	Slot     string      `json:"lane,omitempty"` // the slot of a lane that was or would be closed
	Item     string      `json:"item,omitempty"` // the board item of that lane
	Steps    []string    `json:"steps,omitempty"`
}

// SweepSummary counts each outcome in a SweepResult.
type SweepSummary struct {
	Removed      int `json:"removed"`
	Kept         int `json:"kept"`
	RemoteMerged int `json:"remote_merged"`
	Pruned       int `json:"pruned,omitempty"`
	// LanesClosed counts the open lanes among those removed.
	LanesClosed int `json:"lanes_closed,omitempty"`
}

// SweepResult is the full report returned by Repo.Sweep.
type SweepResult struct {
	DryRun   bool         `json:"dry_run,omitempty"`
	Items    []SweepItem  `json:"items"`
	Summary  SweepSummary `json:"summary"`
	Warnings []string     `json:"warnings,omitempty"`
}

// Format writes one line per item and a final summary line to w.
func (res SweepResult) Format(w io.Writer) {
	for _, it := range res.Items {
		switch it.Action {
		case SweepRemoved, SweepWouldRemove:
			if it.Branch != "" && it.Worktree != "" {
				fmt.Fprintf(w, "%s  branch %s and worktree %s (%s)\n", it.Action, it.Branch, it.Worktree, it.Reason)
			} else if it.Branch != "" {
				fmt.Fprintf(w, "%s  branch %s (%s)\n", it.Action, it.Branch, it.Reason)
			}
		case SweepClosedLane, SweepWouldClose:
			fmt.Fprintf(w, "%s %s %s (%s)\n", it.Action, it.Slot, it.Item, it.Reason)
			for _, step := range it.Steps {
				fmt.Fprintf(w, "  %s\n", step)
			}
		case SweepKept:
			if it.Branch != "" && it.Worktree != "" {
				fmt.Fprintf(w, "kept  branch %s and worktree %s (%s)\n", it.Branch, it.Worktree, it.Reason)
			} else if it.Branch != "" {
				fmt.Fprintf(w, "kept  branch %s (%s)\n", it.Branch, it.Reason)
			} else if it.Worktree != "" {
				fmt.Fprintf(w, "kept  worktree %s (%s)\n", it.Worktree, it.Reason)
			}
		case SweepPruned, SweepWouldPrune:
			if it.Worktree != "" {
				fmt.Fprintf(w, "%s  worktree %s (%s)\n", it.Action, it.Worktree, it.Reason)
			} else if it.Remote != "" {
				fmt.Fprintf(w, "%s  remote-ref %s (%s)\n", it.Action, it.Remote, it.Reason)
			}
		case SweepRemoteMerged:
			fmt.Fprintf(w, "remote-merged  %s (%s)\n", it.Remote, it.Reason)
		}
	}
	removeLabel := "removed"
	pruneLabel := "pruned"
	if res.DryRun {
		removeLabel = "would remove"
		pruneLabel = "would prune"
	}
	if res.Summary.Pruned > 0 {
		fmt.Fprintf(w, "summary: %d %s, %d kept, %d remote-merged, %d %s\n",
			res.Summary.Removed, removeLabel, res.Summary.Kept, res.Summary.RemoteMerged, res.Summary.Pruned, pruneLabel)
	} else {
		fmt.Fprintf(w, "summary: %d %s, %d kept, %d remote-merged\n",
			res.Summary.Removed, removeLabel, res.Summary.Kept, res.Summary.RemoteMerged)
	}
}

// DecideSweepPR decides from GitHub pull requests whether a branch at tip may be removed:
// only when no PR for the branch is open and a merged PR's head SHA equals tip.
// A GitHub read error fails closed.
func DecideSweepPR(tip string, prs []SweepPR, lookupErr error) (ok bool, prNum int, reason string) {
	if lookupErr != nil {
		return false, 0, fmt.Sprintf("GitHub read failed: %v", lookupErr)
	}
	var (
		openPR       *SweepPR
		matchedMerge *SweepPR
		otherMerge   *SweepPR
		closedPR     *SweepPR
	)
	for i := range prs {
		pr := &prs[i]
		if pr.CrossRepo {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(pr.State)) {
		case "OPEN":
			if openPR == nil {
				openPR = pr
			}
		case "MERGED":
			if tip != "" && pr.Head != "" && strings.EqualFold(pr.Head, tip) {
				if matchedMerge == nil {
					matchedMerge = pr
				}
			} else if otherMerge == nil {
				otherMerge = pr
			}
		case "CLOSED":
			if closedPR == nil {
				closedPR = pr
			}
		}
	}
	if openPR != nil {
		return false, openPR.Number, fmt.Sprintf("PR open (#%d)", openPR.Number)
	}
	if matchedMerge != nil {
		return true, matchedMerge.Number, fmt.Sprintf("PR #%d merged at %s", matchedMerge.Number, shortHash(tip))
	}
	if otherMerge != nil {
		return false, otherMerge.Number, fmt.Sprintf("unpushed or amended commits (PR #%d merged at %s, local tip %s)",
			otherMerge.Number, shortHash(otherMerge.Head), shortHash(tip))
	}
	if closedPR != nil {
		return false, closedPR.Number, fmt.Sprintf("closed unmerged (PR #%d)", closedPR.Number)
	}
	return false, 0, "no PR"
}

// DeleteBranchExact deletes refs/heads/<branch> only if its current tip still equals
// expectedTip, using git update-ref so a branch that moved after verification is never lost.
func (r Repo) DeleteBranchExact(ctx context.Context, branch, expectedTip string) error {
	if expectedTip == "" {
		return fmt.Errorf("refusing to delete branch %s without a verified tip", branch)
	}
	_, err := Git(ctx, r.Dir, "update-ref", "-d", "refs/heads/"+branch, expectedTip)
	return err
}

// Sweep removes local branches and their worktrees that are clean and whose GitHub pull
// request merged at the exact local tip with no open PR, prunes stale worktrees and remote
// refs, and lists (never deletes) remote branches whose PR merged at the remote head.
func (r Repo) Sweep(ctx context.Context, opts SweepOptions) (SweepResult, error) {
	res := SweepResult{DryRun: opts.DryRun}
	remote := opts.Remote
	if remote == "" {
		remote = "origin"
	}
	workDir := opts.WorkDir
	if workDir == "" {
		workDir = r.Dir
	}

	wts, err := r.listWorktreeInfos(ctx, workDir)
	if err != nil {
		return res, err
	}

	// Prune stale worktree records whose directories are already missing on disk.
	var prunable []worktreeInfo
	for _, wt := range wts {
		if wt.Prunable && !wt.IsMain && !wt.IsCurrent {
			prunable = append(prunable, wt)
		}
	}
	sort.Slice(prunable, func(i, j int) bool { return prunable[i].Path < prunable[j].Path })
	if !opts.DryRun {
		if err := r.ReleaseClones(ctx); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("releasing removed clones failed: %v", err))
		}
		if _, err := Git(ctx, r.Dir, "worktree", "prune"); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("worktree prune failed: %v", err))
		} else {
			for _, wt := range prunable {
				reason := wt.PruneReason
				if reason == "" {
					reason = "missing directory"
				}
				res.Items = append(res.Items, SweepItem{
					Action:   SweepPruned,
					Worktree: wt.Path,
					Reason:   reason,
				})
				res.Summary.Pruned++
			}
		}
	} else {
		for _, wt := range prunable {
			reason := wt.PruneReason
			if reason == "" {
				reason = "missing directory"
			}
			res.Items = append(res.Items, SweepItem{
				Action:   SweepWouldPrune,
				Worktree: wt.Path,
				Reason:   reason,
			})
			res.Summary.Pruned++
		}
	}

	// Never a candidate: the default branch (and any configured protected base branch),
	// the main checkout, and the worktree the command runs in.
	defaultBranches := map[string]bool{}
	if opts.DefaultBranch != "" {
		defaultBranches[opts.DefaultBranch] = true
	}
	for _, b := range opts.ProtectedBranches {
		if b != "" {
			defaultBranches[b] = true
		}
	}
	if headRef, err := Git(ctx, r.Dir, "symbolic-ref", "--quiet", "refs/remotes/"+remote+"/HEAD"); err == nil {
		if b, ok := strings.CutPrefix(headRef, "refs/remotes/"+remote+"/"); ok && b != "" {
			defaultBranches[b] = true
		}
	}

	skipLocal := map[string]bool{}
	for b := range defaultBranches {
		skipLocal[b] = true
	}

	wtByBranch := map[string]worktreeInfo{}
	var detached []worktreeInfo
	for _, wt := range wts {
		if wt.Prunable {
			continue
		}
		if wt.IsMain || wt.IsCurrent {
			if wt.Branch != "" {
				skipLocal[wt.Branch] = true
			}
			continue
		}
		if wt.Detached {
			detached = append(detached, wt)
			continue
		}
		if wt.Branch != "" {
			if defaultBranches[wt.Branch] {
				continue
			}
			wtByBranch[wt.Branch] = wt
		}
	}

	// Memoize GitHub PR lookups by branch name across local and remote checks.
	type prCacheEntry struct {
		prs []SweepPR
		err error
	}
	prCache := map[string]prCacheEntry{}
	lookupPRs := func(branch string) ([]SweepPR, error) {
		if c, ok := prCache[branch]; ok {
			return c.prs, c.err
		}
		if opts.LookupPRs == nil {
			err := errors.New("no GitHub PR lookup configured")
			prCache[branch] = prCacheEntry{err: err}
			return nil, err
		}
		prs, err := opts.LookupPRs(ctx, branch)
		prCache[branch] = prCacheEntry{prs: prs, err: err}
		return prs, err
	}

	// An open lane is matched by the worktree its record names and the branch it names.
	laneByWT := map[string]Info{}
	if opts.CloseLane != nil {
		for _, in := range opts.Lanes {
			laneByWT[canonicalPath(in.Worktree)] = in
		}
	}

	// Evaluate every candidate local branch (and its linked worktree, if any).
	branches, err := r.listLocalBranches(ctx)
	if err != nil {
		return res, err
	}
	// A lane clone's branch lives in the clone, and its tip there is the one that counts.
	for name, wt := range wtByBranch {
		if !wt.Clone {
			continue
		}
		branches = slices.DeleteFunc(branches, func(b localBranch) bool { return b.name == name })
		branches = append(branches, localBranch{name: name, tip: wt.Head})
	}
	sort.Slice(branches, func(i, j int) bool { return branches[i].name < branches[j].name })
	for _, br := range branches {
		if skipLocal[br.name] {
			continue
		}
		wt, hasWT := wtByBranch[br.name]
		wtPath := ""
		var laneInfo Info
		var laneClosed *LaneClosed
		isLane := false
		if hasWT {
			wtPath = wt.Path
			laneInfo, isLane = laneByWT[wt.Canonical]
			isLane = isLane && laneInfo.Branch == br.name
			if wt.Locked {
				reason := "locked"
				if wt.LockedReason != "" {
					reason = fmt.Sprintf("locked (%s)", wt.LockedReason)
				}
				res.Items = append(res.Items, SweepItem{
					Action:   SweepKept,
					Branch:   br.name,
					Worktree: wtPath,
					Reason:   reason,
				})
				res.Summary.Kept++
				continue
			}
			if clean, dirtyReason := checkWorktreeClean(ctx, wt.Path, isLane); !clean {
				res.Items = append(res.Items, SweepItem{
					Action:   SweepKept,
					Branch:   br.name,
					Worktree: wtPath,
					Reason:   dirtyReason,
				})
				res.Summary.Kept++
				continue
			}
		}

		prs, lookupErr := lookupPRs(br.name)
		ok, prNum, reason := DecideSweepPR(br.tip, prs, lookupErr)
		if !ok {
			res.Items = append(res.Items, SweepItem{
				Action:   SweepKept,
				Branch:   br.name,
				Worktree: wtPath,
				PR:       prNum,
				Reason:   reason,
			})
			res.Summary.Kept++
			continue
		}

		if isLane {
			reason = fmt.Sprintf("pull request #%d merged at tip %s", prNum, shortHash(br.tip))
		}

		if opts.DryRun {
			item := SweepItem{
				Action:   SweepWouldRemove,
				Branch:   br.name,
				Worktree: wtPath,
				PR:       prNum,
				Reason:   reason,
			}
			if isLane {
				item.Action, item.Slot, item.Item = SweepWouldClose, laneInfo.Lane, laneInfo.Item
				res.Summary.LanesClosed++
			}
			res.Items = append(res.Items, item)
			res.Summary.Removed++
			continue
		}

		if hasWT {
			// Verify the branch has not moved before touching the worktree.
			tipRepo := r
			if wt.Clone {
				tipRepo = Repo{Dir: wt.Path}
			}
			curTip, err := tipRepo.BranchTip(ctx, br.name)
			if err != nil {
				res.Items = append(res.Items, SweepItem{
					Action:   SweepKept,
					Branch:   br.name,
					Worktree: wtPath,
					PR:       prNum,
					Reason:   fmt.Sprintf("cannot verify branch tip: %v", err),
				})
				res.Summary.Kept++
				continue
			}
			if !strings.EqualFold(curTip, br.tip) {
				res.Items = append(res.Items, SweepItem{
					Action:   SweepKept,
					Branch:   br.name,
					Worktree: wtPath,
					PR:       prNum,
					Reason:   fmt.Sprintf("unpushed or amended commits (branch moved from %s to %s)", shortHash(br.tip), shortHash(curTip)),
				})
				res.Summary.Kept++
				continue
			}
			if isLane {
				// The same code as `hyp lane done`, and never --force: the checks above are
				// sweep's own, and lane done adds its cleanup, its journal and the slot.
				closed, err := opts.CloseLane(ctx, laneInfo)
				if err != nil {
					res.Items = append(res.Items, SweepItem{
						Action:   SweepKept,
						Branch:   br.name,
						Worktree: wtPath,
						PR:       prNum,
						Reason:   fmt.Sprintf("lane %s %s not closed: %v", laneInfo.Lane, laneInfo.Item, err),
					})
					res.Summary.Kept++
					continue
				}
				laneClosed = &closed
			} else if err := r.RemoveWorktree(ctx, wt.Path, false); err != nil { // never --force
				res.Items = append(res.Items, SweepItem{
					Action:   SweepKept,
					Branch:   br.name,
					Worktree: wtPath,
					PR:       prNum,
					Reason:   fmt.Sprintf("dirty (could not remove worktree: %v)", err),
				})
				res.Summary.Kept++
				continue
			}
		}

		// Delete the branch by update-ref naming the exact tip just verified, unless lane done
		// already deleted it (it does when its own check of the pull request passes).
		if laneClosed != nil && !r.BranchExists(ctx, br.name) {
			// lane done deleted it
		} else if err := r.DeleteBranchExact(ctx, br.name, br.tip); err != nil {
			res.Items = append(res.Items, SweepItem{
				Action: SweepKept,
				Branch: br.name,
				PR:     prNum,
				Reason: fmt.Sprintf("unpushed or amended commits (branch moved or could not delete: %v)", err),
			})
			res.Summary.Kept++
			continue
		}

		item := SweepItem{
			Action:   SweepRemoved,
			Branch:   br.name,
			Worktree: wtPath,
			PR:       prNum,
			Reason:   reason,
		}
		if laneClosed != nil {
			item.Action, item.Slot, item.Item, item.Steps = SweepClosedLane, laneInfo.Lane, laneInfo.Item, laneClosed.Steps
			res.Summary.LanesClosed++
		}
		res.Items = append(res.Items, item)
		res.Summary.Removed++
	}

	// Report detached linked worktrees as kept.
	sort.Slice(detached, func(i, j int) bool { return detached[i].Path < detached[j].Path })
	for _, wt := range detached {
		reason := "detached"
		if wt.Locked {
			if wt.LockedReason != "" {
				reason = fmt.Sprintf("locked (%s), detached", wt.LockedReason)
			} else {
				reason = "locked, detached"
			}
		}
		res.Items = append(res.Items, SweepItem{
			Action:   SweepKept,
			Worktree: wt.Path,
			Reason:   reason,
		})
		res.Summary.Kept++
	}

	// Prune stale remote-tracking refs and list (never delete) merged remote branches.
	if _, err := Git(ctx, r.Dir, "remote", "get-url", remote); err == nil {
		remoteHeads, prunedRefs, err := r.pruneRemote(ctx, remote, opts.DryRun, opts.RemoteHeads)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("remote prune %s failed: %v", remote, err))
		} else {
			pruneAction := SweepPruned
			if opts.DryRun {
				pruneAction = SweepWouldPrune
			}
			for _, name := range prunedRefs {
				res.Items = append(res.Items, SweepItem{
					Action: pruneAction,
					Remote: remote + "/" + name,
					Reason: "gone on " + remote,
				})
				res.Summary.Pruned++
			}
			remoteNames := make([]string, 0, len(remoteHeads))
			for name := range remoteHeads {
				if !defaultBranches[name] {
					remoteNames = append(remoteNames, name)
				}
			}
			sort.Strings(remoteNames)
			for _, name := range remoteNames {
				sha := remoteHeads[name]
				prs, lookupErr := lookupPRs(name)
				ok, prNum, reason := DecideSweepPR(sha, prs, lookupErr)
				if ok {
					res.Items = append(res.Items, SweepItem{
						Action: SweepRemoteMerged,
						Remote: remote + "/" + name,
						PR:     prNum,
						Reason: reason + "; not deleted",
					})
					res.Summary.RemoteMerged++
				}
			}
		}
	}

	return res, nil
}

type worktreeInfo struct {
	Path         string
	Canonical    string
	Head         string
	Branch       string
	Bare         bool
	Detached     bool
	Locked       bool
	LockedReason string
	Prunable     bool
	PruneReason  string
	IsMain       bool
	IsCurrent    bool
	Clone        bool // a lane clone, not a linked worktree
}

func (r Repo) listWorktreeInfos(ctx context.Context, workDir string) ([]worktreeInfo, error) {
	out, err := Git(ctx, r.Dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	currentTop := canonicalPath(workDir)
	if top, err := Git(ctx, workDir, "rev-parse", "--show-toplevel"); err == nil && top != "" {
		currentTop = canonicalPath(top)
	}

	var wts []worktreeInfo
	var cur *worktreeInfo
	flush := func() {
		if cur == nil {
			return
		}
		if len(wts) == 0 {
			cur.IsMain = true
		}
		if currentTop != "" && cur.Canonical == currentTop {
			cur.IsCurrent = true
		}
		wts = append(wts, *cur)
		cur = nil
	}
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			p := strings.TrimPrefix(line, "worktree ")
			cur = &worktreeInfo{Path: p, Canonical: canonicalPath(p)}
		case cur == nil:
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimPrefix(line, "branch ")
			cur.Branch = strings.TrimPrefix(ref, "refs/heads/")
		case line == "bare":
			cur.Bare = true
		case line == "detached":
			cur.Detached = true
		case line == "locked":
			cur.Locked = true
		case strings.HasPrefix(line, "locked "):
			cur.Locked = true
			cur.LockedReason = strings.TrimSpace(strings.TrimPrefix(line, "locked "))
		case line == "prunable":
			cur.Prunable = true
		case strings.HasPrefix(line, "prunable "):
			cur.Prunable = true
			cur.PruneReason = strings.TrimSpace(strings.TrimPrefix(line, "prunable "))
		}
	}
	flush()

	clones, err := r.Clones(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range clones {
		wt := worktreeInfo{Path: p, Canonical: canonicalPath(p), Clone: true}
		wt.IsCurrent = currentTop != "" && wt.Canonical == currentTop
		switch _, err := os.Lstat(p); {
		case errors.Is(err, os.ErrNotExist):
			wt.Prunable = true
		case !IsClone(p):
			continue // whatever is there now is not a lane's: it is left alone
		default:
			if b, err := Git(ctx, p, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
				wt.Branch = b
				wt.Head, _ = Git(ctx, p, "rev-parse", "--verify", "HEAD")
			} else {
				wt.Detached = true
			}
		}
		wts = append(wts, wt)
	}
	return wts, nil
}

type localBranch struct {
	name string
	tip  string
}

func (r Repo) listLocalBranches(ctx context.Context) ([]localBranch, error) {
	out, err := Git(ctx, r.Dir, "for-each-ref", "--format=%(refname:short)%00%(objectname)", "refs/heads")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	var branches []localBranch
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		name, tip, ok := strings.Cut(line, "\x00")
		if !ok || name == "" {
			continue
		}
		branches = append(branches, localBranch{name: name, tip: tip})
	}
	sort.Slice(branches, func(i, j int) bool { return branches[i].name < branches[j].name })
	return branches, nil
}

type remoteTrackingRef struct {
	name    string
	fullRef string
	sha     string
}

func (r Repo) listRemoteTrackingRefs(ctx context.Context, remote string) ([]remoteTrackingRef, error) {
	prefix := "refs/remotes/" + remote + "/"
	out, err := Git(ctx, r.Dir, "for-each-ref", "--format=%(refname)%00%(objectname)%00%(symref)", "refs/remotes/"+remote)
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	var refs []remoteTrackingRef
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\x00")
		if len(parts) < 3 {
			continue
		}
		fullRef, sha, symref := parts[0], parts[1], parts[2]
		if symref != "" {
			continue
		}
		name, ok := strings.CutPrefix(fullRef, prefix)
		if !ok || name == "" || name == "HEAD" {
			continue
		}
		refs = append(refs, remoteTrackingRef{name: name, fullRef: fullRef, sha: sha})
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].name < refs[j].name })
	return refs, nil
}

func (r Repo) pruneRemote(ctx context.Context, remote string, dryRun bool, remoteHeadsFn func(context.Context) (map[string]string, error)) (heads map[string]string, pruned []string, err error) {
	tracking, err := r.listRemoteTrackingRefs(ctx, remote)
	if err != nil {
		return nil, nil, err
	}
	if remoteHeadsFn != nil {
		heads, err = remoteHeadsFn(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, ref := range tracking {
			if _, alive := heads[ref.name]; alive {
				continue
			}
			if !dryRun {
				if _, err := Git(ctx, r.Dir, "update-ref", "-d", ref.fullRef, ref.sha); err != nil {
					return nil, nil, err
				}
			}
			pruned = append(pruned, ref.name)
		}
		sort.Strings(pruned)
		return heads, pruned, nil
	}

	// Default offline/direct path: run `git remote prune` and `git ls-remote --heads`
	// with prompts disabled so it never hangs waiting for credentials.
	args := []string{"remote", "prune"}
	if dryRun {
		args = append(args, "--dry-run")
	}
	args = append(args, remote)
	if _, err := gitNoPrompt(ctx, r.Dir, args...); err != nil {
		return nil, nil, err
	}
	lsOut, err := gitNoPrompt(ctx, r.Dir, "ls-remote", "--heads", remote)
	if err != nil {
		return nil, nil, err
	}
	heads = ParseLSRemoteHeads(lsOut)
	for _, ref := range tracking {
		if _, alive := heads[ref.name]; !alive {
			pruned = append(pruned, ref.name)
		}
	}
	sort.Strings(pruned)
	return heads, pruned, nil
}

// ParseLSRemoteHeads parses `git ls-remote --heads` output into branch -> SHA.
func ParseLSRemoteHeads(out string) map[string]string {
	heads := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if name, ok := strings.CutPrefix(fields[1], "refs/heads/"); ok && name != "" {
			heads[name] = fields[0]
		}
	}
	return heads
}

func gitNoPrompt(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", clonedir.Args(dir, args...)...)
	cmd.Dir = dir
	cmd.Env = append(cleanEnv(os.Environ()), "GIT_TERMINAL_PROMPT=0")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

// CheckWorktreeClean reports whether worktree has no tracked changes, no untracked files,
// no in-progress git operation, and no ignored files other than plain build output.
func CheckWorktreeClean(ctx context.Context, worktree string) (bool, string) {
	return checkWorktreeClean(ctx, worktree, false)
}

// checkWorktreeClean is CheckWorktreeClean. With hasLane, the worktree has an open lane, and
// Hyperion's own files in its .hyperion directory (IsOwnFile) are not work either; any other
// file there is, and is named.
func checkWorktreeClean(ctx context.Context, worktree string, hasLane bool) (bool, string) {
	for _, op := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG"} {
		p, err := Git(ctx, worktree, "rev-parse", "--git-path", op)
		if err != nil {
			return false, fmt.Sprintf("dirty (cannot inspect worktree: %v)", err)
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(worktree, p)
		}
		if _, err := os.Stat(p); err == nil {
			return false, fmt.Sprintf("dirty (git operation in progress: %s)", op)
		}
	}
	out, err := Git(ctx, worktree, "status", "--porcelain=v1", "--untracked-files=all", "--ignored=matching", "-z")
	if err != nil {
		return false, fmt.Sprintf("dirty (cannot read status: %v)", err)
	}
	if out == "" {
		return true, ""
	}
	parts := strings.Split(out, "\x00")
	for i := 0; i < len(parts); i++ {
		entry := parts[i]
		if entry == "" {
			continue
		}
		if len(entry) < 3 || entry[2] != ' ' {
			return false, fmt.Sprintf("dirty (unexpected status %q)", entry)
		}
		xy := entry[:2]
		path := entry[3:]
		if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
			i++
		}
		switch xy {
		case "??":
			return false, fmt.Sprintf("dirty (untracked: %s)", path)
		case "!!":
			if hasLane && (strings.TrimSuffix(path, "/") == Dir || strings.HasPrefix(path, Dir+"/")) {
				stray, err := StrayFile(worktree)
				if err != nil {
					return false, fmt.Sprintf("dirty (cannot read %s: %v)", Dir, err)
				}
				if stray != "" {
					return false, fmt.Sprintf("dirty (ignored file: %s)", stray)
				}
				continue
			}
			if !isPlainBuildOutput(path) {
				return false, fmt.Sprintf("dirty (ignored file: %s)", path)
			}
		default:
			return false, fmt.Sprintf("dirty (uncommitted changes: %s)", path)
		}
	}
	return true, ""
}

var plainBuildDirs = map[string]bool{
	"build":          true,
	"dist":           true,
	"target":         true,
	"out":            true,
	"obj":            true,
	"node_modules":   true,
	"vendor":         true,
	"coverage":       true,
	"__pycache__":    true,
	".pycache":       true,
	".pytest_cache":  true,
	".mypy_cache":    true,
	".ruff_cache":    true,
	".cache":         true,
	".next":          true,
	".nuxt":          true,
	".svelte-kit":    true,
	".turbo":         true,
	".parcel-cache":  true,
	".gradle":        true,
	".zig-cache":     true,
	"zig-out":        true,
	"zig-cache":      true,
	".nyc_output":    true,
	".tox":           true,
	".venv":          true,
	"venv":           true,
	".dart_tool":     true,
	".angular":       true,
	".vite":          true,
	".rollup.cache":  true,
	".webpack":       true,
	"bazel-bin":      true,
	"bazel-out":      true,
	"bazel-testlogs": true,
	"CMakeFiles":     true,
}

var plainBuildExts = map[string]bool{
	".o":            true,
	".obj":          true,
	".a":            true,
	".lib":          true,
	".so":           true,
	".dylib":        true,
	".dll":          true,
	".exe":          true,
	".exe~":         true,
	".test":         true,
	".out":          true,
	".pyc":          true,
	".pyo":          true,
	".pyd":          true,
	".class":        true,
	".jar":          true,
	".war":          true,
	".ear":          true,
	".beam":         true,
	".hi":           true,
	".chi":          true,
	".dyn_hi":       true,
	".dyn_o":        true,
	".rlib":         true,
	".rmeta":        true,
	".d":            true,
	".bc":           true,
	".ll":           true,
	".coverprofile": true,
	".cov":          true,
	".tsbuildinfo":  true,
	".wasm":         true,
	".pdb":          true,
	".ilk":          true,
	".exp":          true,
	".pch":          true,
	".gch":          true,
}

var plainBuildFiles = map[string]bool{
	"coverage.html": true,
	"coverage.txt":  true,
	"coverage.xml":  true,
	"profile.cov":   true,
	".DS_Store":     true,
	"Thumbs.db":     true,
}

// isPlainBuildOutput reports whether an ignored path is plain regenerable build, test, or
// package cache output. Anything else (such as .env, local notes, or .hyperion/) returns
// false so Sweep fails closed and keeps the worktree.
func isPlainBuildOutput(p string) bool {
	s := filepath.ToSlash(p)
	isDir := strings.HasSuffix(s, "/")
	s = strings.Trim(s, "/")
	if s == "" {
		return false
	}
	parts := strings.Split(s, "/")
	dirLimit := len(parts) - 1
	if isDir {
		dirLimit = len(parts)
	}
	for _, seg := range parts[:dirLimit] {
		if plainBuildDirs[seg] || strings.HasSuffix(seg, ".egg-info") || strings.HasSuffix(seg, ".dist-info") {
			return true
		}
	}
	if isDir {
		return false
	}
	base := parts[len(parts)-1]
	if plainBuildFiles[base] {
		return true
	}
	return plainBuildExts[strings.ToLower(filepath.Ext(base))]
}

func canonicalPath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(real)
	}
	return filepath.Clean(abs)
}
