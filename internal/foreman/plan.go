package foreman

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// KindContextGated is the Needs you kind when a parked lane whose diff touches agent-context
// files cannot be resumed automatically (ADR 0017 ruling 2). It is never wakeable.
const KindContextGated = lanerec.KindContextGated

// Pane states, as the foreman's Rex script sees the lane's pane.
const (
	PaneAlive   = "alive"   // the pane exists and its program runs
	PaneExited  = "exited"  // the pane exists but the harness has ended
	PaneMissing = "missing" // no pane carries the lane's label
)

// The actions a step can be.
const (
	ActNone      = "none"      // nothing to do this tick
	ActPush      = "push"      // the lane ended its turn with unpushed work: Hyperion pushes it
	ActAutoMerge = "automerge" // the pull request opened with merge.auto set: arm GitHub's auto-merge
	ActRebase    = "rebase"    // the pull request is green and behind the default branch: Hyperion rebases it
	ActWake      = "wake"      // send the lane back to work
	ActEscalate  = "escalate"  // routed lane failed repeatedly: move up one model class and restart
	ActPark      = "park"      // the lane hit a harness usage limit: wait for the reset
	ActResume    = "resume"    // a parked lane's reset time has passed: resume its session
	ActNeedsYou  = "needs-you" // a human must look
	ActReview    = "review"    // CI is green: the item goes to In review
	ActReviewer  = "reviewer"  // tier M: a fresh reviewer reads the head once, before the push
	ActClose     = "close"     // the pull request merged: finish the lane
)

// The tier M reviewer's kinds (docs/adr/0023-prove-a-lane-by-tier.md). KindReviewerBlocked is a
// wakeable failure: the lane fixes what the reviewer found, within the wake budget.
// KindReviewerRounds is never woken for: the reviewer sent the lane back more often than
// MaxReviewerRounds, and a person decides.
const (
	KindReviewerBlocked = lanerec.KindReviewerBlocked
	KindReviewerRounds  = "reviewer_rounds"
)

// MaxReviewerRounds is how many times the reviewer may send a lane back with blocking
// findings. It is the wake budget, so one rule counts both: the next blocking review goes to
// Needs you.
const MaxReviewerRounds = MaxWakes

// ClaimGrace is how long after a claim a lane is not judged for want of a pane or a stalled
// harness: about three ticks of the foreman's default minute. A tick can land between the
// claim and the pane that carries the lane's label, and the first harness is then starting.
const ClaimGrace = 3 * time.Minute

// Facts is everything the plan knows about one lane, gathered by the caller. The plan is a
// pure function of it.
type Facts struct {
	Item       board.Item
	Gated      string // the human gate the item is under, "" if none
	Local      bool   // this host holds the lane's claim
	Dir        string // the project root, for the commands in the plan
	Worktree   string
	Branch     string
	Entries    []journal.Entry
	Pane       string
	Headless   bool   // no terminal: Pane is alive while the lane's turn lock is held, exited otherwise
	Harness    string // the lane's harness (claude, agy)
	Pool       string // the quota pool for this lane's harness (defaults to Harness)
	Screen     string // the lane's pane text, if read: checked for harness usage-limit messages
	ScreenHash string // hash of Screen, if read
	Choke      Choke
	Now        time.Time // when this tick looks: the claim's grace is measured to it
	DiffStat   string    // git diff --stat of the lane against its base, for the failure note

	Ahead      int    // commits on the lane's branch that the base has not
	Head       string // the lane's HEAD
	Pushed     string // what hyp last pushed from the branch, "" if never
	Rewritten  bool   // Pushed is not an ancestor of Head (the lane rebased or amended): push needs --force
	AutoRebase bool   // the adapter's rebase.auto: owner opted in to the foreman calling hyp rebase
	AutoMerge  string // [merge] auto from the default branch's adapter ("squash", "merge", "rebase"), "" when unset

	// Operator is a lane the operator's own session works (hyp claim --self): it has no pane
	// or heartbeat to judge, and the session is never acted on. Choke, Pane, Pushed's turn
	// logic and AutoRebase are ignored for it.
	Operator bool

	// PR is the verdict of this tick's look at the pull request, nil if there is none or it
	// was not looked at. Fetched says it was looked for.
	PR *watch.Verdict

	// Reviews are the pull request's reviews (read when the pull request is open) and
	// Reviewers is review.reviewers read from the adapter on the repository's default branch.
	Reviews        []watch.Review
	Reviewers      []string
	HasReviewReply bool // the lane's worktree holds a non-empty .hyperion/review-reply.md

	// ClaimGate is the pause and run-budget state for claiming a replacement lane after a
	// merged pull request closes this one. Zero value allows claiming.
	ClaimGate ClaimGateInput

	// ContextFiles are the agent-context files (ADR 0017) touched by the lane's diff against
	// its base. When non-empty, the foreman plans no automatic wake (nor review wake or park
	// resume): a red run or a choke goes straight to Needs you, naming the files.
	ContextFiles []string

	// Tier is the lane's derived review tier (board.TierS, TierM or TierL). ReviewerStep says
	// the adapter on the default branch was read, so `hyp reviewer` decides for a tier M head
	// before the push: it reads the head with the reviewer review.reviewer names, or, with
	// "none", journals reviewer_skipped with why "off" and lets the push go on.
	Tier         string
	ReviewerStep bool
	ReviewerOff  bool // that adapter says "none": the step only journals the skip

	// Model routing and escalation state. When Routed is false (all pinned lanes), the lane
	// never escalates and goes to Needs you as before.
	Routed     bool           // true only for lanes claimed via model=auto or [models] route = true
	Model      string         // the lane's current concrete model
	ModelClass string         // the lane's current model class ("small", "medium", "large", or "pinned")
	Models     adapter.Models // the adapter's [models] table for mapping the next class on escalation
}

// Op is one thing the foreman's script does. The script runs only what the plan prints, in
// order, and stops at the first that fails: it has no judgement of its own.
type Op struct {
	Op     string   `json:"op"`               // hyp, send, key, reopen or close_pane
	Argv   []string `json:"argv,omitempty"`   // hyp: its arguments (the binary is the script's)
	Stdin  string   `json:"stdin,omitempty"`  // hyp: "screen" feeds it the pane's text
	Text   string   `json:"text,omitempty"`   // send: typed into the pane
	Key    string   `json:"key,omitempty"`    // key: a key name rex send-key knows
	Prompt string   `json:"prompt,omitempty"` // reopen: the harness resumes its session with it
	Fresh  bool     `json:"fresh,omitempty"`  // reopen: start a fresh harness session from launch argv (a failure wake, or a model escalation)
	Note   string   `json:"note,omitempty"`   // what it is for, for the log
}

// Step is the plan for one lane on this tick.
type Step struct {
	Item          string `json:"item"`
	Ref           string `json:"ref,omitempty"`
	Action        string `json:"action"`
	Kind          string `json:"kind,omitempty"`
	Reason        string `json:"reason"`
	Ops           []Op   `json:"ops,omitempty"`
	ClaimNext     bool   `json:"claim_next,omitempty"`      // after the ops succeed, the lane's slot is free: claim again
	ClaimBlocked  string `json:"claim_blocked,omitempty"`   // why claim_next was withheld: paused, max_claims, until
	NoClaimReason string `json:"no_claim_reason,omitempty"` // human-readable reason claim_next was withheld
	PR            int    `json:"pr,omitempty"`
	// RecheckSecs is when the caller should ask again for this lane, in seconds, instead of
	// waiting a whole interval: a hookless lane's pane is idle but has not yet been still long
	// enough to count as a turn end. Only the caller's schedule changes; nothing is decided here.
	RecheckSecs int `json:"recheck_seconds,omitempty"`
	// Record is a failure the caller journals before the ops run, so the brief the wake
	// rewrites carries it.
	Record *Failure `json:"record,omitempty"`
	// Review is a reviewer's CHANGES_REQUESTED review this step wakes the lane for. The caller
	// saves it beside the journal before the ops run so `hyp lane review-wake` journals it and
	// `hyp brief` puts it in "Review to address".
	Review *ReviewWake `json:"review,omitempty"`
	// Park is the usage-limit park this step records (ActPark) or resumes from (ActResume).
	Park *Park `json:"park,omitempty"`
	// Escalation is the model-class escalation planned by ActEscalate (routed lanes only).
	Escalation *Escalation `json:"escalation,omitempty"`
}

// Failure is what CI said, as a journal "failure" entry.
type Failure struct {
	Kind   string `json:"kind"`
	Head   string `json:"head"`
	Reason string `json:"reason"`
	Output string `json:"output"`
	// Log is the end of the failing jobs' logs. The caller fills it in, once, before it
	// journals the failure: planning reads no logs.
	Log string `json:"log,omitempty"`
}

// WakeText is what a woken lane is told. It is fixed text: what failed is in the brief that
// `hyp brief` rewrites first, never pasted from CI into the pane.
func WakeText(kind string) string {
	return "Hyperion woke you (" + kind + "). .hyperion/brief.md was just rewritten: read it, fix what failed, commit, and end your turn. Do not wait for CI; the foreman wakes you again."
}

// Plan decides what the foreman does for one lane. Human gates are absolute: an item under
// one is never moved to In review, and never merged; the plan hands it to a human. Nothing
// here merges a pull request.
func Plan(f Facts) Step {
	s := Step{Item: f.Item.ID, Ref: f.Item.Ref(), Action: ActNone, RecheckSecs: f.Choke.RecheckSecs}
	if f.PR != nil {
		s.PR = f.PR.PR
	}
	ctxFiles := normalizedContextFiles(f.ContextFiles)
	none := func(format string, a ...any) Step {
		s.Reason = fmt.Sprintf(format, a...)
		return s
	}
	// hyp puts -C after the command, and after the subcommand of one that has them: flags
	// parse only after the last command word.
	hyp := func(stdin string, argv ...string) Op {
		n := 1
		if argv[0] == "board" || argv[0] == "lane" {
			n = 2
		}
		out := append(append(append([]string{}, argv[:n]...), "-C", f.Dir), argv[n:]...)
		return Op{Op: "hyp", Argv: out, Stdin: stdin}
	}
	needsYou := func(kind, reason string, closePane bool) Step {
		s.Action, s.Kind, s.Reason = ActNeedsYou, kind, reason
		s.Ops = []Op{hyp("screen", "needs-you", "--kind", kind, "--reason", reason, "--screen", "-", f.Item.ID)}
		if closePane && f.Pane == PaneAlive {
			s.Ops = append(s.Ops, Op{Op: "close_pane", Note: "the lane is stuck: its screen is saved"})
		}
		return s
	}
	// wake answers a failure the lane can fix: a wake while the budget lasts, else a human.
	// When the lane's diff against its base touches agent-context files (ADR 0017 ruling 2),
	// no automatic wake is planned: the failure goes straight to Needs you, naming the files.
	wake := func(kind, reason string, prep ...Op) Step {
		if len(ctxFiles) > 0 {
			return needsYou(kind, reason+" ("+contextGateNote(ctxFiles)+")", kind == KindChoked)
		}
		// A reopen starts a second harness on the lane's session and worktree. Whatever the
		// pane says, one that beat a moment ago is running: leave it be.
		if f.Pane != PaneAlive && harnessBeating(f.Choke) {
			return none("the pane is %s, but the harness beat %ds ago: not reopening a session that runs", f.Pane, f.Choke.BeatAgeSecs)
		}
		d, err := Decide(f.Entries, kind)
		if err == nil {
			if esc, ok := shouldEscalate(f, kind, d, reason); ok {
				s.Action, s.Kind = ActEscalate, kind
				s.Reason = fmt.Sprintf("escalating model class %s -> %s (%s): %s", esc.FromClass, esc.ToClass, esc.ToModel, esc.Reason)
				s.Escalation = &esc
				s.Ops = append(s.Ops, prep...)
				if f.Pane == PaneAlive {
					s.Ops = append(s.Ops, Op{Op: "close_pane", Note: "stop the harness on the lower model class before escalating"})
				}
				s.Ops = append(s.Ops,
					hyp("", "lane", "escalate", "--class", esc.ToClass, "--model", esc.ToModel, "--kind", kind, "--reason", esc.Reason, f.Item.ID),
					hyp("", "brief", f.Item.ID),
					Op{Op: "reopen", Prompt: EscalateText(esc.FromClass, esc.ToClass, kind), Fresh: true, Note: "restart the lane on the escalated model class"},
				)
				return s
			}
		}
		if err != nil || d.Action != Wake {
			why := reason
			if err == nil {
				why = reason + " (" + d.Reason + ")"
			}
			return needsYou(kind, why, kind == KindChoked)
		}
		s.Action, s.Kind, s.Reason = ActWake, kind, reason
		s.Ops = append(s.Ops, prep...)
		s.Ops = append(s.Ops, hyp("", "brief", f.Item.ID), hyp("", "wake-decision", "--record", "--reason", reason, f.Item.ID, kind))
		switch {
		case reopensFresh(f, kind):
			freshOps(f, &s, hyp)
		case kind == KindChoked && f.Pane == PaneAlive:
			// A stalled harness is nudged, not told the old news again.
			s.Ops = append(s.Ops, Op{Op: "key", Key: "escape"}, Op{Op: "send", Text: "status?"}, Op{Op: "key", Key: "enter"})
		case f.Pane == PaneAlive:
			s.Ops = append(s.Ops, Op{Op: "send", Text: WakeText(kind), Note: inPlaceNote(f, kind)}, Op{Op: "key", Key: "enter"})
		default:
			note := inPlaceNote(f, kind)
			if note == "" {
				note = "the harness is not running: resume its session"
			}
			s.Ops = append(s.Ops, Op{Op: "reopen", Prompt: WakeText(kind), Note: note})
		}
		return s
	}
	// reviewWake wakes a lane for a reviewer's CHANGES_REQUESTED review. It spends no CI wake,
	// moves In review -> In progress when needed, journals review_wake with the review ID,
	// rewrites the brief with "Review to address", and wakes the session.
	reviewWake := func(pr int, rev watch.Review, round int) Step {
		if len(ctxFiles) > 0 {
			reason := fmt.Sprintf("changes requested by %s on PR #%d (%s)", rev.Author, pr, contextGateNote(ctxFiles))
			return needsYou(KindReviewChanges, reason, false)
		}
		if f.Pane != PaneAlive && harnessBeating(f.Choke) {
			return none("the pane is %s, but the harness beat %ds ago: not reopening a session that runs", f.Pane, f.Choke.BeatAgeSecs)
		}
		reason := fmt.Sprintf("changes requested by %s on PR #%d (round %d of %d)", rev.Author, pr, round, MaxReviewRounds-1)
		s.Action, s.Kind, s.Reason = ActWake, KindReviewChanges, reason
		s.Review = &ReviewWake{PR: pr, Round: round, Review: rev}
		if f.Item.Status == board.InReview {
			s.Ops = append(s.Ops, hyp("", "board", "move", f.Item.ID, board.InProgress))
		}
		rwArgs := []string{"lane", "review-wake", "--review-id", rev.ID, "--pr", strconv.Itoa(pr), "--author", rev.Author, "--round", strconv.Itoa(round)}
		if rev.Commit != "" {
			rwArgs = append(rwArgs, "--head", rev.Commit)
		}
		rwArgs = append(rwArgs, f.Item.ID)
		s.Ops = append(s.Ops, hyp("", rwArgs...), hyp("", "brief", f.Item.ID))
		note := inPlaceNote(f, KindReviewChanges)
		switch {
		case reopensFresh(f, KindReviewChanges):
			freshOps(f, &s, hyp)
		case f.Pane == PaneAlive:
			s.Ops = append(s.Ops, Op{Op: "send", Text: ReviewWakeText(), Note: note}, Op{Op: "key", Key: "enter"})
		default:
			if note == "" {
				note = "the harness is not running: resume its session for review feedback"
			}
			s.Ops = append(s.Ops, Op{Op: "reopen", Prompt: ReviewWakeText(), Note: note})
		}
		return s
	}

	if !f.Local {
		return none("lane %s is held by another host", f.Item.Lane)
	}
	// A merged pull request ends the lane, whatever else is true, even one a human merged
	// out of Needs you.
	if f.PR != nil && f.PR.Verdict == watch.Merged {
		gate := f.ClaimGate
		if gate.Now.IsZero() {
			gate.Now = f.Now
		}
		d := CheckClaim(gate)
		s.Action, s.Reason, s.ClaimNext = ActClose, f.PR.Reason, d.Allow
		if !d.Allow {
			s.ClaimBlocked, s.NoClaimReason = d.StoppedBy, d.Reason
		}
		s.Ops = []Op{
			hyp("", "board", "move", f.Item.ID, board.Done),
			hyp("", "lane", "done", f.Item.ID),
		}
		if f.Pane != PaneMissing && !f.Operator {
			s.Ops = append(s.Ops, Op{Op: "close_pane", Note: "the lane is done"})
		}
		return s
	}
	if f.Item.Status == board.NeedsYou {
		return none("waiting for a human (Needs you)")
	}
	if f.PR != nil && f.PR.Verdict == watch.Closed {
		return needsYou(watch.KindPRClosed, f.PR.Reason, false)
	}
	// A lane the operator paused is left as it is: no wake, nudge, reopen, escalation, park,
	// push or Needs you, whatever its pane or CI says. The merge, Needs you and closed pull
	// request above are facts a person's pause does not change. `hyp lane release` ends it.
	if Held(f.Entries) {
		return none("held by the operator: hyp lane release resumes it")
	}
	// A project halt (`hyp foreman halt`) holds every lane the same way, at once: nothing is
	// woken, nudged, pushed, rebased or escalated, and no lane is killed. The merge, Needs you
	// and closed pull request above are facts a halt does not change. `hyp foreman resume`
	// ends it.
	if h := f.ClaimGate.Halted; h != nil {
		return none("%s: hyp foreman resume resumes every lane", FormatHalt(*h, f.Now))
	}
	// An operator-run lane, after the acts that hold for every lane (another host's lane, a
	// merge, Needs you, a closed pull request). The operator's session works it and it has no
	// pane and no hooks, so everything that acts on a session, or judges one from a pane or a
	// heartbeat, is out: a wake, a reopen, keys, closing the pane, a choke or a permission
	// prompt, the push that follows a turn, and recording a failure (the operator sees red CI
	// in `hyp status` and `hyp next`). Nor is the branch rebased, with or without rebase.auto:
	// a rebase and a forced push under a session that works in that worktree would pull its
	// commits out from under it, so the operator runs `hyp rebase` when they choose. What
	// stays touches the board only: In review when CI is green on the head the session pushed,
	// and Needs you under a human gate or after a closed pull request, where a person decides.
	if f.Operator {
		if f.PR == nil {
			return none("operator-run: no pull request to look at yet")
		}
		v := f.PR
		if rev, rounds := EvaluateReviews(f.Reviews, f.Reviewers, f.Head, PushedAt(f.Entries), ReviewWokenIDs(f.Entries, v.PR)); rev != nil {
			if rounds >= MaxReviewRounds {
				return needsYou(KindReviewRounds, ThreeReviewRoundsReason, false)
			}
			return none("operator-run: changes requested by %s on PR #%d: the operator's session handles it", rev.Author, v.PR)
		}
		if v.Review == watch.ReviewChangesRequested {
			return none("operator-run: changes requested: the operator's session handles it")
		}
		if v.Verdict != watch.Green {
			return none("operator-run: %s (%s): the operator's session handles it", v.Verdict, v.Reason)
		}
		if f.Pushed == "" || f.Head != f.Pushed {
			return none("operator-run: CI is green, but the session has work beyond the push")
		}
		if f.Gated != "" {
			return needsYou(KindGate, fmt.Sprintf("CI is green; the item is under the human gate %q, so a person decides", f.Gated), false)
		}
		if f.Item.Status == board.InReview {
			return none("in review: %s", v.URL)
		}
		s.Action, s.Reason = ActReview, "CI is green: "+v.Reason
		s.Ops = []Op{hyp("", "in-review", "--pr", v.URL, f.Item.ID)}
		return s
	}

	// A headless turn takes no keys and no second turn beside it: whatever the journal or the
	// pull request says is acted on when it has ended.
	if f.Headless && f.Pane == PaneAlive {
		return none("working: its turn is running")
	}

	// A lane that hit a harness usage limit is parked until the reset: no wake is spent and
	// nothing is posted (ADR 0013). A merged or closed pull request, and Needs you, still
	// ran above.
	if park, ok := ActivePark(f.Entries); ok {
		if f.Now.Before(park.ResetAt) {
			return none("parked until %s (pool %s): waiting for reset", park.ResetAt.UTC().Format(time.RFC3339), park.Pool)
		}
		if len(ctxFiles) > 0 {
			return needsYou(KindContextGated, fmt.Sprintf("usage limit reset passed (%s, pool %s) (%s)", park.ResetAt.UTC().Format(time.RFC3339), park.Pool, contextGateNote(ctxFiles)), false)
		}
		if f.Pane != PaneAlive && harnessBeating(f.Choke) {
			return none("the pane is %s, but the harness beat %ds ago: not reopening a session that runs", f.Pane, f.Choke.BeatAgeSecs)
		}
		p := park
		s.Action = ActResume
		s.Reason = fmt.Sprintf("usage limit reset passed (%s, pool %s): resuming session", park.ResetAt.UTC().Format(time.RFC3339), park.Pool)
		s.Park = &p
		if f.Pane == PaneAlive {
			s.Ops = append(s.Ops, Op{Op: "send", Text: ResumeText()}, Op{Op: "key", Key: "enter"})
		} else {
			s.Ops = append(s.Ops, Op{Op: "reopen", Prompt: ResumeText(), Note: "the usage limit reset has passed: resume the lane's session"})
		}
		s.Ops = append(s.Ops, hyp("", "lane", "resume", "--pool", park.Pool, "--reset-at", park.ResetAt.UTC().Format(time.RFC3339), f.Item.ID))
		return s
	}
	if f.Screen != "" && (f.ScreenHash == "" || f.ScreenHash != LastParkScreenHash(f.Entries)) {
		if hit, ok := DetectLimit(f.Harness, f.Screen, f.Now); ok {
			pool := f.Pool
			if pool == "" {
				pool = f.Harness
			}
			if pool == "" {
				pool = hit.Harness
			}
			harness := f.Harness
			if harness == "" {
				harness = hit.Harness
			}
			p := Park{
				Pool:       pool,
				Harness:    harness,
				ResetAt:    hit.ResetAt.UTC(),
				ParkedAt:   f.Now.UTC(),
				Reason:     hit.Reason,
				ScreenHash: f.ScreenHash,
			}
			s.Action = ActPark
			s.Reason = fmt.Sprintf("hit usage limit on pool %s; parked until %s", pool, hit.ResetAt.UTC().Format(time.RFC3339))
			s.Park = &p
			argv := []string{"lane", "park", "--pool", pool, "--reset-at", hit.ResetAt.UTC().Format(time.RFC3339)}
			if harness != "" {
				argv = append(argv, "--harness", harness)
			}
			if hit.Reason != "" {
				argv = append(argv, "--reason", hit.Reason)
			}
			if f.ScreenHash != "" {
				argv = append(argv, "--screen-hash", f.ScreenHash)
			}
			argv = append(argv, f.Item.ID)
			s.Ops = []Op{hyp("", argv...)}
			return s
		}
	}

	state := f.Choke.State
	if !f.Headless && state != StateTurnEnded && state != StatePermissionPrompt && f.Pane != PaneAlive {
		// A lane claimed a moment ago has its first harness starting, and its pane may not
		// carry the label yet: it is neither missing nor choked.
		if i := LastClaim(f.Entries); i >= 0 && f.Now.Sub(f.Entries[i].Time) < ClaimGrace {
			return none("claimed %s ago: waiting for its pane (pane %s)", Age(f.Now, f.Entries[i].Time), f.Pane)
		}
		// A pane that is gone, or whose harness exited, cannot finish a turn. Treat it as a
		// stall: the session is resumed, within the same budget.
		state = StateChoked
		f.Choke.Reason = "the harness is not running (pane " + f.Pane + ")"
	}
	switch state {
	case StatePermissionPrompt:
		return needsYou(KindPermissionPrompt, "the harness is waiting for a permission only a human can give", false)
	case StateChoked, StateStale:
		return wake(KindChoked, f.Choke.Reason)
	case StateWorking:
		return none("working: %s", f.Choke.Reason)
	}

	// The turn ended.
	if f.Choke.TurnFailed {
		return wake(KindVerifyFailed, "the lane's own verify failed twice")
	}
	if f.Pushed == "" || f.Head != f.Pushed || f.HasReviewReply {
		if f.Ahead == 0 {
			return needsYou("no_commits", "the lane ended its turn without a commit", false)
		}
		// hyp push ran commands.pre_pr on this very head and it failed: pushing again would
		// fail the same way. The lane fixes it with a new commit, within its wakes. A woken
		// lane that found nothing to fix (a flaky check) ends its turn with the head unchanged
		// and a clean tree: the push goes on, which reruns commands.pre_pr, and only a second
		// real failure counts toward the wakes and the same-failure rule. A review reply with no
		// new commit is the same: its head is the pushed one, and only a failure since that push
		// counts.
		prePRRerun := false
		if why, ok := prePRFailedAt(f.Entries, f.Head); ok {
			if !prePRWokenUnchanged(f.Entries, f.Head) {
				return wake(KindPrePRFailed, why)
			}
			prePRRerun = true
		}
		// Tier M: a fresh reviewer reads this head once, before it is pushed (with the reviewer
		// off, the step only journals that it did not). Its answer is
		// keyed to the head, so a new commit is read again, and a passed or skipped review lets
		// the push go on. Blocking findings wake the lane, up to the cap. It comes after the
		// pre_pr check above, so no review is spent on a head hyp push already refused.
		if f.ReviewerStep && f.Tier == board.TierM && (f.Pushed == "" || f.Head != f.Pushed) {
			e, ok := ReviewerAt(f.Entries, f.Head)
			switch {
			case !ok:
				s.Action, s.Reason = ActReviewer, "tier M: a fresh reviewer reads this head before it is pushed"
				if f.ReviewerOff {
					s.Reason = "tier M: the reviewer is off, so this head is journaled as skipped before it is pushed"
				}
				s.Ops = []Op{hyp("", "reviewer", f.Item.ID)}
				return s
			case e.Kind == lanerec.KindReviewerBlocked:
				if n := ReviewerRounds(f.Entries); n > MaxReviewerRounds {
					return needsYou(KindReviewerRounds, fmt.Sprintf("the reviewer sent the lane back %d times with blocking findings (cap %d)", n-1, MaxReviewerRounds), false)
				}
				return wake(KindReviewerBlocked, "the reviewer found blocking points in this head (they are in the brief)")
			}
		}
		if n := pushFailures(f.Entries); n >= lanerec.MaxVerifyTries {
			return needsYou(KindPushFailed, fmt.Sprintf("hyp push failed %d times", n), false)
		}
		argv := []string{"push", "-C", f.Worktree}
		reason := "the lane ended its turn with commits that are not pushed"
		switch {
		case f.Pushed != "" && f.Head == f.Pushed && f.HasReviewReply:
			reason = "the lane wrote a review reply without code changes: posting reply and requesting review"
		case f.Pushed != "" && f.Rewritten:
			argv = append(argv, "--force")
			reason = "the lane rebased its branch: pushing with lease"
		}
		if prePRRerun {
			reason = "the woken lane changed nothing since commands.pre_pr failed (head unchanged, tree clean): pushing again to rerun it"
		}
		s.Action, s.Kind, s.Reason = ActPush, "", reason
		s.Ops = []Op{{Op: "hyp", Argv: argv, Note: "the lane has no credential: Hyperion pushes and opens the pull request"}}
		return s
	}
	if f.PR == nil {
		return none("pushed; no pull request to look at yet")
	}
	v := f.PR
	// Right after a lane's pull request opens, arm GitHub's auto-merge when the default
	// branch's adapter opts in (ADR 0008), unless the item is human-gated or touches
	// agent-context files (ADR 0017 ruling 2). Attempt once per PR: a failure is journaled
	// for hyp brief and does not fail or block the lane.
	if f.AutoMerge != "" && v.PR > 0 && !v.Draft && f.Gated == "" && len(ctxFiles) == 0 && !AutoMergeAttempted(f.Entries, v.PR) {
		s.Action = ActAutoMerge
		s.Reason = fmt.Sprintf("pull request #%d opened with merge.auto = %s: arming auto-merge", v.PR, f.AutoMerge)
		s.Ops = []Op{hyp("", "automerge", "--item", f.Item.ID, strconv.Itoa(v.PR))}
		return s
	}
	if rev, rounds := EvaluateReviews(f.Reviews, f.Reviewers, f.Head, PushedAt(f.Entries), ReviewWokenIDs(f.Entries, v.PR)); rev != nil {
		if rounds >= MaxReviewRounds {
			return needsYou(KindReviewRounds, ThreeReviewRoundsReason, false)
		}
		return reviewWake(v.PR, *rev, rounds)
	}
	if HasPendingReviewWake(f.Entries) {
		return needsYou(KindReviewNoReply, "the lane ended its turn after a review wake without a commit or review reply", false)
	}
	switch v.Verdict {
	case watch.Pending:
		return none("%s", v.Reason)
	case watch.Green:
		if f.Gated != "" {
			return needsYou(KindGate, fmt.Sprintf("CI is green; the item is under the human gate %q, so a person decides", f.Gated), false)
		}
		if f.AutoRebase && v.OutOfDate() && !v.Draft && v.Review != "changes_requested" && (v.Head == "" || v.Head == f.Head) {
			if kind, why, ok := rebaseFailedAt(f.Entries, f.Head); ok {
				return wake(kind, why)
			}
			if why, ok := prePRFailedSincePush(f.Entries); ok {
				return wake(KindPrePRFailed, why)
			}
			if n := pushFailures(f.Entries); n >= lanerec.MaxVerifyTries {
				return needsYou(KindPushFailed, fmt.Sprintf("hyp push failed %d times", n), false)
			}
			base := v.Base
			if base == "" {
				base = "the default branch"
			}
			s.Action, s.Reason = ActRebase, fmt.Sprintf("pull request #%d is out of date with %s: rebasing onto the default branch", v.PR, base)
			s.Ops = []Op{{Op: "hyp", Argv: []string{"rebase", "-C", f.Worktree}, Note: "bring the branch up to date with the default branch"}}
			return s
		}
		if f.Item.Status == board.InReview {
			return none("in review: %s", v.URL)
		}
		s.Action, s.Reason = ActReview, "CI is green: "+v.Reason
		s.Ops = []Op{hyp("", "in-review", "--pr", v.URL, f.Item.ID)}
		return s
	case watch.Red:
		// If hyp rebase already failed with a conflict on this head, its journal entry holds
		// the conflicting files and git output: wake directly so the brief keeps them instead
		// of replacing Last failure with GitHub's bare conflict line.
		if v.Kind == watch.KindConflict {
			if kind, why, ok := rebaseFailedAt(f.Entries, f.Head); ok && kind == watch.KindConflict {
				return wake(watch.KindConflict, why)
			}
		}
		s.Record = &Failure{Kind: v.Kind, Head: v.Head, Reason: v.Reason, Output: failureOutput(*v)}
		if IsWakeable(v.Kind) {
			w := wake(v.Kind, v.Reason)
			w.Record = s.Record
			return w
		}
		n := needsYou(v.Kind, v.Reason, false)
		n.Record = s.Record
		return n
	case watch.NoStart, watch.Deadline:
		n := needsYou(v.Kind, v.Reason, false)
		n.Record = &Failure{Kind: v.Kind, Head: v.Head, Reason: v.Reason, Output: failureOutput(*v)}
		return n
	}
	return none("pull request verdict %s", v.Verdict)
}

// ReviewerAt is the tier M reviewer's entry for the commit sha in this run (passed, blocked or
// skipped), or false when no review was journaled for it. One entry per head is what makes the
// reviewer run once per head.
func ReviewerAt(entries []journal.Entry, sha string) (journal.Entry, bool) {
	es := Run(entries)
	for i := len(es) - 1; i >= 0; i-- {
		switch es[i].Kind {
		case lanerec.KindReviewerPassed, lanerec.KindReviewerBlocked, lanerec.KindReviewerSkipped:
			if sha != "" && str(es[i], "sha") == sha {
				return es[i], true
			}
		}
	}
	return journal.Entry{}, false
}

// ReviewerRounds is how many reviews of this run found blocking points.
func ReviewerRounds(entries []journal.Entry) int {
	n := 0
	for _, e := range Run(entries) {
		if e.Kind == lanerec.KindReviewerBlocked {
			n++
		}
	}
	return n
}

// harnessBeating says whether the lane's hooks fired within ClaimGrace, in this run: a sign
// that a harness runs for its session, whatever the pane says. A Stop is the end of a turn,
// not a sign that the harness is still there.
func harnessBeating(c Choke) bool {
	return c.BeatEvent != "" && c.BeatEvent != "Stop" && time.Duration(c.BeatAgeSecs)*time.Second < ClaimGrace
}

// failureOutput is what a failing check says, for the brief: names, conclusions, and where
// the log is. Text a check's author wrote is cut and fenced by the brief, as data.
func failureOutput(v watch.Verdict) string {
	var b strings.Builder
	b.WriteString(v.Reason + "\n")
	for _, f := range v.Failing {
		fmt.Fprintf(&b, "\n%s: %s\n", f.Name, f.Conclusion)
		if f.Title != "" {
			b.WriteString("  title: " + f.Title + "\n")
		}
		if f.Summary != "" {
			b.WriteString("  summary: " + f.Summary + "\n")
		}
		if f.URL != "" {
			b.WriteString("  details: " + f.URL + "\n")
		}
		if f.Log != "" {
			b.WriteString("  log: " + f.Log + "\n")
		}
	}
	if len(v.Pending) > 0 {
		b.WriteString("\nstill pending: " + strings.Join(v.Pending, ", ") + "\n")
	}
	return b.String()
}

// prePRFailedAt says whether the latest push attempt of this run, since the lane's latest push
// or claim, was stopped by commands.pre_pr at head, and gives the reason hyp journaled. A
// wake in between does not hide it; a new commit does, since head then differs.
func prePRFailedAt(entries []journal.Entry, head string) (string, bool) {
	for i := len(entries) - 1; i >= 0; i-- {
		switch e := entries[i]; e.Kind {
		case lanerec.KindPrePRFailed:
			if str(e, "sha") != head {
				return "", false
			}
			why := str(e, "reason")
			if why == "" {
				why = "commands.pre_pr failed before the pull request was opened"
			}
			return why, true
		case lanerec.KindPush, lanerec.KindClaim:
			return "", false
		}
	}
	return "", false
}

// prePRWokenUnchanged says whether the lane was woken for a commands.pre_pr failure at head
// and ended that turn with head unchanged and a clean tree: the Stop hook's verify entry,
// written after the wake, names head and says the tree was not dirty. Such a lane found
// nothing to fix, so the failure may have been a flake, and a push reruns pre_pr. A new
// pre_pr_failed after the wake (the rerun failed too) ends it, so that failure is counted as
// a real one. It reads the journal alone and is meant to follow prePRFailedAt.
func prePRWokenUnchanged(entries []journal.Entry, head string) bool {
	clean := false
	for i := len(entries) - 1; i >= 0; i-- {
		switch e := entries[i]; e.Kind {
		case lanerec.KindVerifyPassed:
			// Only the Stop hook's own runs: a rebase or a pre_pr pass names a source.
			if dirty, _ := e.Fields["dirty"].(bool); str(e, "sha") == head && !dirty && str(e, "source") == "" {
				clean = true
			}
		case lanerec.KindWake:
			if str(e, "failure_kind") == KindPrePRFailed {
				return clean
			}
		case lanerec.KindPrePRFailed, lanerec.KindPush, lanerec.KindClaim:
			return false
		}
	}
	return false
}

// rebaseFailedAt says whether the latest rebase attempt of this run, since the lane's latest
// push, rebase, claim or Needs you, failed at head, and returns its failure kind and reason.
// A wake in between does not hide it: if the woken lane ended without rebasing, it is woken
// again until its budget runs out; a new commit changes head, and a new push or handback from
// Needs you starts fresh.
func rebaseFailedAt(entries []journal.Entry, head string) (kind, reason string, ok bool) {
	for i := len(entries) - 1; i >= 0; i-- {
		switch e := entries[i]; e.Kind {
		case lanerec.KindRebaseFailed:
			if str(e, "from") != head {
				return "", "", false
			}
			kind = str(e, "failure_kind")
			if kind == "" {
				kind = "rebase_error"
			}
			reason = str(e, "reason")
			if reason == "" {
				reason = "hyp rebase failed"
			}
			return kind, reason, true
		case lanerec.KindPush, lanerec.KindRebase, lanerec.KindClaim, lanerec.KindNeedsYou:
			return "", "", false
		}
	}
	return "", "", false
}

// prePRFailedSincePush says whether commands.pre_pr failed (for example on a rebased tree
// inside hyp rebase before the branch was restored) since the lane's latest push, rebase,
// claim or Needs you.
func prePRFailedSincePush(entries []journal.Entry) (string, bool) {
	for i := len(entries) - 1; i >= 0; i-- {
		switch e := entries[i]; e.Kind {
		case lanerec.KindPrePRFailed:
			why := str(e, "reason")
			if why == "" {
				why = "commands.pre_pr failed before the pull request was updated"
			}
			return why, true
		case lanerec.KindPush, lanerec.KindRebase, lanerec.KindClaim, lanerec.KindNeedsYou:
			return "", false
		}
	}
	return "", false
}

// pushFailures counts the failed pushes since the lane's latest successful push, claim or
// Needs you. A push that posted commits but failed to post its review reply does not reset
// the failure count so retrying a broken reply comment cannot loop forever.
func pushFailures(entries []journal.Entry) int {
	n := 0
	for i := len(entries) - 1; i >= 0; i-- {
		switch entries[i].Kind {
		case lanerec.KindPushFailed:
			n++
		case lanerec.KindPush:
			if str(entries[i], "review_reply_error") == "" {
				return n
			}
		case lanerec.KindClaim, lanerec.KindNeedsYou:
			return n
		}
	}
	return n
}

// PRNumber is the pull request the latest push of this run opened or updated, or 0. It is
// never found by branch name: a name used before, or by a fork, would name another pull
// request, and the foreman closes lanes on what a pull request says.
func PRNumber(entries []journal.Entry) int {
	entries = Run(entries)
	for i := len(entries) - 1; i >= 0; i-- {
		if e := entries[i]; e.Kind == lanerec.KindPush {
			switch v := e.Fields["pr"].(type) {
			case float64:
				if v > 0 {
					return int(v)
				}
			case int:
				return v
			case string:
				n, _ := strconv.Atoi(v)
				return n
			}
		}
	}
	return 0
}

// Age is how long ago t was, for a person.
func Age(now, t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%dm", int(d/time.Hour), int(d/time.Minute)%60)
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}

func normalizedContextFiles(files []string) []string {
	if len(files) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(files))
	out := make([]string, 0, len(files))
	for _, f := range files {
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

func contextGateNote(files []string) string {
	const maxShow = 10
	shown := files
	suffix := ""
	if len(shown) > maxShow {
		suffix = fmt.Sprintf(", and %d more", len(shown)-maxShow)
		shown = shown[:maxShow]
	}
	return "no automatic wake: diff touches agent-context files: " + strings.Join(shown, ", ") + suffix
}
