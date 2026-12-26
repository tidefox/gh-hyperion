package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

const foremanUsage = `  gh-hyperion status [-C dir] [--max-lanes n] [--no-checks] [--snapshot] [--json]
      The lanes: every board item whose Lane is set. A leading line shows the running count
      and the lane width in force (--max-lanes, else $HYPERION_MAX_LANES, else host.lanes of
      the host overlay, else project.max_lanes; when narrowed below project.max_lanes, the ceiling is shown too).
      When the foreman is paused or halted, a line shows it, and one when its claims wait
      because the default branch's CI is red (not read with --no-checks). When host quota pools are
      configured (pools.toml), lines show each pool's windows
      (use, pace or limit, reset) and the gates in force. Then one tab-separated line per
      lane, by slot: item id, issue reference, board status, lane, activity (working,
      turn-ended, permission-prompt, choked, stale, parked, operator for an operator-run lane (hyp claim --self),
      which has no pane or heartbeat to judge, or other-host for a lane this host did not
      claim), age of the last sign of life (heartbeat, or screen last seen / claim), pull request, verdict (pending, green, red,
      no-start, deadline, merged, closed), branch, title; "-" stands for nothing.
      --no-checks leaves the pull request and verdict out, so nothing but the board is read.
      --json prints lane objects (array). It writes nothing, except with --snapshot.
      --snapshot (the foreman's tick passes it) also writes <state>/<project>/snapshot.json
      atomically from the board it has just read, so a reader such as the TUI needs no GitHub
      call: every board item with its status, lane, tier and age in seconds, the open pull
      requests of the lanes with their checks (as each lane's last tick saw them, with the
      time it did), and "taken", the time of the board read. A reader treats a snapshot whose
      "taken" is older than a few foreman intervals as stale. It makes no call beyond the board
      read status makes anyway; a snapshot that cannot be written is a warning, not a failure.
  gh-hyperion tick [-C dir] [--screen file|-] [--claims n] [--max-claims n]
                   [--until time] <item>
      What the foreman does next for one lane, as JSON: an action (none, push, reviewer, automerge, rebase, wake,
      escalate, park, resume, needs-you, review, close, wait), a kind, a reason, and the ops to carry out in order (hyp
      commands, a session reopen, a stop of the lane's turn), stopping at the first that fails.
      A lane whose turn lock is held is working, and nothing is planned for it but its close. An
      operator-run lane gets none of the acts that touch its session (no wake, reopen, stop,
      push or rebase, and no choke or Needs you for want of a turn or heartbeat); a merged pull
      request still closes it, and green CI still moves it to In review. It reads the board, the
      journal, the heartbeat, the turn lock, the project's pause file and the pull request's
      checks; it writes only journal facts (ci_seen, failure: for a ci_failed, with the end of
      the failing jobs' logs, read once, as a token with actions: read). Never merges; an item
      under a gates.human label is never advanced; when a lane's diff against its base touches
      agent-context files (ADR 0017), no automatic wake is planned and a red run or choke goes
      straight to Needs you naming those files; never kills a lane to enforce a pause or budget.
      While a hyp push of the lane runs, the step is "none", as it is for a pane lane left from
      before the pane runner was removed (ADR 0035).
  gh-hyperion in-review [-C dir] [--pr url] [--sha sha] [--json] <item>
      CI is green and no human gate holds the item: moves it to In review and posts one
      line on its issue (as for needs-you), then journals "review_requested". When the
      lane has a pushed head (from --sha, else its latest push in the journal) and a pull
      request, it also posts or updates one App comment on the pull request with the proof
      line plus CI green at that SHA (built from the journal and board, scanned with
      commands.scan); a new head appends a new line to that comment, and the same SHA is
      never duplicated. Repeating it changes nothing.
  gh-hyperion foreman run [-C dir] [--interval seconds] [--max-lanes n] [--claim=false]
                          [--max-claims n] [--until time | --for dur] [--attended]
                          [--model m] [--effort level] [--plan=false] [--once] [--dry]
                          [--logfile=false]
      The watch loop: every --interval seconds (60; at least 5), when a headless turn on this
      host ends, and after a plan's recheck_seconds, it plans each lane as tick does and carries
      the ops out in order, stopping at the first that fails; only the listed hyp commands,
      never a merge. Then it claims into every free lane slot: behind the gates of can-claim,
      after a fetch --ff, starting each headless lane, and backing off once nothing is
      claimable (--claim=false only watches). It claims only for a harness with a headless
      mode. Pushes (two at most) and hyp plan (one at a time, claims waiting for it;
      --plan=false turns it off) run beside it. A pane lane left from before the pane runner
      was removed (ADR 0035) is logged and left. It writes the board snapshot and foreman.log.
      One per project on a host: a second is refused, naming the first, and while it runs tick
      and can-claim answer anyone else that there is nothing to do. --once ticks once; --dry
      prints what it would do, runs no op and takes no lock. An interrupt ends it and stops no
      lane.
      A folder not yet trusted is refused before any change, with --dry too: run hyp there
      once, on a terminal, and answer its question (docs/adr/0037-open-as-an-app.md).
  gh-hyperion foreman start [the flags of foreman run, but not --dry]
      Starts foreman run with those flags as a process of its own, with no terminal, which
      outlives this command. Returns once it holds the project's lock, or fails with why it did
      not; refused while one runs, naming it. Its standard error (and, with --logfile=false, its
      log) is appended to foreman.out in the state directory.
      A folder not yet trusted is refused before any change: run hyp there once, on a
      terminal, and answer its question (docs/adr/0037-open-as-an-app.md).
  gh-hyperion foreman stop [-C dir]
      Interrupts the running foreman, however it was started, and waits until it has let go of
      the lock. No lane is stopped. With none running it says so.
  gh-hyperion foreman show [-C dir] [--json]
      Whether the foreman is running, stopped or ended_without_stop (killed, crashed or failed),
      since when (for one that ended without a stop, when it started), with which model, effort
      and lane width.
  gh-hyperion foreman pause[-C dir] [--reason text] [--json]
      Pauses new claims for this project by writing foreman.pause in the project's state
      directory. Running lanes are untouched and go on; hyp status shows the pause.
  gh-hyperion foreman halt [-C dir] [--reason text] [--json]
      The one stop for the whole project: writes foreman.halt in the project's state directory.
      No new claims, and no lane is woken, nudged, pushed, rebased or escalated, until
      resume; no lane is killed, and its turn, worktree and journal stay as they are. A merged
      pull request still closes its lane (a board fact, with no claim after it). The running
      foreman honours it on its next tick. hyp status and hyp brief show the halt.
  gh-hyperion foreman resume [-C dir] [--json]
      Clears the project's pause and its halt so the foreman may claim and act again. Repeatable.
  gh-hyperion foreman can-claim [-C dir] [--claims n] [--max-claims n]
                                [--until time | --for dur]
                                [--running n] [--max-lanes n]
                                [--armed] [--idle-since time --idle-ready key] [--json]
      Whether the foreman may claim another item now ("allow" or "stop: <reason>"): checks
      the project's halt and pause files, then --claims against --max-claims (0 means no limit), then
      now against --until (RFC 3339, YYYY-MM-DDTHH:MM, or HH:MM) or --for (a positive Go
      duration resolved from now), then a recorded agent-context refusal (stopped_by
      agent_context, context; one that cannot be read exits 1), then any host quota pools
      configured for the project's harness (pools.toml, ADR 0013). Without --running, which is
      what the foreman asks just before a claim, it then reads the checks on the head commit of
      the default branch of origin's repository: a failed one stops the claim (stopped_by
      base_red, base). Pending or missing checks do not, nor does a read that fails (base_error).
      hyp claim run by hand does not look. When --running is given, it
      checks whether a lane slot is free against the effective lane width (--max-lanes, else
      $HYPERION_MAX_LANES, else project.max_lanes) and reports slot_free, claim_on_start and
      free_slots, and whether the foreman's claim loop should try a claim now (try_claim,
      try_reason): yes while a slot is free, until a claim answered that nothing was claimable
      (--idle-since, RFC 3339, with --idle-ready, the ready_key it printed then); after that,
      only when --armed (a start or a closed lane), when ready_key (the Ready items in the
      board snapshot) changed, or 10 minutes later.
      --json prints the decision and the resolved RFC 3339 end time. Writes nothing.`

// foremanWait bounds one tick's reads.
const foremanWait = 3 * time.Minute

// clock is the time; tests set it.
var clock = time.Now

// laneEnv is what the foreman's commands read: the project, its board, its journal.
type laneEnv struct {
	a    *adapter.Adapter
	root string
	t    board.Tracker
	jr   *journal.Journal
	now  time.Time
}

func openLaneEnv(ctx context.Context, dir string) (*laneEnv, error) {
	a, p, err := loadProject(dir)
	if err != nil {
		return nil, err
	}
	return openLaneEnvFor(ctx, a, p)
}

func openLaneEnvFor(ctx context.Context, a *adapter.Adapter, adapterPath string) (*laneEnv, error) {
	t, err := openTracker(ctx, a)
	if err != nil {
		return nil, err
	}
	jr, err := journal.New("")
	if err != nil {
		return nil, err
	}
	return &laneEnv{a: a, root: filepath.Dir(adapterPath), t: t, jr: jr, now: clock()}, nil
}

// localLane is what this host knows of a lane it claimed.
type localLane struct {
	Entries    []journal.Entry
	Local      bool
	Worktree   string
	Branch     string
	Base       string
	Harness    string
	Model      string
	ModelClass string
	Routed     bool
	Headless   bool // its turns run as `claude -p`: the turn lock says whether it runs
	Beat       *hook.Beat
	Screen     foreman.Screen
}

func (e *laneEnv) local(item board.Item) (localLane, error) {
	l := localLane{}
	var err error
	if l.Entries, err = e.jr.Read(e.a.Project.Name, item.ID); err != nil {
		return l, err
	}
	if claim, open := openClaim(l.Entries); open {
		l.Local = true
		l.Worktree, _ = claim.Fields["worktree"].(string)
		l.Branch, _ = claim.Fields["branch"].(string)
		l.Base, _ = claim.Fields["base"].(string)
		l.Harness, _ = claim.Fields["harness"].(string)
		l.Model, _ = claim.Fields["model"].(string)
		l.ModelClass, _ = claim.Fields["model_class"].(string)
		l.Routed, _ = claim.Fields["routed"].(bool)
		for _, en := range foreman.Run(l.Entries) {
			if en.Kind != lanerec.KindEscalate {
				continue
			}
			if m, _ := en.Fields["to_model"].(string); m != "" {
				l.Model = m
			}
			if c, _ := en.Fields["to_class"].(string); c != "" {
				l.ModelClass = c
			}
		}
		if rec, err := lanerec.ReadState(e.jr, e.a.Project.Name, item.ID); err == nil {
			l.Headless = rec.Runner == lanerec.RunnerHeadless
			if rec.Harness != "" {
				l.Harness = rec.Harness
			}
			if rec.Base != "" {
				l.Base = rec.Base
			}
			if rec.Model != "" {
				l.Model = rec.Model
			}
			if rec.ModelClass != "" {
				l.ModelClass = rec.ModelClass
			}
			if rec.Routed {
				l.Routed = true
			}
		}
		if strings.EqualFold(l.ModelClass, lanerec.ModelClassPinned) {
			l.Routed = false
		}
	}
	switch b, err := hook.ReadBeat(e.jr, e.a.Project.Name, item.ID); {
	case err == nil:
		l.Beat = &b
	case !errors.Is(err, fs.ErrNotExist):
		return l, err
	}
	if l.Local {
		if p, err := e.jr.File(e.a.Project.Name, item.ID, ".choke"); err == nil {
			if scr, serr := foreman.ReadScreen(p); serr != nil {
				return l, serr
			} else {
				l.Screen = scr
			}
		}
	}
	return l, nil
}

// pullRequest looks once at the lane's pull request: the one its latest push in this run
// named. A tick (act true) finds no other: not by branch name, which may be an old run's or a
// fork's, and it starts the clock for a head commit the journal has no push for, from now.
// For display (act false) with no push on record it shows the open pull request from the
// branch, and writes nothing. nil with no error means there is none.
func (e *laneEnv) pullRequest(ctx context.Context, item board.Item, l localLane, act bool, stderr io.Writer) (*watch.Verdict, error) {
	v, _, _, _, err := e.pullRequestWithReviews(ctx, item, l, act, false, false, stderr)
	return v, err
}

func (e *laneEnv) pullRequestWithReviews(ctx context.Context, item board.Item, l localLane, act, withReviews, withDefaultAdapter bool, stderr io.Writer) (*watch.Verdict, []watch.Review, []string, *adapter.Adapter, error) {
	owner, name, ok := strings.Cut(item.Repo, "/")
	if !ok {
		return nil, nil, nil, nil, nil
	}
	gh, err := openGitHub(ctx, owner, name, readPerms, stderr)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	defer gh.Close()
	number := foreman.PRNumber(l.Entries)
	if number == 0 && !act && l.Branch != "" {
		if number, err = watch.ForBranch(ctx, gh.Client, owner, name, l.Branch); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	if number == 0 {
		return nil, nil, nil, nil, nil
	}
	snap, err := watch.Fetch(ctx, gh.Client, owner, name, number)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	since, ok := foreman.SinceFor(l.Entries, snap.Head)
	if !ok && snap.State == "open" && act {
		if _, err := e.jr.Append(e.a.Project.Name, item.ID, lanerec.KindCISeen, map[string]any{"sha": snap.Head, "pr": number}); err != nil {
			return nil, nil, nil, nil, err
		}
		since, ok = watch.Since{Time: e.now, Source: "seen"}, true
	}
	v := watch.Evaluate(snap, limitsOf(e.a), since, e.now) // no clock on record: the later of the pull request's creation and its head commit's date
	if act {
		// What this tick saw, for the board snapshot: no call of its own, and a failure to leave it
		// never fails the tick.
		if err := foreman.WritePRSeen(e.jr, e.a.Project.Name, foreman.SnapshotPRFrom(item.ID, v, e.now)); err != nil {
			fmt.Fprintf(stderr, "tick: warning: cannot leave the pull request for the snapshot: %v\n", err)
		}
	}
	var reviews []watch.Review
	var reviewers []string
	var defAdapter *adapter.Adapter
	if withReviews && snap.State == "open" {
		if reviews, err = watch.FetchReviews(ctx, gh.Client, owner, name, number); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	needAdapter := (withReviews && snap.State == "open" && hasChangesRequested(reviews)) || (withDefaultAdapter && snap.State == "open")
	if needAdapter {
		if defAdapter, err = defaultBranchAdapter(ctx, gh.Client, owner, name, snap.DefaultBranch, stderr); err != nil {
			return nil, nil, nil, nil, err
		}
		if defAdapter != nil && withReviews && hasChangesRequested(reviews) {
			reviewers = defAdapter.Review.Reviewers
		}
	}
	return &v, reviews, reviewers, defAdapter, nil
}

func hasChangesRequested(reviews []watch.Review) bool {
	for _, r := range reviews {
		if r.State == watch.ReviewChangesRequested {
			return true
		}
	}
	return false
}

// defaultBranchAdapter reads .hyperion.toml on the repository's default branch through the
// GitHub contents API (never from a lane's worktree or local checkout). A missing or invalid
// default-branch adapter returns (nil, nil) so callers fail closed on its keys while still
// applying built-in rules.
func defaultBranchAdapter(ctx context.Context, gh *ghapp.Client, owner, name, defBranch string, stderr io.Writer) (*adapter.Adapter, error) {
	if defBranch == "" {
		repo, err := gh.Repo(ctx, owner, name)
		if err != nil {
			return nil, err
		}
		defBranch = repo.DefaultBranch
	}
	if defBranch == "" {
		return nil, nil
	}
	data, err := gh.FileAt(ctx, owner, name, adapter.FileName, defBranch)
	if errors.Is(err, ghapp.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	a, err := adapter.Parse(data, "/"+name+"/"+adapter.FileName)
	if err != nil {
		fmt.Fprintf(stderr, "tick: warning: ignoring invalid %s on default branch %s: %v\n", adapter.FileName, defBranch, err)
		return nil, nil
	}
	return a, nil
}

// ---- status ----

type statusRow struct {
	Item        string `json:"item"`
	Ref         string `json:"ref,omitempty"`
	Status      string `json:"status"`
	Lane        string `json:"lane"`
	Host        string `json:"host"`     // local or other
	Activity    string `json:"activity"` // working, turn-ended, permission-prompt, choked, stale, parked, operator, other-host
	Beat        string `json:"beat,omitempty"`
	BeatAge     int    `json:"beat_age_seconds,omitempty"`
	LastSignAge *int   `json:"last_sign_age_seconds,omitempty"`
	Branch      string `json:"branch,omitempty"`
	Worktree    string `json:"worktree,omitempty"`
	PR          int    `json:"pr,omitempty"`
	Verdict     string `json:"verdict,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Title       string `json:"title"`
	Gated       string `json:"gated,omitempty"`
	Error       string `json:"error,omitempty"`
}

func statusCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	var noChecks, asJSON, snapshot bool
	var maxLanes int
	var maxLanesSet bool
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.IntVar(&maxLanes, "max-lanes", 0, "effective lane width to show (1 to project.max_lanes; default $HYPERION_MAX_LANES, then project.max_lanes)")
	fs.BoolVar(&noChecks, "no-checks", false, "do not look at pull requests")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	fs.BoolVar(&snapshot, "snapshot", false, "write the board snapshot, with the base branch's CI, to the state directory")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "max-lanes" {
			maxLanesSet = true
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), foremanWait)
	defer cancel()
	rep, err := doStatus(ctx, dir, maxLanes, maxLanesSet, noChecks, snapshot, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "status:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "status", rep.rows)
	}
	fmt.Fprintln(stdout, formatLanesHeader(len(rep.rows), rep.maxLanes))
	if f := findForeman(rep.root, rep.project, rep.now); f.Running {
		fmt.Fprintf(stdout, "foreman: running (pid %d)\n", f.PID)
	}
	if rep.halted != nil {
		fmt.Fprintf(stdout, "foreman: %s\n", foreman.HaltNote(*rep.halted, rep.now))
	}
	if rep.paused != nil {
		fmt.Fprintf(stdout, "foreman: %s (no new claims; running lanes go on)\n", foreman.FormatPause(*rep.paused, rep.now))
	}
	if rep.baseRed != nil {
		fmt.Fprintf(stdout, "foreman: claims wait: %s (running lanes go on)\n", rep.baseRed)
	}
	if c := rep.context; c != nil {
		fmt.Fprintf(stdout, "foreman: claims wait: %s (checked %s ago; running lanes go on)\n", c, foreman.Age(rep.now, c.CheckedAt))
	}
	for _, line := range conflictStatus(rep.conflicts, rep.now) {
		fmt.Fprintln(stdout, line)
	}
	for _, line := range formatQuotaStatus(rep.quotas) {
		fmt.Fprintln(stdout, line)
	}
	for _, r := range rep.rows {
		fmt.Fprintln(stdout, statusLine(r))
	}
	for _, sl := range rep.locks {
		fmt.Fprintf(stdout, "%s (%s)\n", sl.line(), sl.Command)
	}
	return 0
}

func formatLanesHeader(running int, width lane.EffectiveMaxLanes) string {
	if width.Value < width.Ceiling {
		return fmt.Sprintf("lanes: %d/%d (ceiling %d)", running, width.Value, width.Ceiling)
	}
	return fmt.Sprintf("lanes: %d/%d", running, width.Value)
}

// conflictStatus is what hyp status says of lanes that take turns at a conflict (ADR 0041):
// what the claims wait for, and which lane each waiting one waits for.
func conflictStatus(all []foreman.Conflict, now time.Time) []string {
	var lines []string
	if h := foreman.ConflictClaimHold(all, now); h != nil {
		lines = append(lines, "foreman: claims wait: "+h.Reason)
	}
	for _, c := range all {
		if len(c.Waits) == 0 {
			continue
		}
		if ahead, files, ok := foreman.ConflictAhead(c.Item, all, now); ok {
			lines = append(lines, "foreman: "+c.Name+" "+foreman.ConflictWait{On: ahead.Item, Name: ahead.Name, Files: files}.Reason())
		}
	}
	return lines
}

type statusReport struct {
	conflicts []foreman.Conflict

	locks    []staleLock
	rows     []statusRow
	maxLanes lane.EffectiveMaxLanes
	paused   *foreman.Pause
	halted   *foreman.Pause
	baseRed  *baseRed
	context  *foreman.ContextRefusal
	quotas   []quota.PoolCheck
	now      time.Time
	root     string
	project  string
}

func doStatus(ctx context.Context, dir string, maxLanes int, maxLanesSet, noChecks, snapshot bool, stderr io.Writer) (statusReport, error) {
	a, p, err := loadProject(dir)
	if err != nil {
		return statusReport{}, err
	}
	width, err := lane.ResolveHostMaxLanes(maxLanes, maxLanesSet, os.Getenv(lane.MaxLanesEnv), a.Host.Lanes, a.Project.MaxLanes)
	if err != nil {
		return statusReport{}, err
	}
	e, err := openLaneEnvFor(ctx, a, p)
	if err != nil {
		return statusReport{}, err
	}
	paused, err := foreman.ReadPause(e.jr, e.a.Project.Name)
	if err != nil {
		return statusReport{}, err
	}
	halted, err := foreman.ReadHalt(e.jr, e.a.Project.Name)
	if err != nil {
		return statusReport{}, err
	}
	items, err := e.t.List(ctx, "")
	if err != nil {
		return statusReport{}, err
	}
	if snapshot {
		base := nextBaseCI(ctx, e, stderr)
		held := passedOver(ctx, e, items, stderr)
		// The pull requests are read last, under the lock, so that a poll's reading made since the
		// board was read is not lost.
		err := foreman.UpdateSnapshot(e.jr, e.a.Project.Name, func() (foreman.Snapshot, bool) {
			snap := foreman.BuildSnapshot(e.a.Project.Name, e.now, items, itemTier, foreman.ReadPRSeen(e.jr, e.a.Project.Name, items))
			snap.BaseCI = base
			snap.SetHeld(held)
			return snap, true
		})
		if err != nil {
			fmt.Fprintln(stderr, "status: warning: cannot write the snapshot:", oneLine(err.Error(), 200))
		}
	}
	quotas, err := statusQuotas(e.jr, e.a.Project.Name, items, e.now)
	if err != nil {
		return statusReport{}, err
	}
	running := lane.Running(items)
	type statusLocal struct {
		item  board.Item
		local localLane
		err   error
	}
	locals := make([]statusLocal, len(running))
	turns := map[string]string{} // the headless lanes' states
	for i, it := range running {
		// The lock is looked at before the journal is read: a turn that has let go of it has
		// written all it had to.
		turn, terr := lane.TurnRunning(e.jr, e.a.Project.Name, it.ID)
		l, lerr := e.local(it)
		if lerr == nil && l.Headless {
			lerr = terr
			turns[it.ID] = turnState(turn)
		}
		locals[i] = statusLocal{item: it, local: l, err: lerr}
	}
	turnLimit := time.Duration(e.a.Deadlines.LaneTurnMinutes)*time.Minute + 2*time.Minute

	rows := []statusRow{}
	for _, sl := range locals {
		it, l := sl.item, sl.local
		r := statusRow{Item: it.ID, Ref: it.Ref(), Status: it.Status, Lane: it.Lane, Title: it.Title, Host: "other", Activity: "other-host"}
		r.Gated = lane.Gated(it, e.a.Gates.Human)
		if sl.err != nil {
			r.Error = sl.err.Error()
			rows = append(rows, r)
			continue
		}
		if l.Local {
			r.Host, r.Branch, r.Worktree = "local", l.Branch, l.Worktree
			choke := foreman.Detect(foreman.ChokeInput{
				Beat:      l.Beat,
				Entries:   l.Entries,
				Screen:    l.Screen,
				Pane:      turns[it.ID],
				Headless:  l.Headless,
				Now:       e.now,
				TurnLimit: turnLimit,
			})
			r.Activity = choke.State
			if choke.HasLastSign {
				age := choke.LastSignAgeSecs
				r.LastSignAge = &age
			}
			if choke.State == foreman.StateStale || choke.State == foreman.StateChoked {
				r.Reason = choke.Reason
			}
			if l.Beat != nil {
				r.Beat, r.BeatAge = l.Beat.Event, int(e.now.Sub(l.Beat.Time)/time.Second)
			}
			if !noChecks {
				v, err := e.pullRequest(ctx, it, l, false, stderr)
				switch {
				case err != nil:
					r.Error = err.Error()
				case v != nil:
					r.PR, r.Verdict, r.Reason = v.PR, v.Verdict, v.Reason
				}
			}
		}
		rows = append(rows, r)
	}
	sort.SliceStable(rows, func(i, j int) bool { return laneRank(rows[i].Lane) < laneRank(rows[j].Lane) })
	var locks []staleLock
	var red *baseRed
	if !noChecks {
		// Read live, not from what the foreman last saw: it is right with no foreman running too.
		var berr error
		if red, berr = readBaseRed(ctx, e.root, e.now, stderr); berr != nil {
			fmt.Fprintln(stderr, "status: default branch checks:", oneLine(berr.Error(), 200))
		}
		// Only the text shows them; --json stays the rows. A lock that cannot be read says so.
		var lerr error
		if locks, lerr = staleLocksFor(ctx, e, nil, "", "", items, stderr); lerr != nil {
			fmt.Fprintln(stderr, "status: claim locks:", oneLine(lerr.Error(), 200))
		}
	}
	refusal, err := foreman.ReadContextRefusal(e.jr, e.a.Project.Name)
	if err != nil {
		fmt.Fprintln(stderr, "status: agent-context refusal:", oneLine(err.Error(), 200))
	}
	conflicts, err := foreman.ConflictLanes(e.jr, e.a.Project.Name, e.now)
	if err != nil {
		fmt.Fprintln(stderr, "status: lanes in a conflict:", oneLine(err.Error(), 200))
	}
	return statusReport{conflicts: conflicts, rows: rows, locks: locks, maxLanes: width, paused: paused, halted: halted, baseRed: red, context: refusal, quotas: quotas, now: e.now, root: e.root, project: e.a.Project.Name}, nil
}

func laneRank(s string) int {
	n := 0
	fmt.Sscanf(s, "%d", &n)
	return n
}

// statusLine is a lane as ten tab-separated fields, "-" for an empty one.
func statusLine(r statusRow) string {
	age := "-"
	base := time.Unix(0, 0)
	switch {
	case r.Activity == foreman.StateStale && r.LastSignAge != nil:
		age = foreman.Age(base.Add(time.Duration(*r.LastSignAge)*time.Second), base)
	case r.Beat != "":
		age = foreman.Age(base.Add(time.Duration(r.BeatAge)*time.Second), base)
	case r.LastSignAge != nil && r.Activity != foreman.StateOperator:
		age = foreman.Age(base.Add(time.Duration(*r.LastSignAge)*time.Second), base)
	}
	pr := "-"
	if r.PR > 0 {
		pr = fmt.Sprintf("#%d", r.PR)
	}
	cols := []string{r.Item, r.Ref, r.Status, r.Lane, r.Activity, age, pr, r.Verdict, r.Branch, r.Title}
	for i, c := range cols {
		if c = strings.Join(strings.Fields(c), " "); c == "" {
			c = "-"
		}
		cols[i] = c
	}
	return strings.Join(cols, "\t")
}

// ---- tick ----

func tickCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var dir, screen, untilStr string
	var claims, maxClaims int
	fs := flag.NewFlagSet("tick", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&screen, "screen", "", "text the lane's harness printed, looked at for a usage limit: a file, or - for standard input")
	fs.IntVar(&claims, "claims", 0, "claims already made in this foreman run")
	fs.IntVar(&maxClaims, "max-claims", 0, "at most this many claims in this run (0: no limit)")
	fs.StringVar(&untilStr, "until", "", "end time for claiming in this run (RFC 3339, YYYY-MM-DDTHH:MM, or HH:MM)")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 || claims < 0 || maxClaims < 0 {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
	var until time.Time
	if untilStr != "" {
		if until, err = foreman.ParseUntil(untilStr, clock()); err != nil {
			fmt.Fprintln(stderr, "tick:", err)
			return 2
		}
	}
	var text string
	if screen != "" {
		src := stdin
		if screen != "-" {
			f, err := os.Open(screen)
			if err != nil {
				fmt.Fprintln(stderr, "tick:", err)
				return 1
			}
			defer f.Close()
			src = f
		}
		b, err := io.ReadAll(io.LimitReader(src, maxScreen))
		if err != nil {
			fmt.Fprintln(stderr, "tick:", err)
			return 1
		}
		text = string(b)
	}
	held, running, err := runningForeman(dir)
	if err != nil {
		fmt.Fprintln(stderr, "tick:", err)
		return 1
	}
	if running {
		return printJSON(stdout, stderr, "tick", foreman.Step{Item: rest[0], Action: foreman.ActNone, Reason: heldByRun(held)})
	}
	ctx, cancel := context.WithTimeout(context.Background(), foremanWait)
	defer cancel()
	budget := foreman.ClaimGateInput{Claims: claims, MaxClaims: maxClaims, Until: until}
	step, err := doTick(ctx, dir, rest[0], text, budget, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "tick:", err)
		return 1
	}
	return printJSON(stdout, stderr, "tick", step)
}

// paneLaneLeft is what is said of a lane claimed for a pane before the pane runner was removed
// (ADR 0035): nothing runs, wakes or closes it.
const paneLaneLeft = "a pane lane from before the pane runner was removed (ADR 0035): end it with hyp lane stop, or hyp lane done once merged"

// turnState is a headless lane's state as foreman.ChokeInput.Pane has it, from its turn lock.
func turnState(running bool) string {
	if running {
		return foreman.PaneAlive
	}
	return foreman.PaneExited
}

func doTick(ctx context.Context, dir, ref, text string, budget foreman.ClaimGateInput, stderr io.Writer) (foreman.Step, error) {
	e, err := openLaneEnv(ctx, dir)
	if err != nil {
		return foreman.Step{}, err
	}
	paused, err := foreman.ReadPause(e.jr, e.a.Project.Name)
	if err != nil {
		return foreman.Step{}, err
	}
	budget.Paused = paused
	if budget.Halted, err = foreman.ReadHalt(e.jr, e.a.Project.Name); err != nil {
		return foreman.Step{}, err
	}
	budget.Now = e.now
	items, err := e.t.List(ctx, "")
	if err != nil {
		return foreman.Step{}, err
	}
	item, err := board.Find(items, ref)
	if err != nil {
		return foreman.Step{}, err
	}
	if item.Lane == "" {
		return foreman.Step{Item: item.ID, Ref: item.Ref(), Action: foreman.ActNone, Reason: "the item is in no lane"}, nil
	}
	// Before the journal is read, as in status: a turn that let go of the lock is all there.
	turn, turnErr := lane.TurnRunning(e.jr, e.a.Project.Name, item.ID)
	l, err := e.local(item)
	if err != nil {
		return foreman.Step{}, err
	}
	switch {
	case l.Headless:
		if turnErr != nil {
			return foreman.Step{}, turnErr
		}
	case l.Local && !foreman.Operator(l.Entries):
		return foreman.Step{Item: item.ID, Ref: item.Ref(), Action: foreman.ActNone, Reason: paneLaneLeft}, nil
	}
	// No second act while the lane's push or rebase runs, whoever started it: the lock
	// outlives a foreman's memory of it. Nothing else of the lane is read, so it costs no call.
	if l.Local {
		pushing, err := lanePushRunning(e.jr, e.a.Project.Name, item.ID)
		if err != nil {
			return foreman.Step{}, err
		}
		if pushing {
			return foreman.Step{Item: item.ID, Ref: item.Ref(), Action: foreman.ActNone, Reason: "a push is running for this lane, or a rebase"}, nil
		}
	}
	f := foreman.Facts{
		Item: item, Gated: lane.Gated(item, e.a.Gates.Human), Local: l.Local, Dir: e.root, Worktree: l.Worktree, Branch: l.Branch,
		Entries: l.Entries, Running: l.Headless && turn, Now: e.now, AutoRebase: e.a.Rebase.Auto, ClaimGate: budget,
		Routed: l.Routed, Model: l.Model, ModelClass: l.ModelClass, Models: e.a.Models,
	}
	if !l.Local {
		return foreman.Plan(f), nil
	}
	f.Operator = foreman.Operator(l.Entries)
	if f.Head, err = lane.Git(ctx, l.Worktree, "rev-parse", "HEAD"); err != nil {
		return foreman.Step{}, fmt.Errorf("the lane's worktree %s: %w", l.Worktree, err)
	}
	f.Pushed = foreman.Pushed(l.Entries) // what hyp pushed in this run, not a ref that an older run may have left
	if f.Pushed != "" && f.Head != f.Pushed {
		if _, err := lane.Git(ctx, l.Worktree, "merge-base", "--is-ancestor", f.Pushed, f.Head); err != nil {
			if ctx.Err() != nil {
				return foreman.Step{}, ctx.Err()
			}
			f.Rewritten = true
		}
	}
	baseRef := l.Base
	if baseRef == "" {
		baseRef = e.a.Project.Base
	}
	if n, err := lane.Git(ctx, l.Worktree, "rev-list", "--count", baseRef+"..HEAD"); err == nil {
		fmt.Sscanf(n, "%d", &f.Ahead)
	}
	cleanGit := push.Env(os.Environ(), [2]string{"core.hooksPath", "/dev/null"}, [2]string{"core.fsmonitor", "false"})
	diffPaths, err := diffPathsAt(ctx, l.Worktree, cleanGit, baseRef, "HEAD")
	if err != nil {
		return foreman.Step{}, fmt.Errorf("the lane's diff against %s: %w", baseRef, err)
	}

	if !f.Operator { // an operator-run lane has no turn or heartbeat to read
		// For the failure note of a fresh wake. Without it the note only lacks the stat.
		if out, err := gitRaw(ctx, l.Worktree, cleanGit, "diff", "--stat", "--no-ext-diff", "--no-textconv", baseRef+"...HEAD"); err == nil {
			f.DiffStat = string(out)
		} else {
			fmt.Fprintln(stderr, "tick: warning: no diff stat:", err)
		}
		// The tier M reviewer step is planned from the adapter on the default branch, and only
		// for a head that is not pushed yet: a lane's own branch cannot switch the reviewer off.
		// With review.reviewer = "none" the step journals reviewer_skipped (why "off").
		if f.Pushed == "" || f.Head != f.Pushed {
			if t := itemTier(item); t == board.TierM {
				f.Tier = t
				if ra, _, aerr := readAdapterAt(ctx, l.Worktree, cleanGit, baseRef); aerr == nil && ra != nil {
					f.ReviewerStep = true
					_, _, on := ra.Review.ReviewerSetting()
					f.ReviewerOff = !on
				}
			}
		}
		f.HasReviewReply = hasReviewReply(l.Worktree)
		f.Harness = l.Harness
		if f.Harness != "" {
			if cfgDir, cerr := quota.DefaultConfigDir(); cerr == nil {
				if cfg, lerr := quota.LoadConfig(cfgDir); lerr == nil {
					if pools := harnessPools(cfg, f.Harness); len(pools) > 0 {
						f.Pool = pools[0]
					}
				}
			}
			if f.Pool == "" {
				f.Pool = f.Harness
			}
		}
		f.Screen = text
		if text != "" {
			f.ScreenHash = foreman.HashScreen(text)
		}
		// No screen is kept or read for a lane its turn lock speaks for.
		f.Choke = foreman.Detect(foreman.ChokeInput{Beat: l.Beat, Entries: l.Entries, Pane: turnState(turn), Headless: true, Now: e.now})
	}

	// Look at the pull request of every lane that has pushed: a merged or closed one ends the
	// lane whatever the activity says, and the activity is only what hooks and a screen
	// suggest (a late notification can hide a turn that ended).
	needAutoMergeCheck := !f.Operator && f.Gated == "" && !foreman.AutoMergeAttempted(l.Entries, foreman.PRNumber(l.Entries))
	var defAdapter *adapter.Adapter
	if f.Pushed != "" {
		if f.PR, f.Reviews, f.Reviewers, defAdapter, err = e.pullRequestWithReviews(ctx, item, l, true, true, len(diffPaths) > 0 || needAutoMergeCheck, stderr); err != nil {
			return foreman.Step{}, err
		}
	}
	if defAdapter != nil {
		f.AutoMerge = defAdapter.Merge.Auto
	}
	if len(diffPaths) > 0 {
		var extra []string
		if defAdapter != nil {
			extra = defAdapter.Context.Extra
		} else {
			baseAdapter, hasBase, aerr := readAdapterAt(ctx, l.Worktree, cleanGit, baseRef)
			if aerr != nil {
				fmt.Fprintf(stderr, "tick: warning: ignoring invalid %s at %s: %v\n", adapter.FileName, baseRef, aerr)
			}
			if baseAdapter != nil {
				extra = baseAdapter.Context.Extra
			} else if !hasBase {
				extra = e.a.Context.Extra
			}
		}
		if f.ContextFiles, err = matchContextFiles(diffPaths, extra); err != nil {
			return foreman.Step{}, err
		}
	}
	if err := e.conflictFacts(ctx, &f, baseRef, stderr); err != nil {
		return foreman.Step{}, err
	}
	step := foreman.Plan(f)
	if w := step.Wait; w != nil {
		if err := foreman.RecordConflictWait(e.jr, e.a.Project.Name, item.ID, *w); err != nil {
			return foreman.Step{}, err
		}
	}
	if step.Action == foreman.ActReview && f.PR != nil && f.PR.Head != "" {
		step.Ops = withInReviewSHA(step.Ops, f.PR.Head)
	}
	if r := step.Record; r != nil {
		if f.PR != nil && f.PR.Kind == watch.KindCIFailed && r.Kind == watch.KindCIFailed && !failureRecorded(l.Entries, *r) {
			r.Log = e.failureLog(ctx, item, *f.PR, stderr)
			foreman.RefreshWakeNote(f, &step)
		}
		if err := recordFailure(e, item.ID, *r, l.Entries); err != nil {
			return foreman.Step{}, err
		}
	}
	if rw := step.Review; rw != nil {
		if err := foreman.WritePendingReview(e.jr, e.a.Project.Name, item.ID, *rw); err != nil {
			return foreman.Step{}, err
		}
	}
	return step, nil
}

// conflictFacts fills in what the plan needs of the other lanes' conflicts and, once the
// lane's conflict wakes are used, of what merged between them (ADR 0041).
func (e *laneEnv) conflictFacts(ctx context.Context, f *foreman.Facts, baseRef string, stderr io.Writer) error {
	if f.Operator {
		return nil
	}
	project := e.a.Project.Name
	all, err := foreman.ConflictLanes(e.jr, project, e.now)
	if err != nil {
		return err
	}
	if ahead, files, ok := foreman.ConflictAhead(f.Item.ID, all, e.now); ok {
		f.ConflictAhead = &foreman.ConflictWait{On: ahead.Item, Name: ahead.Name, Files: files}
	}
	at, onto, woken := foreman.FirstConflictWake(f.Entries)
	if !woken {
		return nil
	}
	if d, err := foreman.Decide(f.Entries, watch.KindConflict); err != nil || d.Action == foreman.Wake {
		return nil
	}
	var subjects string
	if onto != "" {
		if subjects, err = lane.Git(ctx, f.Worktree, "log", "--first-parent", "--format=%s", onto+".."+baseRef, "--"); err != nil {
			fmt.Fprintln(stderr, "tick: warning: cannot read what merged since the first conflict:", oneLine(err.Error(), 200))
		}
	}
	f.MergedBetween = foreman.MergedPulls(e.jr, project, subjects, at, foreman.PRNumber(f.Entries))
	return nil
}

// failureLog reads the end of the failing jobs' logs for a failure about to be journaled. The
// lane holds no GitHub credential, so this is how it learns why CI failed. It is read once per
// failure, with a token that holds only actions: read, and never decides anything: a log that
// cannot be read is a line in the journal, not an error, since a wake does not wait on it.
func (e *laneEnv) failureLog(ctx context.Context, item board.Item, v watch.Verdict, stderr io.Writer) string {
	owner, name, ok := strings.Cut(item.Repo, "/")
	if !ok {
		return ""
	}
	gh, err := openGitHub(ctx, owner, name, logPerms, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "tick: no failure log:", err)
		return "(log unavailable: " + oneLine(err.Error(), 200) + ")"
	}
	defer gh.Close()
	return watch.FailureLog(ctx, gh.Client, v)
}

// failureRecorded says whether this failure, of this head commit and kind, is already in the
// journal since the lane's latest claim.
func failureRecorded(entries []journal.Entry, r foreman.Failure) bool {
	last, ok := lastEntry(entries, lanerec.KindFailure)
	return ok && last.Fields["head"] == r.Head && last.Fields["failure_kind"] == r.Kind && last.Time.After(claimTime(entries))
}

// recordFailure journals what CI said, once per head commit and kind, so the brief the wake
// rewrites carries it.
func recordFailure(e *laneEnv, item string, r foreman.Failure, entries []journal.Entry) error {
	if failureRecorded(entries, r) {
		return nil
	}
	fields := map[string]any{
		"failure_kind": r.Kind, "head": r.Head, "reason": oneLine(r.Reason, 300), "output": r.Output,
	}
	if r.Log != "" {
		fields["log"] = r.Log
	}
	_, err := e.jr.Append(e.a.Project.Name, item, lanerec.KindFailure, fields)
	return err
}

// ---- in-review ----

var prProofPerms = map[string]string{"issues": "write", "pull_requests": "write", "metadata": "read"}

func withInReviewSHA(ops []foreman.Op, head string) []foreman.Op {
	if head == "" {
		return ops
	}
	out := make([]foreman.Op, len(ops))
	for i, op := range ops {
		if op.Op == "hyp" && len(op.Argv) >= 2 && op.Argv[0] == "in-review" {
			hasSHA := false
			for _, a := range op.Argv[1:] {
				if a == "--sha" || strings.HasPrefix(a, "--sha=") {
					hasSHA = true
					break
				}
			}
			if !hasSHA {
				n := len(op.Argv)
				argv := make([]string, 0, n+2)
				argv = append(argv, op.Argv[:n-1]...)
				argv = append(argv, "--sha", head, op.Argv[n-1])
				op.Argv = argv
			}
		}
		out[i] = op
	}
	return out
}

func inReviewCmd(args []string, stdout, stderr io.Writer) int {
	var dir, pr, sha string
	var asJSON bool
	fs := flag.NewFlagSet("in-review", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&pr, "pr", "", "the pull request's URL, for the line")
	fs.StringVar(&sha, "sha", "", "the green head commit SHA, for the pull request proof comment (default: latest push in the journal)")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	proofRes, err := syncPRProofComment(ctx, dir, rest[0], pr, sha, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "in-review:", err)
		return 1
	}
	res, err := doHandoff(ctx, dir, rest[0], func(it board.Item) handoff {
		target := oneLine(pr, 200)
		if target == "" {
			target = it.Ref()
		}
		fields := map[string]any{"pr": oneLine(pr, 200)}
		if proofRes.SHA != "" {
			fields["sha"] = proofRes.SHA
		}
		if proofRes.Line != "" {
			fields["proof"] = proofRes.Line
		}
		return handoff{
			status: board.InReview, entry: lanerec.KindReview,
			line:   fmt.Sprintf("hyperion: ready for review: %s (CI is green)", strings.NewReplacer("@", "", "`", "'").Replace(target)),
			fields: fields,
		}
	}, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "in-review:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "in-review", res)
	}
	if !res.Moved && res.Commented {
		if proofRes.Posted || proofRes.Updated {
			fmt.Fprintf(stdout, "%s is already in review (updated pull request proof comment)\n", res.Item)
		} else {
			fmt.Fprintf(stdout, "%s is already in review\n", res.Item)
		}
	} else {
		fmt.Fprintf(stdout, "%s moved to In review: %s\n", res.Item, res.Line)
	}
	return 0
}

type proofCommentResult struct {
	SHA     string
	Line    string
	Posted  bool
	Updated bool
}

// syncPRProofComment posts or updates the pull request's one App proof comment with the
// proof line plus CI green at the head SHA (docs/adr/0023-prove-a-lane-by-tier.md).
// Everything in the line comes from the journal and board; it is scanned with commands.scan
// before any GitHub token is minted. A SHA already present in that comment is left alone.
func syncPRProofComment(ctx context.Context, dir, ref, prURL, wantSHA string, stderr io.Writer) (proofCommentResult, error) {
	a, _, err := loadProject(dir)
	if err != nil {
		return proofCommentResult{}, err
	}
	t, err := openTracker(ctx, a)
	if err != nil {
		return proofCommentResult{}, err
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return proofCommentResult{}, err
	}
	item, err := board.Find(items, ref)
	if err != nil {
		return proofCommentResult{}, err
	}
	jr, err := journal.New("")
	if err != nil {
		return proofCommentResult{}, err
	}
	entries, err := jr.Read(a.Project.Name, item.ID)
	if err != nil {
		return proofCommentResult{}, err
	}
	run := foreman.Run(entries)
	head, pushURL, pushPR, data := pushProofFacts(run, item, wantSHA)
	if head == "" {
		return proofCommentResult{}, nil
	}
	owner, repo, number := parsePRRef(prURL, pushURL, item.Repo, pushPR)
	if owner == "" || repo == "" || number <= 0 {
		return proofCommentResult{}, nil
	}
	line := formatProofLine(data)
	res := proofCommentResult{SHA: head, Line: line}
	if err := scanTexts(ctx, dir, []string{scanComment}, []string{line}); err != nil {
		return res, err
	}
	gh, appSlug, err := openProofGitHub(ctx, owner, repo, stderr)
	if err != nil {
		return res, err
	}
	defer gh.Close()
	commentID, existing, err := findProofComment(ctx, gh, appSlug, owner, repo, number, head)
	if err != nil {
		return res, err
	}
	body, changed := mergeProofComment(existing, head, line)
	if !changed {
		return res, nil
	}
	if commentID == "" {
		if err := gh.Comment(ctx, owner, repo, number, body); err != nil {
			return res, err
		}
		res.Posted = true
		return res, nil
	}
	if err := scanTexts(ctx, dir, []string{scanComment}, []string{body}); err != nil {
		return res, err
	}
	if err := updateIssueComment(ctx, gh.Client, commentID, body); err != nil {
		return res, err
	}
	res.Updated = true
	return res, nil
}

// pushProofFacts gathers the proof line's fields from the lane's journal run and board item.
// No model text enters it.
func pushProofFacts(run []journal.Entry, item board.Item, wantSHA string) (head, prURL string, prNum int, data proofData) {
	want := strings.TrimSpace(wantSHA)
	var latestPush, matchedPush *journal.Entry
	for i := len(run) - 1; i >= 0; i-- {
		if run[i].Kind != lanerec.KindPush {
			continue
		}
		if latestPush == nil {
			e := run[i]
			latestPush = &e
		}
		if want != "" {
			psha, _ := run[i].Fields["sha"].(string)
			if psha != "" && (psha == want || strings.HasPrefix(psha, want) || strings.HasPrefix(want, psha)) {
				e := run[i]
				matchedPush = &e
				break
			}
		}
	}
	if matchedPush == nil && want == "" {
		matchedPush = latestPush
	}
	if matchedPush != nil {
		head, _ = matchedPush.Fields["sha"].(string)
	}
	if head == "" {
		head = want
	}
	if head == "" {
		return "", "", 0, proofData{}
	}
	refPush := matchedPush
	if refPush == nil {
		refPush = latestPush
	}
	if refPush != nil {
		prURL, _ = refPush.Fields["url"].(string)
		switch v := refPush.Fields["pr"].(type) {
		case float64:
			prNum = int(v)
		case int:
			prNum = v
		}
	}
	tier := ""
	if matchedPush != nil {
		if s, _ := matchedPush.Fields["tier"].(string); s != "" {
			tier = validTier(s)
		}
	}
	if tier == "" {
		tier = validTier(item.Tier)
	}
	if tier == "" {
		if spec, _, err := lane.ParseSpec(item.Body); err == nil {
			tier = lane.Tier(spec.Class, item.Size, false)
		}
	}
	var strays []string
	if matchedPush != nil {
		switch v := matchedPush.Fields["stray_files"].(type) {
		case []string:
			strays = append(strays, v...)
		case []any:
			for _, x := range v {
				if s, ok := x.(string); ok && s != "" {
					strays = append(strays, s)
				}
			}
		}
	}
	return head, prURL, prNum, proofData{
		Tier:    tier,
		Verdict: lanerec.VerdictAt(run, head),
		SHA:     head,
		Strays:  strays,
		CIGreen: true,
	}
}

// parsePRRef extracts (owner, repo, number) from prURL, else pushURL, else itemRepo+pushPR.
// When itemRepo is set, a URL pointing at a different repository is ignored.
func parsePRRef(prURL, pushURL, itemRepo string, pushPR int) (owner, repo string, number int) {
	tryURL := func(raw string) (string, string, int, bool) {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Path == "" {
			return "", "", 0, false
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) < 4 || parts[2] != "pull" {
			return "", "", 0, false
		}
		n, err := strconv.Atoi(parts[3])
		if err != nil || n <= 0 {
			return "", "", 0, false
		}
		if itemRepo != "" && !strings.EqualFold(parts[0]+"/"+parts[1], itemRepo) {
			return "", "", 0, false
		}
		return parts[0], parts[1], n, true
	}
	if o, r, n, ok := tryURL(prURL); ok {
		return o, r, n
	}
	if o, r, n, ok := tryURL(pushURL); ok {
		return o, r, n
	}
	if o, r, ok := strings.Cut(itemRepo, "/"); ok && pushPR > 0 {
		return o, r, pushPR
	}
	return "", "", 0
}

// openProofGitHub opens a GitHub client for posting or updating a pull request proof comment,
// returning the App's slug when acting as the GitHub App so findProofComment matches only
// the App's own comment.
func openProofGitHub(ctx context.Context, owner, repo string, stderr io.Writer) (*gitHub, string, error) {
	id, err := appID()
	if err != nil {
		return nil, "", err
	}
	if id != "" {
		app, err := loadApp()
		if err != nil {
			return nil, "", err
		}
		inst, err := app.InstallationOn(ctx, owner, repo)
		if err != nil {
			return nil, "", fmt.Errorf("%w\n%s", err, app.Explain(ctx))
		}
		c, err := app.Mint(ctx, inst.ID, repo, prProofPerms)
		if err != nil {
			return nil, "", err
		}
		return &gitHub{Client: c, Source: "app", close: func() { revoke(c, "in-review", stderr) }}, inst.AppSlug, nil
	}
	gh, err := openGitHub(ctx, owner, repo, prProofPerms, stderr)
	return gh, "", err
}

const prCommentsQuery = `query($owner:String!,$name:String!,$number:Int!,$after:String){
  repository(owner:$owner,name:$name){
    pullRequest(number:$number){
      comments(first:100,after:$after){
        pageInfo{ hasNextPage endCursor }
        nodes{ id body viewerCanUpdate author{ login __typename } }
      }
    }
  }
}`

const updateIssueCommentMutation = `mutation($id:ID!,$body:String!){
  updateIssueComment(input:{id:$id,body:$body}){
    issueComment{ id }
  }
}`

// findProofComment looks up the pull request's existing App proof comment, ignoring comments
// from anyone else so untrusted users cannot spoof or hijack it.
func findProofComment(ctx context.Context, gh *gitHub, appSlug, owner, repo string, number int, head string) (id, body string, err error) {
	bare := func(s string) string { return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), "[bot]") }
	wantSlug := bare(appSlug)
	var after any
	for page := 1; page <= 10; page++ {
		var out struct {
			Repository struct {
				PullRequest *struct {
					Comments struct {
						PageInfo struct {
							HasNextPage bool   `json:"hasNextPage"`
							EndCursor   string `json:"endCursor"`
						} `json:"pageInfo"`
						Nodes []struct {
							ID              string `json:"id"`
							Body            string `json:"body"`
							ViewerCanUpdate bool   `json:"viewerCanUpdate"`
							Author          *struct {
								Login    string `json:"login"`
								Typename string `json:"__typename"`
							} `json:"author"`
						} `json:"nodes"`
					} `json:"comments"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		vars := map[string]any{"owner": owner, "name": repo, "number": number, "after": after}
		if err := gh.GraphQL(ctx, prCommentsQuery, vars, &out); err != nil {
			return "", "", err
		}
		pr := out.Repository.PullRequest
		if pr == nil {
			return "", "", fmt.Errorf("pull request #%d not found in %s/%s", number, owner, repo)
		}
		for _, n := range pr.Comments.Nodes {
			if !strings.HasPrefix(strings.TrimSpace(n.Body), proofPrefix) {
				continue
			}
			if gh.Source == "app" {
				if n.Author == nil || n.Author.Typename != "Bot" {
					continue
				}
				if wantSlug != "" && bare(n.Author.Login) != wantSlug {
					continue
				}
			} else if !n.ViewerCanUpdate {
				continue
			}
			if id == "" {
				id, body = n.ID, n.Body
			}
			for _, l := range strings.Split(n.Body, "\n") {
				if proofLineHasSHA(l, head) {
					return n.ID, n.Body, nil
				}
			}
		}
		if !pr.Comments.PageInfo.HasNextPage {
			return id, body, nil
		}
		if pr.Comments.PageInfo.EndCursor == "" {
			return "", "", fmt.Errorf("pull request #%d in %s/%s: comment pagination cursor missing", number, owner, repo)
		}
		after = pr.Comments.PageInfo.EndCursor
	}
	return id, body, nil
}

func updateIssueComment(ctx context.Context, gh *ghapp.Client, id, body string) error {
	return gh.GraphQL(ctx, updateIssueCommentMutation, map[string]any{"id": id, "body": body}, nil)
}

// ---- foreman pause / resume / can-claim ----

func foremanCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
	switch args[0] {
	case "run":
		return foremanRunCmd(args[1:], stdout, stderr)
	case "start":
		return foremanStartCmd(args[1:], stdout, stderr)
	case "stop":
		return foremanStopCmd(args[1:], stdout, stderr)
	case "show":
		return foremanShowCmd(args[1:], stdout, stderr)
	case "pause":
		return foremanPauseCmd(args[1:], stdout, stderr)
	case "halt":
		return foremanHaltCmd(args[1:], stdout, stderr)
	case "resume":
		return foremanResumeCmd(args[1:], stdout, stderr)
	case "can-claim":
		return foremanCanClaimCmd(args[1:], stdout, stderr)
	default:
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
}

func foremanPauseCmd(args []string, stdout, stderr io.Writer) int {
	var dir, reason string
	var asJSON bool
	fs := flag.NewFlagSet("foreman pause", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&reason, "reason", "", "why claiming is paused")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "foreman pause:", err)
		return 1
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "foreman pause:", err)
		return 1
	}
	now := clock()
	p, err := foreman.SetPause(jr, a.Project.Name, reason, now)
	if err != nil {
		fmt.Fprintln(stderr, "foreman pause:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "foreman pause", p)
	}
	fmt.Fprintf(stdout, "foreman: %s (no new claims; running lanes go on)\n", foreman.FormatPause(p, time.Time{}))
	return 0
}

func foremanHaltCmd(args []string, stdout, stderr io.Writer) int {
	var dir, reason string
	var asJSON bool
	fs := flag.NewFlagSet("foreman halt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&reason, "reason", "", "why the project is halted")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "foreman halt:", err)
		return 1
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "foreman halt:", err)
		return 1
	}
	now := clock()
	h, err := foreman.SetHalt(jr, a.Project.Name, reason, now)
	if err != nil {
		fmt.Fprintln(stderr, "foreman halt:", err)
		return 1
	}
	jr.Now = func() time.Time { return now }
	if _, err := jr.Append(a.Project.Name, foreman.ForemanItem, foreman.KindHalt, map[string]any{"reason": h.Reason}); err != nil {
		fmt.Fprintln(stderr, "foreman halt: the halt is set, but its journal line was not written:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "foreman halt", h)
	}
	fmt.Fprintf(stdout, "foreman: %s\n", foreman.HaltNote(h, time.Time{}))
	return 0
}

func foremanResumeCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	var asJSON bool
	fs := flag.NewFlagSet("foreman resume", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "foreman resume:", err)
		return 1
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "foreman resume:", err)
		return 1
	}
	cleared, err := foreman.ClearPause(jr, a.Project.Name)
	if err != nil {
		fmt.Fprintln(stderr, "foreman resume:", err)
		return 1
	}
	unhalted, err := foreman.ClearHalt(jr, a.Project.Name)
	if err != nil {
		fmt.Fprintln(stderr, "foreman resume:", err)
		return 1
	}
	if unhalted {
		jr.Now = clock
		if _, err := jr.Append(a.Project.Name, foreman.ForemanItem, foreman.KindResume, map[string]any{}); err != nil {
			fmt.Fprintln(stderr, "foreman resume: the halt is cleared, but its journal line was not written:", err)
			return 1
		}
	}
	cleared = cleared || unhalted
	if asJSON {
		return printJSON(stdout, stderr, "foreman resume", struct {
			Resumed bool `json:"resumed"`
			Paused  bool `json:"paused"`
			Halted  bool `json:"halted"`
		}{Resumed: cleared, Paused: false, Halted: false})
	}
	if cleared {
		fmt.Fprintln(stdout, "foreman: resumed")
	} else {
		fmt.Fprintln(stdout, "foreman: not paused")
	}
	return 0
}

func foremanCanClaimCmd(args []string, stdout, stderr io.Writer) int {
	var dir, untilStr, forStr string
	var claims, maxClaims, running, maxLanes int
	var runningSet, maxLanesSet, asJSON, armed bool
	var idleSinceStr, idleReady string
	fs := flag.NewFlagSet("foreman can-claim", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.IntVar(&claims, "claims", 0, "claims already made in this foreman run")
	fs.IntVar(&maxClaims, "max-claims", 0, "at most this many claims in this run (0: no limit)")
	fs.StringVar(&untilStr, "until", "", "end time for claiming in this run (RFC 3339, YYYY-MM-DDTHH:MM, or HH:MM)")
	fs.StringVar(&forStr, "for", "", "claiming window duration from now (for example 4h); mutually exclusive with --until")
	fs.IntVar(&running, "running", 0, "lanes currently running on the board (when set, checks whether a slot is free)")
	fs.IntVar(&maxLanes, "max-lanes", 0, "effective lane width (1 to project.max_lanes; default $HYPERION_MAX_LANES, then project.max_lanes)")
	fs.BoolVar(&armed, "armed", false, "a start or a closed lane asked for a claim (with --running)")
	fs.StringVar(&idleSinceStr, "idle-since", "", "when a claim last answered that nothing was claimable (RFC 3339, with --running)")
	fs.StringVar(&idleReady, "idle-ready", "", "the ready_key printed when nothing was claimable")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || claims < 0 || maxClaims < 0 || (untilStr != "" && forStr != "") {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "running":
			runningSet = true
		case "max-lanes":
			maxLanesSet = true
		}
	})
	if runningSet && running < 0 {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
	var idleSince time.Time
	if idleSinceStr != "" {
		t, err := time.Parse(time.RFC3339, idleSinceStr)
		if err != nil {
			fmt.Fprintln(stderr, "foreman can-claim: --idle-since:", err)
			return 2
		}
		idleSince = t
	}
	now := clock()
	var until time.Time
	var err error
	if untilStr != "" {
		if until, err = foreman.ParseUntil(untilStr, now); err != nil {
			fmt.Fprintln(stderr, "foreman can-claim:", err)
			return 2
		}
	} else if forStr != "" {
		if until, err = foreman.ParseFor(forStr, now); err != nil {
			fmt.Fprintln(stderr, "foreman can-claim:", err)
			return 2
		}
	}
	a, adapterPath, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "foreman can-claim:", err)
		return 1
	}
	var width lane.EffectiveMaxLanes
	if runningSet || maxLanesSet {
		if width, err = lane.ResolveHostMaxLanes(maxLanes, maxLanesSet, os.Getenv(lane.MaxLanesEnv), a.Host.Lanes, a.Project.MaxLanes); err != nil {
			fmt.Fprintln(stderr, "foreman can-claim:", err)
			return 1
		}
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "foreman can-claim:", err)
		return 1
	}
	paused, err := foreman.ReadPause(jr, a.Project.Name)
	if err != nil {
		fmt.Fprintln(stderr, "foreman can-claim:", err)
		return 1
	}
	halted, err := foreman.ReadHalt(jr, a.Project.Name)
	if err != nil {
		fmt.Fprintln(stderr, "foreman can-claim:", err)
		return 1
	}
	d := claimGateDecision{
		ClaimDecision: foreman.CheckClaim(foreman.ClaimGateInput{
			Paused: paused, Halted: halted, Claims: claims, MaxClaims: maxClaims, Until: until, Now: now,
		}),
	}
	// Before the running foreman, which is the one that records it: its claims wait too.
	if d.Allow {
		refusal, err := foreman.ReadContextRefusal(jr, a.Project.Name)
		if err != nil {
			fmt.Fprintln(stderr, "foreman can-claim: agent-context refusal:", oneLine(err.Error(), 200))
			return 1
		}
		if refusal != nil {
			d.Allow, d.StoppedBy, d.Reason = false, stopContext, refusal.String()
			d.Context = refusal
		}
	}
	if d.Allow {
		held, running, err := foreman.RunningForeman(jr, a.Project.Name)
		if err != nil {
			fmt.Fprintln(stderr, "foreman can-claim:", err)
			return 1
		}
		if running {
			d.Allow, d.StoppedBy, d.Reason = false, stopRun, heldByRun(held)
		}
	}
	if d.Allow {
		ref, err := checkForemanQuota(jr, a, now)
		if err != nil {
			fmt.Fprintln(stderr, "foreman can-claim:", err)
			return 1
		}
		if ref != nil {
			chk := ref.Check
			d.Allow = false
			d.StoppedBy = stopQuota
			d.Reason = formatQuotaRefusal(chk)
			d.Quota = &chk
		}
	}
	// Last, and only for the question asked just before a claim: it is the one gate that
	// costs a call to GitHub.
	if d.Allow && !runningSet {
		ctx, cancel := context.WithTimeout(context.Background(), baseWait)
		defer cancel()
		red, err := readBaseRed(ctx, filepath.Dir(adapterPath), now, stderr)
		switch {
		case err != nil:
			d.BaseError = oneLine(err.Error(), 200)
		case red != nil:
			d.Allow = false
			d.StoppedBy = stopBaseRed
			d.Reason = red.String()
			d.Base = red
		}
	}
	if runningSet {
		slot := foreman.CheckStartClaim(foreman.StartClaimInput{
			Running:  running,
			MaxLanes: width.Value,
			Gate:     d.ClaimDecision,
		})
		d.SlotFree = &slot.SlotFree
		d.ClaimOnStart = &slot.ClaimOnStart
		d.Running = &slot.Running
		d.MaxLanes = slot.MaxLanes
		d.FreeSlots = &slot.FreeSlots
		// The Ready key comes from the board snapshot the tick has just written; without one,
		// a change of Ready is not seen and only a close or the backoff ends an idle wait.
		readyKey := ""
		if snap, err := foreman.ReadSnapshot(jr, a.Project.Name); err == nil {
			readyKey = foreman.ReadyKey(snap)
		}
		try := foreman.TryClaim(foreman.TryClaimInput{
			FreeSlots: slot.FreeSlots, Armed: armed, IdleSince: idleSince, IdleReady: idleReady,
			Ready: readyKey, Now: now,
		})
		d.TryClaim = &try.Try
		d.TryReason = try.Reason
		d.ReadyKey = readyKey
	}
	if asJSON {
		return printJSON(stdout, stderr, "foreman can-claim", d)
	}
	if d.Allow {
		if runningSet {
			fmt.Fprintf(stdout, "allow (%d of %d lane slots free)\n", *d.FreeSlots, d.MaxLanes)
		} else {
			fmt.Fprintln(stdout, "allow")
		}
	} else {
		fmt.Fprintf(stdout, "stop: %s\n", d.Reason)
	}
	if d.BaseError != "" {
		fmt.Fprintln(stderr, "foreman can-claim: default branch checks:", d.BaseError)
	}
	return 0
}

const (
	stopContext                = "agent_context" // the recorded refusal (ADR 0040)
	stopQuota                  = foreman.StopQuota
	gateParked  quota.GateKind = "parked"
)

// harnessPools returns the pool names governing harness: every pool configured for harness
// in cfg, or the single default pool named after harness when none is configured.
func harnessPools(cfg quota.Config, harness string) []string {
	if harness == "" {
		return nil
	}
	configured := cfg.PoolsForHarness(harness)
	if len(configured) == 0 {
		return []string{harness}
	}
	names := make([]string, len(configured))
	for i, p := range configured {
		names[i] = p.Name
	}
	return names
}

// checkParkedPools reports whether any pool governing harness is currently parked waiting
// for a usage-limit reset at now (ADR 0013).
func checkParkedPools(jr *journal.Journal, cfg quota.Config, harness string, now time.Time) (*quota.RefusalError, error) {
	for _, pool := range harnessPools(cfg, harness) {
		p, parked, err := foreman.PoolParked(jr, pool, now)
		if err != nil {
			return nil, err
		}
		if parked {
			resetAt := p.ResetAt.UTC()
			chk := quota.WindowCheck{
				Pool:     pool,
				Window:   "limit",
				Gate:     gateParked,
				Allowed:  false,
				ResetsAt: resetAt,
				Reason:   fmt.Sprintf("pool %s: limit (%s): waiting for reset at %s", pool, gateParked, resetAt.Format(time.RFC3339)),
			}
			return &quota.RefusalError{
				Pool:   pool,
				Window: chk.Window,
				Gate:   gateParked,
				Check:  chk,
			}, nil
		}
	}
	return nil, nil
}

type claimGateDecision struct {
	foreman.ClaimDecision
	Quota        *quota.WindowCheck `json:"quota,omitempty"`
	SlotFree     *bool              `json:"slot_free,omitempty"`
	ClaimOnStart *bool              `json:"claim_on_start,omitempty"`
	Running      *int               `json:"running,omitempty"`
	MaxLanes     int                `json:"max_lanes,omitempty"`
	FreeSlots    *int               `json:"free_slots,omitempty"`
	TryClaim     *bool              `json:"try_claim,omitempty"`
	TryReason    string             `json:"try_reason,omitempty"`
	ReadyKey     string             `json:"ready_key,omitempty"`
	Base         *baseRed           `json:"base,omitempty"`       // set when stopped_by is base_red
	BaseError    string             `json:"base_error,omitempty"` // why the default branch could not be read
	// Context is set when stopped_by is agent_context.
	Context *foreman.ContextRefusal `json:"context,omitempty"`
}

// ---- the default branch ----

// A lane started from a default branch whose CI is red spends quota on a failure that is not
// its own, so the foreman claims nothing until the head of the branch is no longer red. Only
// its claims wait: running lanes go on, and hyp claim by hand does not look, so that someone
// can claim the item that fixes the branch.

const (
	stopBaseRed = "base_red"
	baseWait    = 20 * time.Second // the read's limit, inside the foreman's for can-claim
)

// baseRed is a default branch whose head commit has a failed check.
type baseRed struct {
	Branch  string   `json:"branch"`
	SHA     string   `json:"sha"`
	Failing []string `json:"failing"` // "name (conclusion)"; the names are whatever CI calls them
	// NeverStarted is GitHub's reason when it never started one of the jobs.
	NeverStarted string `json:"never_started,omitempty"`
}

func (b baseRed) String() string {
	sha := b.SHA
	if len(sha) > 12 {
		sha = sha[:12]
	}
	s := fmt.Sprintf("default branch %s is red at %s: %s", b.Branch, sha, strings.Join(b.Failing, ", "))
	if b.NeverStarted != "" {
		s += ": " + b.NeverStarted
	}
	return s
}

// baseChecksQuery reads every check run and commit status on the head of the default branch.
// Branch protection's "required" is only answered for a pull request, so every check counts.
const baseChecksQuery = `query DefaultBranchChecks($owner: String!, $name: String!, $after: String) {
  repository(owner: $owner, name: $name) {
    defaultBranchRef {
      name
      target {
        ... on Commit {
          oid
          statusCheckRollup {
            contexts(first: 100, after: $after) {
              pageInfo { hasNextPage endCursor }
              nodes {
                __typename
                ... on CheckRun { name status conclusion startedAt ` + watch.RunFields + ` }
                ... on StatusContext { context state createdAt }
              }
            }
          }
        }
      }
    }
  }
}`

// namedChecksQuery is baseChecksQuery for the branch $ref names, answered under the same key.
var namedChecksQuery = strings.NewReplacer(
	"query DefaultBranchChecks(", "query BaseBranchChecks($ref: String!, ",
	"defaultBranchRef {", "defaultBranchRef: ref(qualifiedName: $ref) {",
).Replace(baseChecksQuery)

// nextBaseCI is the snapshot's record of the CI of the adapter's project.base, which need not
// be the default branch. A read that fails warns and keeps the last snapshot's value.
func nextBaseCI(ctx context.Context, e *laneEnv, stderr io.Writer) *foreman.SnapshotBaseCI {
	var prev *foreman.SnapshotBaseCI
	if s, err := foreman.ReadSnapshot(e.jr, e.a.Project.Name); err == nil {
		prev = s.BaseCI
	}
	base := e.a.Project.Base
	branch := strings.TrimPrefix(strings.TrimPrefix(base, "refs/remotes/"), "refs/heads/")
	if remote, rest, ok := strings.Cut(branch, "/"); ok {
		if _, err := lane.Git(ctx, e.root, "remote", "get-url", remote); err == nil {
			branch = rest
		}
	}
	next, err := foreman.NextBaseCI(prev, branch, e.now, func() (string, string, error) {
		ctx, cancel := context.WithTimeout(ctx, baseWait)
		defer cancel()
		rem, err := lane.Repo{Dir: e.root}.Remote(ctx, base)
		if err != nil {
			return "", "", err
		}
		head, err := readBranchHead(ctx, rem.Owner, rem.Repo, namedChecksQuery, map[string]any{"ref": "refs/heads/" + branch}, e.now, stderr)
		switch {
		case err != nil:
			return "", "", err
		case head == nil:
			return "", "", fmt.Errorf("%s/%s has no branch %s", rem.Owner, rem.Repo, branch)
		}
		verdict := foreman.BaseCIPending
		switch {
		case head.Verdict.Counted == 0:
			verdict = foreman.BaseCIUnknown
		case head.Verdict.Verdict == watch.Red:
			verdict = foreman.BaseCIFailing
		case head.Verdict.Verdict == watch.Green:
			verdict = foreman.BaseCIPassing
		}
		return head.SHA, verdict, nil
	})
	if err != nil {
		fmt.Fprintln(stderr, "status: warning: base branch checks:", oneLine(err.Error(), 200))
	}
	return next
}

// baseMaxPages bounds the pages of checks, 100 to a page.
const baseMaxPages = 5

type baseChecksData struct {
	Repository *struct {
		DefaultBranchRef *struct {
			Name   string
			Target struct {
				Oid               string
				StatusCheckRollup *struct {
					Contexts struct {
						PageInfo struct {
							HasNextPage bool
							EndCursor   string
						}
						Nodes []struct {
							Typename   string `json:"__typename"`
							Name       string
							Status     string
							Conclusion string
							StartedAt  time.Time
							Context    string
							State      string
							CreatedAt  time.Time
							watch.RunFacts
						}
					}
				}
			}
		}
	}
}

// branchHead is a branch's head commit and what its checks say of it.
type branchHead struct {
	Name, SHA string
	Verdict   watch.Verdict // zero when nothing has reported on the commit
}

// readBaseRed reads the checks on the head of the default branch of origin's repository. nil
// with no error means it is not red: green, pending, no checks at all, or no origin to ask
// about.
func readBaseRed(ctx context.Context, root string, now time.Time, stderr io.Writer) (*baseRed, error) {
	owner, name := resolveRepo(ctx, root, nil)
	if owner == "" || name == "" {
		return nil, nil
	}
	head, err := readBranchHead(ctx, owner, name, baseChecksQuery, nil, now, stderr)
	if err != nil || head == nil || head.Verdict.Verdict != watch.Red {
		return nil, err
	}
	red := &baseRed{Branch: head.Name, SHA: head.SHA}
	for _, f := range head.Verdict.Failing {
		red.Failing = append(red.Failing, oneLine(f.Name, 100)+" ("+f.Conclusion+")")
		if f.NeverStarted != "" {
			red.NeverStarted = f.NeverStarted
		}
	}
	return red, nil
}

// readBranchHead reads the head of the branch that query asks for, with every check on it, and
// judges the checks as a pull request's are judged. nil with no error means there is no such
// branch.
func readBranchHead(ctx context.Context, owner, name, query string, extra map[string]any, now time.Time, stderr io.Writer) (*branchHead, error) {
	gh, err := openGitHub(ctx, owner, name, readPerms, stderr)
	if err != nil {
		return nil, err
	}
	defer gh.Close()

	var head string
	var checks []watch.Check
	var after any
	for page := 0; page < baseMaxPages; page++ {
		var data baseChecksData
		vars := map[string]any{"owner": owner, "name": name, "after": after}
		maps.Copy(vars, extra)
		if err := gh.GraphQL(ctx, query, vars, &data); err != nil {
			return nil, err
		}
		if data.Repository == nil {
			return nil, fmt.Errorf("no repository %s/%s", owner, name)
		}
		ref := data.Repository.DefaultBranchRef
		if ref == nil {
			return nil, nil // an empty repository, or no such branch
		}
		if page > 0 && ref.Target.Oid != head {
			return nil, errors.New("the branch moved while its checks were read")
		}
		head = ref.Target.Oid
		if ref.Target.StatusCheckRollup == nil {
			return &branchHead{Name: ref.Name, SHA: head}, nil // nothing has reported on it
		}
		contexts := ref.Target.StatusCheckRollup.Contexts
		for _, n := range contexts.Nodes {
			c := watch.Check{Source: n.Typename, Name: n.Name, Status: strings.ToLower(n.Status), Conclusion: strings.ToLower(n.Conclusion), Started: n.StartedAt, NeverStarted: n.NeverStarted(n.Conclusion)}
			if n.Typename == "StatusContext" {
				c.Name, c.Started = n.Context, n.CreatedAt
				switch state := strings.ToLower(n.State); state {
				case "success", "failure", "error":
					c.Status, c.Conclusion = "completed", state
				default: // pending, expected
					c.Status = "pending"
				}
			}
			checks = append(checks, c)
		}
		if contexts.PageInfo.HasNextPage {
			after = contexts.PageInfo.EndCursor
			continue
		}
		v := watch.Evaluate(watch.Snapshot{State: "open", Head: head, Checks: checks}, watch.Limits{}, watch.Since{}, now)
		return &branchHead{Name: ref.Name, SHA: head, Verdict: v}, nil
	}
	return nil, fmt.Errorf("the head of the branch has more than %d checks", baseMaxPages*100)
}

// claimHarness picks the harness that hyp claim would run for order: the first installed
// binary in order, falling back to the first entry so a host without the binary on PATH
// still evaluates its configured quota pool.
func claimHarness(order []string) string {
	for _, h := range order {
		if _, err := lookPath(h); err == nil {
			return h
		}
	}
	if len(order) > 0 {
		return order[0]
	}
	return ""
}

// checkForemanQuota checks host quota pools for the harness a's next claim would use.
// Returns (nil, nil) when unpaced or all gates are open, (*quota.RefusalError, nil) when a
// gate is closed, or (nil, err) when pool configuration or local lane state cannot be read.
func checkForemanQuota(jr *journal.Journal, a *adapter.Adapter, now time.Time) (*quota.RefusalError, error) {
	cfgDir, err := quota.DefaultConfigDir()
	if err != nil {
		return nil, err
	}
	cfg, err := quota.LoadConfig(cfgDir)
	if err != nil {
		return nil, err
	}
	harness := claimHarness(a.Harness.Order)
	if harness == "" {
		return nil, nil
	}
	if ref, err := checkParkedPools(jr, cfg, harness, now); err != nil || ref != nil {
		return ref, err
	}
	if len(cfg.PoolsForHarness(harness)) == 0 {
		return nil, nil
	}
	local, err := openLaneRecords(jr, a.Project.Name)
	if err != nil {
		return nil, err
	}
	running, err := countRunningForHarness(jr, a.Project.Name, nil, local, harness)
	if err != nil {
		return nil, err
	}
	_ = quota.PollHarness(context.Background(), jr.Root, cfg, harness, os.Getenv("HYPERION_MODEL"), now)
	_, qerr := quota.CheckHarness(jr.Root, cfg, harness, running, now)
	if qerr == nil {
		return nil, nil
	}
	var ref *quota.RefusalError
	if errors.As(qerr, &ref) {
		return ref, nil
	}
	return nil, qerr
}

// statusQuotas evaluates every host quota pool configured in
// pools.toml against its snapshot and the running lanes on this
// host and board. No pools configured returns (nil, nil).
func statusQuotas(jr *journal.Journal, project string, items []board.Item, now time.Time) ([]quota.PoolCheck, error) {
	cfgDir, err := quota.DefaultConfigDir()
	if err != nil {
		return nil, err
	}
	cfg, err := quota.LoadConfig(cfgDir)
	if err != nil {
		return nil, err
	}
	names := cfg.Names()
	if len(names) == 0 {
		return nil, nil
	}
	local, err := openLaneRecords(jr, project)
	if err != nil {
		return nil, err
	}
	runningByHarness := make(map[string]int, len(names))
	checks := make([]quota.PoolCheck, 0, len(names))
	for _, name := range names {
		p := cfg.Pools[name]
		running, ok := runningByHarness[p.Harness]
		if !ok {
			if running, err = countRunningForHarness(jr, project, items, local, p.Harness); err != nil {
				return nil, err
			}
			runningByHarness[p.Harness] = running
		}
		checks = append(checks, quota.CheckPool(jr.Root, p, running, now))
	}
	return checks, nil
}

// formatQuotaRefusal formats a closed quota gate for foreman logs and can-claim output:
// "<pool> <window> <n>% used, pace <m>%, resets <time>" for weekly pace, with parallel
// forms for window reserve, stale readings and missing readings.
func formatQuotaRefusal(w quota.WindowCheck) string {
	if w.Gate == gateParked {
		return fmt.Sprintf("%s parked until %s", w.Pool, w.ResetsAt.UTC().Format(time.RFC3339))
	}
	if w.Missing {
		return fmt.Sprintf("%s %s %s", w.Pool, w.Window, missingDetail(w.Reason))
	}
	if w.Stale {
		if !w.ResetsAt.IsZero() {
			return fmt.Sprintf("%s %s stale reading (%s old), resets %s",
				w.Pool, w.Window, ago(w.Age), w.ResetsAt.UTC().Format(time.RFC3339))
		}
		return fmt.Sprintf("%s %s stale reading (%s old)", w.Pool, w.Window, ago(w.Age))
	}
	if w.Gate == quota.GateWeeklyPace {
		return fmt.Sprintf("%s %s %s used, pace %s, resets %s",
			w.Pool, w.Window, formatPct(w.Used), formatPct(w.Limit), w.ResetsAt.UTC().Format(time.RFC3339))
	}
	if w.ResetPassed {
		return fmt.Sprintf("%s %s %s used, limit %s, reset passed",
			w.Pool, w.Window, formatPct(w.Used), formatPct(w.Limit))
	}
	return fmt.Sprintf("%s %s %s used, limit %s, resets %s",
		w.Pool, w.Window, formatPct(w.Used), formatPct(w.Limit), w.ResetsAt.UTC().Format(time.RFC3339))
}

// formatQuotaStatus formats each configured pool and its windows for hyp status. A pool in
// shadow mode (ADR 0026) is marked as such, and its closed gates read "would refuse", as
// they stop no claim.
func formatQuotaStatus(checks []quota.PoolCheck) []string {
	if len(checks) == 0 {
		return nil
	}
	lines := make([]string, 0, len(checks)*3)
	for _, c := range checks {
		state := "open"
		if !c.Allowed {
			state = "closed"
		}
		if c.Shadow {
			state += ", shadow"
		}
		lines = append(lines, fmt.Sprintf("quota %s (%s): %s (weekly share %s, window reserve %s, cost %s for %d running)",
			c.Pool.Name, c.Pool.Harness, state,
			formatPct(c.Pool.WeeklyShare), formatPct(c.Pool.WindowReserve),
			formatPct(c.Cost), c.Running))
		for _, w := range c.Windows {
			lines = append(lines, formatQuotaWindowStatus(c.Pool, w))
		}
	}
	return lines
}

func formatQuotaWindowStatus(p quota.Pool, w quota.WindowCheck) string {
	closed := "closed"
	if p.Shadow {
		closed = "would refuse"
	}
	state := "open"
	if !w.Allowed {
		state = closed
	}
	if w.Missing {
		detail := missingDetail(w.Reason)
		if w.Gate == quota.GateWindowReserve {
			return fmt.Sprintf("  %-10s %s, limit %s [%s: %s]", w.Window, detail, formatPct(w.Limit), w.Gate, state)
		}
		return fmt.Sprintf("  %-10s %s [%s: %s]", w.Window, detail, w.Gate, state)
	}
	metric := "pace " + formatPct(w.Limit)
	if w.Gate == quota.GateWindowReserve {
		metric = "limit " + formatPct(w.Limit)
	}
	reset := "resets " + w.ResetsAt.UTC().Format(time.RFC3339)
	if w.Gate == quota.GateWindowReserve && w.ResetPassed {
		reset = "reset passed (" + w.ResetsAt.UTC().Format(time.RFC3339) + ")"
	}
	if w.Stale {
		return fmt.Sprintf("  %-10s %s used, %s, %s [%s: %s, stale %s > %s]",
			w.Window, formatPct(w.Used), metric, reset, w.Gate, closed, ago(w.Age), ago(p.MaxAge))
	}
	return fmt.Sprintf("  %-10s %s used, %s, %s [%s: %s]",
		w.Window, formatPct(w.Used), metric, reset, w.Gate, state)
}

func missingDetail(reason string) string {
	switch {
	case strings.Contains(reason, "missing usage snapshot"):
		return "missing usage snapshot"
	case strings.Contains(reason, "unreadable usage snapshot"):
		return "unreadable usage snapshot"
	default:
		return "missing reading"
	}
}

func formatPct(v float64) string {
	if v == 0 {
		return "0%"
	}
	s := fmt.Sprintf("%.1f", v*100)
	if s == "-0.0" {
		return "0%"
	}
	return strings.TrimSuffix(s, ".0") + "%"
}
