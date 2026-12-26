// Package lanerec is the small part of a lane that its hooks share with the commands that make
// it: the lane's record, and the names of the journal entries lanes write. It imports
// nothing of the board or the GitHub App, because the hooks run inside a lane, which holds no
// credential.
//
// A lane's agent controls everything in its worktree, so nothing that constrains the lane is
// read from there. The authoritative record is in the state directory, beside the journal
// ($XDG_STATE_HOME/hyperion/<project>/<item>.lane.json); .hyperion/lane.json in the worktree
// is a copy for people and tools to read, and a hint at best.
package lanerec

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

// Dir is the directory in a lane's worktree that holds Hyperion's files for it. It ignores
// itself, so nothing in it is ever committed.
const Dir = ".hyperion"

// The files a lane keeps in the state directory, beside its journal, as extensions of
// journal.File: the record, the harness settings, and any pending review payload
// (docs/adapter.md, "A lane's files").
const (
	StateExt    = ".lane.json"
	SettingsExt = ".settings.json"
	ReviewExt   = ".review.json"
	// ConfigExt is the lane's private Claude Code config directory (docs/adr/0021-lane-private-claude-config.md):
	// a directory, not a file, which RemoveState removes whole.
	ConfigExt = ".claude"
)

// FileReviewReply is the file a lane writes inside .hyperion/ with its point-by-point reply
// to a reviewer's requested changes; hyp push posts it as an App comment and removes it.
const FileReviewReply = "review-reply.md"

// FilePRSummary is the file a lane writes inside .hyperion/ to say what it changed, for the
// person who reviews it; hyp push opens the pull request's body with it.
const FilePRSummary = "pr-summary.md"

// Info describes a lane. It is what `hyp claim` prints for lane.lua, and what a lane's hooks
// read back from the state directory to find their project, item and project root.
type Info struct {
	Project    string `json:"project"` // the adapter's project.name: the journal's directory
	Item       string `json:"item"`    // the board item's ID: the journal's file
	Title      string `json:"title"`
	Ref        string `json:"ref"` // owner/name#12
	URL        string `json:"url"`
	Lane       string `json:"lane"` // the slot, "1" to max_lanes
	Size       string `json:"size,omitempty"`
	Branch     string `json:"branch"`
	Base       string `json:"base"`
	Root       string `json:"root"`                 // absolute path of the project's main checkout: where the adapter is read from
	Worktree   string `json:"worktree"`             // absolute path
	Brief      string `json:"brief"`                // absolute path of .hyperion/brief.md
	Settings   string `json:"settings"`             // absolute path of the harness hook settings, in the state directory; "" for a harness with none
	ConfigDir  string `json:"config_dir,omitempty"` // absolute path of a Claude Code lane's private config directory, in the state directory; "" for any other lane
	Session    string `json:"session"`              // the harness session ID, a UUID
	Harness    string `json:"harness"`              // claude or agy
	Model      string `json:"model"`
	ModelClass string `json:"model_class,omitempty"` // small, medium, large, or pinned
	Effort     string `json:"effort,omitempty"`      // the --effort level a Claude Code lane runs at; "" when none was asked for
	Routed     bool   `json:"routed,omitempty"`      // true when claimed via opt-in model-class routing (model=auto or [models] route = true)
	Mode       string `json:"mode,omitempty"`        // "operator" for a lane the operator's own session works (hyp claim --self); "" for one the foreman launches
	Habits     string `json:"habits,omitempty"`      // "on" or "off": whether the brief carries the habit block, fixed at the claim; "" for a lane claimed before it existed
	Runner     string `json:"runner,omitempty"`      // RunnerHeadless for a lane whose turns run as `claude -p`, fixed at the claim; "" for a pane
	Launch     Launch `json:"launch"`
}

// ModeOperator is Info.Mode of a lane that nothing launches and the foreman leaves alone: the
// session that claimed it works it (docs/adapter.md, "Claiming a lane").
const ModeOperator = "operator"

// Model classes recorded on a lane record and its journal entries.
const (
	ModelClassSmall  = "small"
	ModelClassMedium = "medium"
	ModelClassLarge  = "large"
	ModelClassPinned = "pinned"
)

// RunnerHeadless is Info.Runner of a lane that `hyp lane headless` runs.
const RunnerHeadless = "headless"

// Operator reports whether the lane is operator-run.
func (i Info) Operator() bool { return i.Mode == ModeOperator }

// Launch is how to start the harness in the worktree.
type Launch struct {
	Argv []string          `json:"argv"`
	Env  map[string]string `json:"env"`   // set for the harness
	Drop []string          `json:"unset"` // removed from its environment: a lane holds no GitHub credential
}

// RecordPath is where a worktree's copy of the lane record lives. The agent can change it, so
// it decides nothing.
func RecordPath(worktree string) string { return filepath.Join(worktree, Dir, "lane.json") }

// StatePath is where a lane's authoritative record lives, in the state directory.
func StatePath(jr *journal.Journal, project, item string) (string, error) {
	return jr.File(project, item, StateExt)
}

// WriteState writes the lane's authoritative record, private to the user. It is replaced
// whole, so a claim that reuses an item's name starts clean.
func WriteState(jr *journal.Journal, i Info) error {
	p, err := StatePath(jr, i.Project, i.Item)
	if err != nil {
		return err
	}
	return writePrivate(p, i)
}

// ReadState reads a lane's authoritative record. A lane claimed before records moved to the
// state directory has none.
func ReadState(jr *journal.Journal, project, item string) (Info, error) {
	p, err := StatePath(jr, project, item)
	if err != nil {
		return Info{}, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return Info{}, fmt.Errorf("%w: %s does not exist (a lane claimed before the record moved out of the worktree must be claimed again)", ErrNoState, p)
	}
	if err != nil {
		return Info{}, err
	}
	var i Info
	if err := json.Unmarshal(b, &i); err != nil {
		return Info{}, fmt.Errorf("%s: %w", p, err)
	}
	if i.Project != project || i.Item != item {
		return Info{}, fmt.Errorf("%s names %s/%s, not %s/%s", p, i.Project, i.Item, project, item)
	}
	return i, nil
}

// ConfigDir is where a new lane's private Claude Code config directory goes: the home's
// lanes/, which the lane is not denied, else beside its record while there is no home
// (docs/adr/0037-open-as-an-app.md).
func ConfigDir(jr *journal.Journal, project, item string) (string, error) {
	p, err := jr.File(project, item, ConfigExt) // checks the names
	if err != nil {
		return "", err
	}
	lanes, err := home.LanesDir()
	if err != nil || lanes == "" {
		return p, err
	}
	return filepath.Join(lanes, project, filepath.Base(p)), nil
}

// RemoveState deletes a lane's record, settings, pending review payload and private Claude
// Code config directory from the state directory; a lane that is finished needs none of them.
// Files already gone are not an error. It also clears the project's old temporary files.
func RemoveState(jr *journal.Journal, project, item string) error {
	var first error
	if p, err := jr.File(project, item, StateExt); err == nil {
		removeOldTemps(filepath.Dir(p))
	}
	// The private config directory is in one of two places (ConfigDir), by when the lane was
	// claimed.
	old, err := jr.File(project, item, ConfigExt)
	if err != nil {
		first = err
	} else if err := os.RemoveAll(old); err != nil {
		first = err
	}
	if p, err := ConfigDir(jr, project, item); err != nil && first == nil {
		first = err
	} else if err == nil && p != old {
		if err := os.RemoveAll(p); err != nil && first == nil {
			first = err
		}
	}
	for _, ext := range []string{StateExt, SettingsExt, ReviewExt} {
		p, err := jr.File(project, item, ext)
		if err == nil {
			err = os.Remove(p)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) && first == nil {
			first = err
		}
	}
	return first
}

// WriteFilePrivate writes b to path with mode 0600 whether or not the file existed. It writes
// beside path and renames over it, so a reader sees the old file or the new one, never part of
// one, and a failed write leaves the old one.
func WriteFilePrivate(path string, b []byte) error {
	return writeWhole(path, b, 0o600)
}

// TempPattern matches the name of the temporary file a write makes beside its target. A
// process killed during the write leaves it. It must not end in an extension that readers of
// the state directory look for.
const TempPattern = ".write-*.tmp"

// tempMaxAge is how old a temporary file must be to count as left over: a younger one may
// belong to a write in progress.
const tempMaxAge = time.Hour

// removeOldTemps removes the left-over temporary files in dir. It is housekeeping, so what it
// cannot read or remove it leaves for the next time.
func removeOldTemps(dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if ok, _ := filepath.Match(TempPattern, e.Name()); !ok || !e.Type().IsRegular() {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > tempMaxAge {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// writeWhole replaces path with b in one step, leaving it with mode.
func writeWhole(path string, b []byte, mode fs.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), TempPattern)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // a no-op once renamed
	err = f.Chmod(mode)       // whatever the umask
	if err == nil {
		_, err = f.Write(b)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func writePrivate(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteFilePrivate(path, append(b, '\n'))
}

// Save writes both copies of a lane's record: the state directory's, which decides, and the
// worktree's, which is for reading.
func Save(jr *journal.Journal, i Info) error {
	if err := checkWorktree(i); err != nil {
		return err
	}
	if err := WriteState(jr, i); err != nil {
		return err
	}
	return WriteRecord(i)
}

// ErrWorktree means a lane record names no absolute worktree. A relative path would be
// written under the process's working directory, wherever that happens to be.
var ErrWorktree = errors.New("lane record needs an absolute worktree path")

func checkWorktree(i Info) error {
	if !filepath.IsAbs(i.Worktree) {
		return fmt.Errorf("%w: %s/%s has %q", ErrWorktree, i.Project, i.Item, i.Worktree)
	}
	return nil
}

// WriteRecord writes the lane's .hyperion directory skeleton and the worktree's copy of
// lane.json. It refuses a record whose worktree is empty or relative.
func WriteRecord(i Info) error {
	if err := checkWorktree(i); err != nil {
		return err
	}
	d := filepath.Join(i.Worktree, Dir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(d, ".gitignore"), []byte("*\n"), 0o644); err != nil {
		return err
	}
	b, err := json.MarshalIndent(i, "", "  ")
	if err != nil {
		return err
	}
	return writeWhole(RecordPath(i.Worktree), append(b, '\n'), 0o644)
}

// ErrNoLane means the directory is not in a lane's worktree.
var ErrNoLane = errors.New("not in a lane: no lane record names a worktree above this directory")

// ErrNoState means the state directory holds no record for the lane.
var ErrNoState = errors.New("no lane record in the state directory")

// FindState finds the lane whose worktree holds dir, for a caller that has only a directory.
// It looks through the state directory's records for the one whose worktree is dir or the
// nearest directory above it, and reads nothing from the worktree: the agent can edit or
// delete the worktree's lane.json, and that must change nothing. The records of lanes that
// are finished are removed (`lane done`), so the search covers the lanes still held.
func FindState(jr *journal.Journal, dir string) (Info, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return Info{}, err
	}
	if r, err := filepath.EvalSymlinks(d); err == nil {
		d = r
	}
	byWorktree := map[string]Info{}
	projects, err := os.ReadDir(jr.Root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Info{}, err
	}
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(jr.Root, p.Name()))
		for _, f := range files {
			if !strings.HasSuffix(f.Name(), StateExt) || f.IsDir() {
				continue
			}
			b, err := os.ReadFile(filepath.Join(jr.Root, p.Name(), f.Name()))
			var i Info
			if err != nil || json.Unmarshal(b, &i) != nil || i.Worktree == "" {
				continue
			}
			byWorktree[canonDir(i.Worktree)] = i
		}
	}
	for {
		if i, ok := byWorktree[d]; ok {
			return i, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return Info{}, ErrNoLane
		}
		d = parent
	}
}

func canonDir(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// FindRecord walks up from dir to the worktree root (the first directory holding .git) and
// reads the worktree's copy of the lane record. That copy is the agent's to edit: nothing
// that decides may use it. FindState and ReadState read the state directory instead.
func FindRecord(dir string) (Info, error) {
	i, _, err := findRecord(dir)
	return i, err
}

func findRecord(dir string) (Info, string, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return Info{}, "", err
	}
	for {
		b, err := os.ReadFile(RecordPath(d))
		switch {
		case err == nil:
			var i Info
			if err := json.Unmarshal(b, &i); err != nil {
				return Info{}, "", fmt.Errorf("%s: %w", RecordPath(d), err)
			}
			return i, d, nil
		case !errors.Is(err, fs.ErrNotExist):
			return Info{}, "", err
		}
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return Info{}, "", ErrNoLane
		}
		parent := filepath.Dir(d)
		if parent == d {
			return Info{}, "", ErrNoLane
		}
		d = parent
	}
}

// The journal entry kinds lanes write (docs/plan.md, "Memory"). The brief reads them back.
const (
	KindClaim           = "claim"               // a lane was claimed: worktree, branch, session, harness, model, model_class, size, usage snapshot, and mode "operator" for an operator-run lane
	KindClaimAborted    = "claim_aborted"       // a claim failed after it began, and its worktree was taken back
	KindContextRefused  = "context_refused"     // a claim refused because agent-context files differed from the default branch, lacked provenance, or could not be verified
	KindContextGated    = "context_gated"       // hyp push gated a pull request whose diff touched agent-context files: sha, branch, pr, url, files, label (or label_error)
	KindVerifyFailed    = "verify_failed"       // the Stop hook ran the verify command and it did not pass: try, output, and the verdict (state fail or blocked, sha, dirty)
	KindVerifyPassed    = "verify_passed"       // ...and it passed: try, command, and the verdict (state pass, sha, dirty)
	KindFailure         = "failure"             // a try budget ran out: reason, output
	KindWake            = "wake"                // the foreman woke the lane: reason
	KindLockBroken      = "lock_broken"         // a claim deleted a stale claim lock on GitHub and took the item: ref, host, since, age_seconds
	KindLockReleaseFail = "lock_release_failed" // deleting a claim lock failed, at `lane done` or when a claim was undone: ref, error; `lane done` can be run again
	KindLockReleased    = "lock_released"       // a rerun of `lane done` deleted the claim lock a failed delete had left: ref
	KindClose           = "close"               // `lane done` finished: the lane is free; carries harness, model, model_class, ci_attempts, wakes, turns, plus usage snapshot and measured cost when snapshots are present

	// The foreman's own entries (docs/adapter.md, "The foreman").
	KindPush            = "push"             // hyp push put a head commit on GitHub: sha, pr, url, and reviewers or review_error when review was wanted
	KindPushFailed      = "push_failed"      // hyp push failed in a lane: error
	KindPrePRFailed     = "pre_pr_failed"    // commands.pre_pr failed in hyp push, so nothing was pushed: sha, branch, command, exit, timed_out, reason, output
	KindPrePRSkipped    = "pre_pr_skipped"   // hyp push did not run commands.pre_pr, which had already passed at the head: sha, command, relied_on (time, kind, source)
	KindAutoMerge       = "automerge"        // hyp automerge armed auto-merge on a lane's pull request: pr, method, already
	KindAutoMergeFailed = "automerge_failed" // hyp automerge failed to arm auto-merge on a lane's pull request: pr, error
	KindRebase          = "rebase"           // hyp rebase moved the branch onto the default branch and pushed it: onto, from, sha
	KindRebaseFailed    = "rebase_failed"    // hyp rebase did not finish and the branch is as it was: failure_kind, reason, output, files
	KindRebaseStarted   = "rebase_started"   // hyp rebase --for-conflict began, so the foreman does not ask again at this head: from
	KindCISeen          = "ci_seen"          // the foreman first saw a head commit it has no push for: sha
	KindNeedsYou        = "needs_you"        // the item went to Needs you: failure kind, reason, previous_status, whether the issue got its line
	KindReport          = "report"           // the lane called `hyp lane report` because it is blocked: reason (one line, capped); Needs you follows
	KindOverride        = "override"         // the operator lifted a Needs you with `hyp lane override` (ADR 0024): reason, gate, head (SHA of the lane's branch), from, to; a say follows
	KindRuling          = "ruling"           // the operator answered a ruling: question, answer, from_status, to_status
	KindFollowUp        = "follow_up"        // the operator answered a follow-up of the item's lane: id, act ("added" or "dropped"), draft
	KindReview          = "review_requested" // CI is green and the item went to In review: pr
	KindReviewWake      = "review_wake"      // the foreman woke the lane for a reviewer's CHANGES_REQUESTED review: review_id, pr, author, head, round, body, comments
	KindParked          = "parked"           // the lane hit a harness usage limit: pool, harness, reset_at, reason, screen_hash
	KindResumed         = "resumed"          // the foreman resumed a parked lane after its reset: pool, reset_at
	KindReviewerPassed  = "reviewer_passed"  // the tier M reviewer read a head commit and found nothing blocking: sha, harness, model, source, findings (non-blocking), nits
	KindReviewerBlocked = "reviewer_blocked" // ...and found blocking findings: sha, harness, model, source, round, spec, standards, nits, summary
	KindReviewerSkipped = "reviewer_skipped" // ...or did not run: sha and why (not_built, pool_low, weekly_cap, down, timeout, over_budget, error, invalid, too_large), with detail
	KindEscalate        = "escalate"         // the foreman escalated a routed lane one model class up: from_class, to_class, from_model, to_model, failure_kind, reason
)

// The verdict states of one verify run. The Stop hook writes pass, fail and blocked as the
// state field of its verify_passed and verify_failed entries, beside the sha it ran at.
// NotVerified is never written: it is what VerdictAt says of a commit with no run.
const (
	VerdictPass        = "pass"         // the command ran and exited 0
	VerdictFail        = "fail"         // the command ran and exited non-zero
	VerdictBlocked     = "blocked"      // the command could not run: no command, timeout, a broken environment
	VerdictNotVerified = "not_verified" // no run at that commit, or only a run over a dirty tree
)

// VerdictAt is the verdict of the latest verify run at the commit sha: its state, or
// VerdictNotVerified when there is no run at that commit, sha is empty, or the latest run was
// over a dirty tree or a head that moved (it checked something other than the commit).
func VerdictAt(entries []journal.Entry, sha string) string {
	if sha == "" {
		return VerdictNotVerified
	}
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Kind != KindVerifyPassed && e.Kind != KindVerifyFailed {
			continue
		}
		if strField(e.Fields, "sha") != sha {
			continue
		}
		if dirty, _ := e.Fields["dirty"].(bool); dirty {
			return VerdictNotVerified
		}
		switch st := strField(e.Fields, "state"); st {
		case VerdictPass, VerdictFail, VerdictBlocked:
			return st
		}
		return VerdictNotVerified
	}
	return VerdictNotVerified
}

// MaxVerifyTries is how many times the Stop hook runs the verify command before a turn
// ends as failed.
const MaxVerifyTries = 2

// RunSummary captures the model identity and activity counts of one lane run (from its
// latest claim through close): harness, model, model_class (or "pinned"), CI attempts,
// wakes and turns.
type RunSummary struct {
	Harness    string `json:"harness,omitempty"`
	Model      string `json:"model,omitempty"`
	ModelClass string `json:"model_class,omitempty"`
	CIAttempts int    `json:"ci_attempts"`
	Wakes      int    `json:"wakes"`
	Turns      int    `json:"turns"`
}

// SummarizeRun computes a RunSummary for the lane's latest run (from its latest claim entry
// up to close or claim_aborted). Each push counts as a CI attempt, as does any ci_seen for a
// commit SHA not already pushed; each wake and review_wake counts as a wake (usage-limit
// parks and resumes are not wakes); turns counts the initial turn from claim plus each wake,
// or completed Stop-hook turns (verify_passed and verify failures) when higher.
func SummarizeRun(entries []journal.Entry) RunSummary {
	start := -1
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Kind == KindClaim {
			start = i
			break
		}
	}
	if start < 0 {
		return RunSummary{}
	}
	claim := entries[start]
	out := RunSummary{
		Harness:    strField(claim.Fields, "harness"),
		Model:      strField(claim.Fields, "model"),
		ModelClass: strField(claim.Fields, "model_class"),
	}
	if out.ModelClass == "" && out.Model != "" {
		out.ModelClass = ModelClassPinned
	}
	seenSHAs := map[string]bool{}
	verifyEnds := 0
	escalations := 0
	for _, e := range entries[start+1:] {
		if e.Kind == KindClose || e.Kind == KindClaimAborted {
			break
		}
		switch e.Kind {
		case KindEscalate:
			escalations++
			if m := strField(e.Fields, "to_model"); m != "" {
				out.Model = m
			} else if m := strField(e.Fields, "model"); m != "" {
				out.Model = m
			}
			if c := strField(e.Fields, "to_class"); c != "" {
				out.ModelClass = c
			} else if c := strField(e.Fields, "model_class"); c != "" {
				out.ModelClass = c
			}
		case KindPush:
			out.CIAttempts++
			if sha := strField(e.Fields, "sha"); sha != "" {
				seenSHAs[sha] = true
			}
		case KindCISeen:
			sha := strField(e.Fields, "sha")
			if sha == "" || !seenSHAs[sha] {
				out.CIAttempts++
				if sha != "" {
					seenSHAs[sha] = true
				}
			}
		case KindWake, KindReviewWake:
			out.Wakes++
		case KindVerifyPassed:
			verifyEnds++
		case KindFailure:
			// Verify failures end a Stop-hook turn and carry no failure_kind or head;
			// CI failures carry failure_kind and head and do not end a harness turn.
			if strField(e.Fields, "failure_kind") == "" && strField(e.Fields, "head") == "" {
				verifyEnds++
			}
		}
	}
	out.Turns = 1 + out.Wakes + escalations
	if verifyEnds > out.Turns {
		out.Turns = verifyEnds
	}
	return out
}

// ApplyFields writes the summary's fields onto a journal entry's Fields map (such as a
// lane's close entry).
func (s RunSummary) ApplyFields(fields map[string]any) {
	if fields == nil {
		return
	}
	if s.Harness != "" {
		fields["harness"] = s.Harness
	}
	if s.Model != "" {
		fields["model"] = s.Model
	}
	if s.ModelClass != "" {
		fields["model_class"] = s.ModelClass
	}
	fields["ci_attempts"] = s.CIAttempts
	fields["wakes"] = s.Wakes
	fields["turns"] = s.Turns
}

func strField(fields map[string]any, key string) string {
	if fields == nil {
		return ""
	}
	s, _ := fields[key].(string)
	return strings.TrimSpace(s)
}
