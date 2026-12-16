package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

const laneUsage = `  gh-hyperion lane done [-C dir] [--force] [--json] <item>
      Finishes a lane. Runs the adapter's commands.cleanup in the lane's worktree, removes
      the worktree (git refuses one with uncommitted work; --force removes it anyway, and
      goes on past a failed cleanup or a lane this host has no record of), deletes the
      local branch when the lane's pull request merged at its tip or it has no commits
      beyond the base (anything else stays and says why; never force-deleted, never touches
      a remote branch), appends a "close" line to the journal, and clears the item's Lane
      on the board, which frees the slot. It can be run again: a step already done is
      skipped. It does not move the item: after a merge, run "board move <item> done" too
      (the foreman's close step does both).
      Exit 0 on success, 1 on a refusal or error, 2 on bad usage.
  gh-hyperion lane record [-C dir] <item>
      Prints a claimed lane's record as JSON, from the state directory: what rex/lane.lua
      reopens a lane from (the command, the variables to remove, the settings). <item> is
      the board item's ID. Never reads the worktree, which the agent controls.`

// cleanupWait bounds the adapter's cleanup command.
const cleanupWait = 10 * time.Minute

func laneCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "record" {
		return laneRecordCmd(args[1:], stdout, stderr)
	}
	if len(args) == 0 || args[0] != "done" {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	var dir string
	var force, asJSON bool
	fs := flag.NewFlagSet("lane done", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.BoolVar(&force, "force", false, "remove a worktree with changes, and go on past a failed cleanup")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args[1:])
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupWait+3*time.Minute)
	defer cancel()
	res, err := doLaneDone(ctx, dir, rest[0], force, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "lane done:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "lane done", res)
	}
	for _, s := range res.Steps {
		fmt.Fprintln(stdout, s)
	}
	return 0
}

// laneRecordCmd prints a lane's record from the state directory.
func laneRecordCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	fs := flag.NewFlagSet("lane record", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "lane record:", err)
		return 1
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "lane record:", err)
		return 1
	}
	rec, err := lane.ReadState(jr, a.Project.Name, rest[0])
	if err != nil {
		fmt.Fprintln(stderr, "lane record:", err)
		return 1
	}
	return printJSON(stdout, stderr, "lane record", rec)
}

// doneResult says what `lane done` did.
type doneResult struct {
	Item          string   `json:"item"`
	Branch        string   `json:"branch,omitempty"`
	BranchDeleted bool     `json:"branch_deleted,omitempty"`
	Worktree      string   `json:"worktree,omitempty"`
	Steps         []string `json:"steps"` // one line per step, done or skipped
}

func doLaneDone(ctx context.Context, dir, ref string, force bool, stderr io.Writer) (doneResult, error) {
	a, adapterPath, err := loadProject(dir)
	if err != nil {
		return doneResult{}, err
	}
	repo := lane.Repo{Dir: filepath.Dir(adapterPath)}
	t, err := openTracker(ctx, a)
	if err != nil {
		return doneResult{}, err
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return doneResult{}, err
	}
	item, err := board.Find(items, ref)
	if err != nil {
		return doneResult{}, err
	}
	jr, err := journal.New("")
	if err != nil {
		return doneResult{}, err
	}
	entries, err := jr.Read(a.Project.Name, item.ID)
	if err != nil {
		return doneResult{}, err
	}
	res := doneResult{Item: item.ID}
	step := func(format string, args ...any) { res.Steps = append(res.Steps, fmt.Sprintf(format, args...)) }

	claim, open := openClaim(entries)
	base := a.Project.Base
	switch {
	case open:
		res.Worktree, _ = claim.Fields["worktree"].(string)
		res.Branch, _ = claim.Fields["branch"].(string)
		if b, _ := claim.Fields["base"].(string); b != "" {
			base = b
		}
	case item.Lane == "":
		return doneResult{}, fmt.Errorf("%s is in no lane", lane.Describe(item))
	case !hasClaim(entries) && !force:
		return doneResult{}, fmt.Errorf("%s holds lane %s, but this host has no record of claiming it; the lane may run on another host. --force frees the lane without touching any worktree", lane.Describe(item), item.Lane)
	}

	if res.Worktree != "" {
		root := repo.Dir
		if rec, err := lane.ReadState(jr, a.Project.Name, item.ID); err == nil && rec.Root != "" {
			root = rec.Root
		}
		if err := finishWorktree(ctx, a.Commands.Cleanup, root, a.Project.Name, item.ID, repo, &res, force, step, stderr); err != nil {
			return doneResult{}, err
		}
	}
	if res.Branch != "" {
		finishBranch(ctx, repo, item, entries, base, &res, step, stderr)
	}
	if open {
		if _, err := jr.Append(a.Project.Name, item.ID, lane.KindClose, map[string]any{
			"worktree": res.Worktree, "branch": res.Branch, "branch_deleted": res.BranchDeleted, "forced": force,
		}); err != nil {
			return doneResult{}, err
		}
		step("journal closed")
		// The record and settings go with the lane; a record left behind would still name its
		// worktree to the hooks, and a later lane of the same item starts from its own.
		if err := lanerec.RemoveState(jr, a.Project.Name, item.ID); err != nil {
			return doneResult{}, fmt.Errorf("the journal is closed, but the lane's record could not be removed (run lane done again): %w", err)
		}
	}
	if item.Lane != "" {
		if _, err := t.SetLane(ctx, item.ID, ""); err != nil {
			return doneResult{}, fmt.Errorf("the worktree is gone and the journal closed, but the lane is still held (run lane done again): %w", err)
		}
		step("lane %s freed", item.Lane)
	} else {
		step("lane already free")
	}
	return res, nil
}

// finishWorktree runs the project's cleanup in a lane's worktree and removes it. A worktree
// that is already gone is skipped, so the command can be run again.
func finishWorktree(ctx context.Context, cleanup, root, project, item string, repo lane.Repo, res *doneResult, force bool, step func(string, ...any), stderr io.Writer) error {
	wt := res.Worktree
	if _, err := os.Stat(wt); err != nil {
		step("worktree %s already gone", wt)
		repo.Git(ctx, "worktree", "prune")
		return nil
	}
	if cleanup != "" {
		expanded, err := adapter.ExpandRoot(cleanup, root)
		if err != nil {
			return fmt.Errorf("commands.cleanup: %w", err)
		}
		out, code, timedOut := hook.Shell(ctx, wt, expanded, []string{
			"HYPERION_PROJECT=" + project, "HYPERION_ITEM=" + item, "HYPERION_BRANCH=" + res.Branch, "HYPERION_WORKTREE=" + wt,
		}, cleanupWait)
		if code != 0 || timedOut {
			why := fmt.Sprintf("exit code %d", code)
			if timedOut {
				why = "it did not finish in " + cleanupWait.String()
			}
			if !force {
				return fmt.Errorf("cleanup `%s` failed (%s); fix it and run again, or use --force:\n%s", expanded, why, out)
			}
			fmt.Fprintf(stderr, "lane done: cleanup `%s` failed (%s); going on, --force:\n%s\n", expanded, why, out)
			step("cleanup failed (%s), forced past", why)
		} else {
			step("cleanup ran: %s", expanded)
		}
	}
	if _, err := os.Stat(wt); err != nil { // a cleanup such as `make clean-worktrees` may remove it itself
		repo.Git(ctx, "worktree", "prune")
		step("worktree %s removed by the cleanup", wt)
		return nil
	}
	if err := repo.RemoveWorktree(ctx, wt, force); err != nil {
		return fmt.Errorf("%w (--force removes a worktree with uncommitted work)", err)
	}
	step("worktree %s removed", wt)
	return nil
}

// prReadPerms is the narrowest GitHub App permission set that reads a pull request's state
// and head commit.
var prReadPerms = map[string]string{"pull_requests": "read", "metadata": "read"}

const prHeadQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      state
      headRefOid
    }
  }
}`

// finishBranch deletes the lane's local branch only when it has no commits beyond base or
// its pull request merged with its head at the branch's tip. Anything else is kept with a
// reason. Never force-deletes, never touches a remote branch.
func finishBranch(ctx context.Context, repo lane.Repo, item board.Item, entries []journal.Entry, base string, res *doneResult, step func(string, ...any), stderr io.Writer) {
	branch := res.Branch
	chk := lane.BranchCheck{
		Base:     base,
		Exists:   repo.BranchExists(ctx, branch),
		PRNumber: foreman.PRNumber(entries),
	}
	if chk.Exists {
		chk.Tip, chk.TipErr = repo.BranchTip(ctx, branch)
		chk.Ahead, chk.AheadErr = repo.CommitsAhead(ctx, base, branch)
		if (chk.AheadErr != nil || chk.Ahead > 0) && chk.PRNumber > 0 && chk.TipErr == nil {
			chk.PR, chk.PRErr = fetchBranchPR(ctx, repo, item, entries, base, chk.PRNumber, stderr)
		}
	}
	d := lane.DecideBranch(chk)
	if d.Gone {
		step("branch %s %s", branch, d.Reason)
		return
	}
	if !d.Delete {
		step("branch %s kept (%s)", branch, d.Reason)
		return
	}
	if err := repo.DeleteBranchAt(ctx, branch, chk.Tip); err != nil {
		step("branch %s kept (could not delete: %v)", branch, err)
		return
	}
	res.BranchDeleted = true
	step("branch %s deleted (%s)", branch, d.Reason)
}

func fetchBranchPR(ctx context.Context, repo lane.Repo, item board.Item, entries []journal.Entry, base string, number int, stderr io.Writer) (*lane.BranchPR, error) {
	owner, name, ok := prRepo(ctx, repo, item, entries, base, number)
	if !ok {
		return nil, fmt.Errorf("cannot determine repository")
	}
	gh, err := openGitHub(ctx, owner, name, prReadPerms, stderr)
	if err != nil {
		return nil, err
	}
	defer gh.Close()
	var data struct {
		Repository *struct {
			PullRequest *struct {
				State      string `json:"state"`
				HeadRefOid string `json:"headRefOid"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	vars := map[string]any{"owner": owner, "name": name, "number": number}
	if err := gh.GraphQL(ctx, prHeadQuery, vars, &data); err != nil {
		return nil, err
	}
	if data.Repository == nil || data.Repository.PullRequest == nil {
		return nil, nil
	}
	pr := data.Repository.PullRequest
	return &lane.BranchPR{Number: number, State: pr.State, Head: pr.HeadRefOid}, nil
}

// prRepo finds the owner/name of the repository holding the lane's pull request: from the
// push entry's URL first (handles cross-repo boards), else the item's repository, else the
// project's remote.
func prRepo(ctx context.Context, repo lane.Repo, item board.Item, entries []journal.Entry, base string, number int) (owner, name string, ok bool) {
	run := foreman.Run(entries)
	for i := len(run) - 1; i >= 0; i-- {
		if run[i].Kind == lanerec.KindPush {
			if u, _ := run[i].Fields["url"].(string); u != "" {
				if o, n, num, err := watch.ParseRef(u); err == nil && o != "" && num == number {
					return o, n, true
				}
			}
		}
	}
	if o, n, ok := strings.Cut(item.Repo, "/"); ok && o != "" && n != "" {
		return o, n, true
	}
	if rem, err := repo.Remote(ctx, base); err == nil && rem.Owner != "" && rem.Repo != "" {
		return rem.Owner, rem.Repo, true
	}
	return "", "", false
}

// hasClaim reports whether the journal holds any claim.
func hasClaim(entries []journal.Entry) bool {
	for _, e := range entries {
		if e.Kind == lane.KindClaim {
			return true
		}
	}
	return false
}
