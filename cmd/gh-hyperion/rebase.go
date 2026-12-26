package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/attribution"
	"github.com/tidefox/gh-hyperion/internal/cmdenv"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

const rebaseUsage = `  gh-hyperion rebase [-C dir] [--json] [--for-conflict]
      Brings a lane's branch up to date with the default branch, as Hyperion and never as
      the lane: fetches it (the App, read-only), rebases the branch onto it with the lane's
      hooks off, checks the attribution trailers, runs commands.verify, and pushes with
      --force as the App, leased on what hyp last pushed. Run it only while the lane is
      not working: it refuses when the worktree is dirty or when the lane's last heartbeat
      is recent, or while a push or another rebase of the lane runs. Nothing is left half
      done: on a conflict, a failed verify or a bad trailer, and when it is interrupted or
      terminated before the push, the branch is as it was. It also ends itself, the same way,
      when it runs past every wait and check it may do (at least two hours): that is journaled
      as stopped, and goes to a person. A conflict is not resolved here; the answer names
      its files and what the retry budget says (wake or needs-you), and the foreman acts
      on it. Exit 0 when the branch is up to date or was rebased and pushed, 3 when it
      could not be, 1 on an error, 2 on bad usage. The foreman passes --for-conflict for a
      pull request that conflicts: the start is journaled, so it asks once per head.`

// The outcomes of a rebase, as the JSON answer names them.
const (
	rebaseUpToDate = "up_to_date" // the branch already holds the default branch: nothing was done
	rebaseDone     = "rebased"    // rebased, verified and pushed
	// A rebase that did not finish says why in its kind, which is a failure kind the foreman
	// already knows: conflict and verify_failed can be woken; the rest go to a human.
	kindAttribution = "attribution"  // a commit on the branch breaks the project's attribution rules
	kindRebaseError = "rebase_error" // git failed to rebase, and not over a conflict
	kindStopped     = "stopped"      // the rebase reached its own limit (rebaseLimit): something hangs
)

// errRebaseLimit is the cause a rebase's context is cancelled with at its own limit.
var errRebaseLimit = errors.New("hyp rebase reached its own time limit")

// rebaseLimit is how long one hyp rebase of a's project may run before it ends itself. It is
// over every wait and check a rebase may do within their own limits, so that only a rebase in
// which something hangs reaches it: commands.verify and then the push's commands.pre_pr, each
// for a lane's turn, each first waiting as long for a slot on a host with slots, and a margin
// for the fetch, the rebase, the scans, the push and the pull request. longLimit, the
// foreman's, is worked out from it. A test replaces it.
var rebaseLimit = func(a *adapter.Adapter) time.Duration {
	turn := time.Duration(a.Deadlines.LaneTurnMinutes) * time.Minute
	checks, least := 2*turn, 2*time.Hour
	if a.Host.VerifySlots > 0 {
		checks, least = checks+2*turn, least+2*turn
	}
	return max(least, checks+15*time.Minute)
}

// rebaseResult is what hyp rebase prints with --json.
type rebaseResult struct {
	Outcome string   `json:"outcome"`        // up_to_date, rebased, or "failed"
	Kind    string   `json:"kind,omitempty"` // when failed: conflict, verify_failed, attribution, rebase_error, stopped
	Reason  string   `json:"reason,omitempty"`
	Files   []string `json:"files,omitempty"` // the files a conflict is in
	Branch  string   `json:"branch"`
	Onto    string   `json:"onto,omitempty"` // the default branch's commit
	From    string   `json:"from,omitempty"` // the branch's head before
	Head    string   `json:"head,omitempty"` // the branch's head now (what was pushed)
	// Next is what the retry budget says about a failure of this kind, read-only: "wake" or
	// "needs-you". The foreman records the wake or moves the item; this command does neither.
	Next string `json:"next,omitempty"`
}

const rebaseFailedExit = 3

func rebaseCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("rebase", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "a directory in the lane's worktree")
	asJSON := fs.Bool("json", false, "print JSON")
	forConflict := fs.Bool("for-conflict", false, "journal the start: the foreman's rebase of a conflicting branch")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+rebaseUsage)
		return 2
	}
	// One push or rebase of a lane at a time: hyp tick plans nothing for the lane while it is
	// held.
	release, err := lockLanePush(*dir)
	if err != nil {
		fmt.Fprintln(stderr, "rebase:", err)
		return 1
	}
	defer release()
	// Being stopped (the foreman does so when it ends) ends verify, which runs in a process
	// group of its own, and puts the branch back.
	sig, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	res, err := doRebase(sig, *dir, *forConflict, stdout, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "rebase:", err)
		return 1
	}
	if *asJSON {
		if code := printJSON(stdout, stderr, "rebase", res); code != 0 {
			return code
		}
	} else {
		fmt.Fprintln(stdout, rebaseLine(res))
	}
	if res.Outcome == "failed" {
		return rebaseFailedExit
	}
	return 0
}

func rebaseLine(r rebaseResult) string {
	switch r.Outcome {
	case rebaseUpToDate:
		return fmt.Sprintf("rebase: %s already holds %s", r.Branch, short(r.Onto))
	case rebaseDone:
		return fmt.Sprintf("rebase: %s rebased onto %s and pushed at %s", r.Branch, short(r.Onto), short(r.Head))
	}
	line := fmt.Sprintf("rebase: %s: %s: %s", r.Branch, r.Kind, r.Reason)
	if r.Next != "" {
		line += " (next: " + r.Next + ")"
	}
	return line
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// doRebase is the act. An error is something it could not even attempt, or that left the
// branch to look at (a push that failed is journaled by push); a rebase that was tried and
// did not finish is a result with Outcome "failed", the branch put back as it was and the
// failure journaled for the brief.
//
// The order is the boundary. The fetch and the push hold a token, and no git process that
// reads the lane's config or runs its commands does. The rebase runs with the lane's hooks
// off and no credential in its environment, and so does the verify, which runs code the lane
// wrote; the token is minted only afterwards, inside push.
func doRebase(ctx context.Context, dir string, forConflict bool, stdout, stderr io.Writer) (res rebaseResult, err error) {
	jr, err := journal.New("")
	if err != nil {
		return rebaseResult{}, err
	}
	// The record that decides is the state directory's: the adapter and the verify command
	// are the project's, never read from the worktree the lane controls.
	rec, err := lanerec.FindState(jr, dir)
	if err != nil {
		return rebaseResult{}, fmt.Errorf("%w: hyp rebase acts on a lane's branch", err)
	}
	if rec.Root == "" {
		return rebaseResult{}, errors.New("the lane record has no project root; claim the lane again")
	}
	a, _, err := adapter.Load(rec.Root)
	if err != nil {
		return rebaseResult{}, fmt.Errorf("the adapter cannot be loaded: %w", err)
	}
	verifyCmd, err := adapter.ExpandRoot(a.Commands.Verify, rec.Root)
	if err != nil {
		return rebaseResult{}, fmt.Errorf("commands.verify: %w", err)
	}
	wt := rec.Worktree
	verifyLimit := time.Duration(a.Deadlines.LaneTurnMinutes) * minuteUnit
	// The limit cancels, with a cause, and is not a context deadline: the push inside then
	// journals no failure of its own for a rebase that was stopped, as for a signal.
	limit := rebaseLimit(a)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	timer := time.AfterFunc(limit, func() { cancel(errRebaseLimit) })
	defer timer.Stop()
	// A lane still working is a refusal to try again later, so it is checked before the start
	// is journaled. Whatever ends the attempt after that, the foreman does not repeat it.
	if err := checkLaneIdle(jr, rec, a, clock()); err != nil {
		return rebaseResult{}, err
	}
	// Before anything changes: on a host that sandboxes its lanes, a verify that cannot run in
	// a sandbox does not run, so there is nothing to rebase for.
	verify, err := commandRunner(ctx, a, rec, a.Commands.Verify, nil, func(ctx context.Context, dir, command string, timeout time.Duration) (string, int, bool) {
		return hook.ShellEnv(ctx, dir, command, cmdenv.Adapter(lane.LaneEnv(os.Environ())), timeout)
	})
	if err != nil {
		return rebaseResult{}, needsSandbox(ctx, rec, err)
	}
	g := rebaseGit{wt: wt}
	var from, def, onto, behind string
	var slot map[string]any
	pushed := false
	// Whatever the limit ended, it says nothing about the lane: the failure the ending caused
	// is journaled as a stop, unless the rebased branch is already on GitHub. The branch has
	// been put back by then, or err says that it could not be.
	defer func() {
		if err == nil || pushed || !errors.Is(context.Cause(ctx), errRebaseLimit) {
			return
		}
		if from == "" {
			from, _ = g.run(context.WithoutCancel(ctx), "rev-parse", "HEAD")
		}
		res.From = from
		reason := fmt.Sprintf("hyp rebase did not finish within %s and was stopped, so something hangs: %v", limit, err)
		res, err = failRebase(jr, rec, res, kindStopped, reason, err.Error(), nil, slot)
	}()
	if forConflict {
		from, err := g.run(ctx, "rev-parse", "HEAD")
		if err != nil {
			return rebaseResult{}, err
		}
		if _, err := jr.Append(rec.Project, rec.Item, lanerec.KindRebaseStarted, map[string]any{"from": from}); err != nil {
			return rebaseResult{}, fmt.Errorf("the journal cannot be written: %w", err)
		}
	}
	branch, err := push.Branch(ctx, wt)
	if err != nil {
		return rebaseResult{}, err
	}
	res = rebaseResult{Branch: branch}
	if rec.Branch != "" && branch != rec.Branch {
		return res, fmt.Errorf("the worktree is on %s, but the lane's branch is %s", branch, rec.Branch)
	}
	look := func() error {
		if err := g.ready(ctx); err != nil {
			return err
		}
		if push.Pushed(ctx, wt, branch) == "" {
			return fmt.Errorf("%s has not been pushed by hyp: nothing is out of date yet, and the first push opens its pull request", branch)
		}
		var err error
		if from, err = g.run(ctx, "rev-parse", "HEAD"); err != nil {
			return err
		}
		res.From = from
		if def, err = doFetch(ctx, wt, io.Discard, stderr); err != nil {
			return err
		}
		onto = "refs/remotes/origin/" + def
		if res.Onto, err = g.run(ctx, "rev-parse", "--verify", onto+"^{commit}"); err != nil {
			return err
		}
		behind, err = g.run(ctx, "rev-list", "--count", "HEAD.."+onto)
		return err
	}
	if err := look(); err != nil {
		return res, err
	}
	if behind == "0" {
		res.Outcome, res.Head = rebaseUpToDate, from
		return res, nil
	}

	// The verify slot is taken while the branch is still untouched, so a wait that runs out, or
	// a rebase stopped while it waits, has nothing to put back.
	release, fields, waited, err := takeVerifySlot(ctx, jr, a.Host.VerifySlots, "rebase", "commands.verify", verifyLimit, stderr)
	var se *slotError
	if errors.As(err, &se) {
		if _, jerr := jr.Append(rec.Project, rec.Item, lanerec.KindPushFailed, se.journalFields()); jerr != nil {
			fmt.Fprintln(stderr, "rebase: warning: the journal was not written:", jerr)
		}
	}
	if err != nil {
		return res, err
	}
	defer release()
	slot = fields
	if waited {
		// The lane, the branch and the default branch may all have moved during the wait.
		if err := checkLaneIdle(jr, rec, a, clock()); err != nil {
			return res, err
		}
		if err := look(); err != nil {
			return res, err
		}
		if behind == "0" {
			res.Outcome, res.Head = rebaseUpToDate, from
			return res, nil
		}
	}

	// What puts the branch back must run also when this rebase is being stopped.
	cleanup := context.WithoutCancel(ctx)
	// fail puts the branch back as it was, then records why and what the budget says. A rebase
	// that was stopped says nothing about the lane, so nothing is recorded.
	fail := func(kind, reason, output string, files []string) (rebaseResult, error) {
		if err := g.restore(cleanup, from); err != nil {
			return res, fmt.Errorf("%s (%s), and the branch could not be put back at %s: %w", kind, reason, short(from), err)
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return res, fmt.Errorf("the rebase was stopped: the branch is back at %s", short(from))
		}
		return failRebase(jr, rec, res, kind, reason, output, files, slot)
	}

	if _, err := g.run(ctx, "rebase", onto); err != nil {
		files, _ := g.run(ctx, "diff", "--name-only", "--diff-filter=U")
		list := nonEmptyLines(files)
		if len(list) > 0 {
			reason := fmt.Sprintf("rebasing onto %s conflicts in %s: run `git rebase %s` in the worktree, resolve each file, `GIT_EDITOR=true git rebase --continue`, and end the turn",
				"origin/"+def, strings.Join(list, ", "), "origin/"+def)
			return fail(watch.KindConflict, reason, err.Error(), list)
		}
		return fail(kindRebaseError, "git could not rebase onto origin/"+def, err.Error(), nil)
	}
	if res.Head, err = g.run(ctx, "rev-parse", "HEAD"); err != nil {
		return fail(kindRebaseError, "the rebased head cannot be read", err.Error(), nil)
	}

	// A rebase keeps each commit's message, so trailers survive; the check is that they did.
	if a.Attribution.Enabled {
		commits, err := attribution.Log(wt, onto, "HEAD")
		if err != nil {
			return fail(kindRebaseError, "the rebased commits cannot be read", err.Error(), nil)
		}
		pol := attribution.Policy{BotEmails: a.Attribution.Bots, Trailer: a.Attribution.Trailer}
		if bad := attribution.Check(pol, commits); len(bad) > 0 {
			var lines []string
			for _, v := range bad {
				lines = append(lines, v.String())
			}
			return fail(kindAttribution, fmt.Sprintf("%d commit(s) break the attribution rules after the rebase", len(bad)), strings.Join(lines, "\n"), nil)
		}
	}

	dirtyBefore := worktreeDirty(ctx, wt)
	out, code, timedOut := verify(ctx, wt, verifyCmd, verifyLimit)
	release() // before the push, whose pre_pr takes a slot of its own
	if code != 0 || timedOut {
		why := fmt.Sprintf("exit code %d", code)
		if timedOut {
			why = "it did not finish within " + verifyLimit.String()
		}
		return fail(foreman.KindVerifyFailed, fmt.Sprintf("`%s` fails after rebasing onto origin/%s (%s): run `git rebase origin/%s` to reproduce it, fix it, and end the turn", verifyCmd, def, why, def), out, nil)
	}
	after, aerr := g.run(ctx, "rev-parse", "HEAD")
	dirty := dirtyBefore || worktreeDirty(ctx, wt) || aerr != nil || after != res.Head
	passed := map[string]any{"state": lanerec.VerdictPass, "sha": res.Head, "dirty": dirty, "command": verifyCmd, "source": "rebase"}
	maps.Copy(passed, slot)
	if _, err := jr.Append(rec.Project, rec.Item, lanerec.KindVerifyPassed, passed); err != nil {
		return res, fmt.Errorf("the journal cannot be written, so the verdict at %s is lost: %w", short(res.Head), err)
	}

	// The same push a lane's turn gets, forced and leased on what hyp last pushed. A failed
	// push is journaled by push itself, and the branch goes back so it matches what is on
	// GitHub. A push that landed but whose pull request step failed is on GitHub: the branch
	// stays where it was pushed, or the lane would hold a head older than GitHub's.
	if err := doPush(ctx, wt, true, "", "", false, io.Discard, stderr); err != nil {
		if push.Pushed(cleanup, wt, branch) == res.Head {
			pushed = true
			g.journalRebase(jr, rec, branch, res, stderr)
			return res, fmt.Errorf("the rebased branch was pushed at %s, but the pull request step failed: %w", short(res.Head), err)
		}
		if rerr := g.restore(cleanup, from); rerr != nil {
			err = fmt.Errorf("%w (and the branch could not be put back at %s: %v)", err, short(from), rerr)
		}
		return res, err
	}
	res.Outcome = rebaseDone
	g.journalRebase(jr, rec, branch, res, stderr)
	return res, nil
}

// checkLaneIdle refuses to rebase a lane whose last heartbeat is recent and does not say the
// turn ended. A lane with no heartbeat file (such as a hookless harness) is allowed here;
// hyp tick checks its screen before calling rebase.
func checkLaneIdle(jr *journal.Journal, rec lanerec.Info, a *adapter.Adapter, now time.Time) error {
	b, err := hook.ReadBeat(jr, rec.Project, rec.Item)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("the lane's heartbeat cannot be read: %w", err)
	}
	window := foreman.DefaultFrozen
	if b.Event == "verify_start" {
		if turn := time.Duration(a.Deadlines.LaneTurnMinutes)*time.Minute + 2*time.Minute; turn > window {
			window = turn
		}
	}
	if b.Event == "Stop" || b.IsIdlePrompt() {
		entries, err := jr.Read(rec.Project, rec.Item)
		if err != nil {
			return fmt.Errorf("the lane's journal cannot be read: %w", err)
		}
		if w, ok := lastEntry(entries, lanerec.KindWake); ok && w.Time.After(b.Time) && now.Sub(w.Time) < window {
			return fmt.Errorf("the lane was woken %s ago and has not ended its turn; wait for it to finish before rebasing", foreman.Age(now, w.Time))
		}
		return nil
	}
	if now.Sub(b.Time) < window {
		return fmt.Errorf("the lane appears to be working (last heartbeat %s %s ago); wait for its turn to end before rebasing", b.Event, foreman.Age(now, b.Time))
	}
	return nil
}

// journalRebase records a rebased branch that is on GitHub. A journal that cannot be written
// is a warning: the push is done.
func (g rebaseGit) journalRebase(jr *journal.Journal, rec lanerec.Info, branch string, res rebaseResult, stderr io.Writer) {
	if _, err := jr.Append(rec.Project, rec.Item, lanerec.KindRebase, map[string]any{"branch": branch, "onto": res.Onto, "from": res.From, "sha": res.Head}); err != nil {
		fmt.Fprintln(stderr, "rebase: warning: the journal was not written:", err)
	}
}

// failRebase journals a rebase that did not finish, and says what the budget would answer.
// The entry's reason and output are what `hyp brief` shows a woken lane.
func failRebase(jr *journal.Journal, rec lanerec.Info, res rebaseResult, kind, reason, output string, files []string, slot map[string]any) (rebaseResult, error) {
	res.Outcome, res.Kind, res.Reason, res.Files = "failed", kind, oneLine(reason, 400), files
	res.Head = ""
	fields := map[string]any{"failure_kind": kind, "reason": res.Reason, "output": clipText(output, 6000), "onto": res.Onto, "from": res.From}
	maps.Copy(fields, slot)
	if len(files) > 0 {
		fields["files"] = strings.Join(files, ",")
	}
	if _, err := jr.Append(rec.Project, rec.Item, lanerec.KindRebaseFailed, fields); err != nil {
		return res, fmt.Errorf("%s: %s (the branch is as it was, but the journal was not written: %w)", kind, res.Reason, err)
	}
	if entries, err := jr.Read(rec.Project, rec.Item); err == nil {
		if d, err := foreman.Decide(entries, kind); err == nil {
			res.Next = d.Action
		}
	}
	return res, nil
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// rebaseGit runs git in a lane's worktree the way the rebase needs it: no hook of the lane's
// runs, no editor opens, nothing reads the user's global config, and no credential is in
// the environment.
type rebaseGit struct{ wt string }

// env is the environment for a git process that reads the lane's config: hyp's own with no
// credential in it and no variable that points git elsewhere, and the user's and the
// system's git config left out.
func (g rebaseGit) env(config ...[2]string) []string {
	return push.Env(lane.LaneEnv(os.Environ()), config...)
}

// gitEnv adds to env what a rebase needs: the lane's hooks off, a committer for the commits
// it replays (the committer of the head, since the global config is not read), and no
// editor.
func (g rebaseGit) gitEnv(ctx context.Context) ([]string, error) {
	who, err := push.Git(ctx, g.wt, g.env(), "log", "-1", "--format=%cn%n%ce")
	if err != nil {
		return nil, err
	}
	name, email, _ := strings.Cut(who, "\n")
	env := g.env([2]string{"core.hooksPath", "/dev/null"}, [2]string{"user.name", name}, [2]string{"user.email", email},
		[2]string{"commit.gpgsign", "false"}, [2]string{"rebase.autoStash", "false"})
	return append(env, "GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true"), nil
}

func (g rebaseGit) run(ctx context.Context, args ...string) (string, error) {
	env, err := g.gitEnv(ctx)
	if err != nil {
		return "", err
	}
	return push.Git(ctx, g.wt, env, args...)
}

// ready refuses a worktree the rebase must not start in: one with uncommitted changes to
// tracked files, which the rebase would refuse or carry, or one in the middle of a rebase,
// merge or cherry-pick.
func (g rebaseGit) ready(ctx context.Context) error {
	st, err := g.run(ctx, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return err
	}
	if st != "" {
		return errors.New("the worktree has uncommitted changes; the lane commits its work before Hyperion rebases it")
	}
	for _, name := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD"} {
		p, err := g.run(ctx, "rev-parse", "--git-path", name)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(p, "/") {
			p = g.wt + "/" + p
		}
		if _, err := os.Stat(p); err == nil {
			return fmt.Errorf("the worktree is in the middle of a git operation (%s exists); finish or abort it first", name)
		}
	}
	return nil
}

// restore puts the branch back at sha: it ends a rebase still in progress, then resets.
func (g rebaseGit) restore(ctx context.Context, sha string) error {
	g.run(ctx, "rebase", "--abort") // fails when there is none, which is fine
	if _, err := g.run(ctx, "reset", "--hard", "--quiet", sha); err != nil {
		return err
	}
	return g.ready(ctx)
}
