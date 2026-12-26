package main

import (
	"context"
	"errors"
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
	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
	"github.com/tidefox/gh-hyperion/internal/sandbox"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

const laneUsage = `  gh-hyperion lane done [-C dir] [--force] [--json] <item>
      Finishes a lane. Runs the adapter's commands.cleanup in the lane's worktree, removes
      the worktree (git refuses one with uncommitted work; --force removes it anyway, and
      goes on past a failed cleanup or a lane this host has no record of), deletes the
      local branch when the lane's pull request merged at its tip or it has no commits
      beyond the base (anything else stays and says why; never force-deleted, never touches
      a remote branch), appends a "close" line to the journal, and clears the item's Lane
      on the board, which frees the slot (once the journal is closed, a headless lane's
      stream is rewritten without its partial messages; a failure there is a warning and
      leaves the file), and then deletes the item's claim lock on GitHub
      (refs/hyperion/claims/<item>, ADR 0019; one already gone is not an error, and a failed
      delete is a warning and a lock_release_failed journal line, not a failed close). It can
      be run again: a step already done is skipped, and a rerun retries a delete that failed.
      --force also drops a stale claim lock on an item that holds no lane (hyp brief and hyp
      next name them). When the lane's pull request merged at its tip, it also moves the item to
      Done ("status Done"; an item already there is left alone, and a failed board write is
      reported as "status not set: ..." without undoing the close). A lane closed any other
      way, or with --force, keeps its Status: where that item goes is a person's decision.
      Exit 0 on success, 1 on a refusal or error, 2 on bad usage.
  gh-hyperion lane start [-C dir] [claim flags] [<item>]
  gh-hyperion lane start [-C dir] --reopen [--prompt text] [--fresh] <item>
      Starts a lane with no terminal. The first form claims as hyp claim does, with its flags,
      then starts the lane's runner (hyp lane headless) in a session of its own, so it goes on
      when this command or its terminal ends; its output is appended to <item>.runner.log in
      the state directory. The second form runs the next turn of a claimed lane, telling it
      --prompt, in a new session with --fresh; it refuses while a turn of the lane is running.
      The runner's environment is the launch's, without the credentials claim names.
      Operator-run lanes are refused, as is a pane lane left from before (ADR 0035). A start
      that fails after the claim leaves the lane claimed and says how to reopen it. Prints JSON
      once the turn has begun. Exit 0 on a start, 1 on a refusal or error, 2 on bad usage.
      A folder not yet trusted is refused before any change, with --reopen too: run hyp there
      once, on a terminal, and answer its question (docs/adr/0037-open-as-an-app.md).
  gh-hyperion lane headless [-C dir] [--prompt text] <item>
      Runs one turn of a lane as claude -p and returns when claude does. It is what hyp lane
      start and hyp foreman run start.
      The stream goes to <item>.stream.jsonl in the state directory. A turn past
      deadlines.lane_turn_minutes is stopped with its processes. Exit 0 when the journal
      has the turn's verify pass, 1 otherwise, 2 on bad usage.
  gh-hyperion lane tail [-C dir] [--follow] <item>
      Prints what a lane is doing, from the state directory alone (no GitHub call, no
      change). A headless lane's stream: the model's text, one line per tool call with its
      status (ok, error, denied, running, no result), and a card when a turn ends. A pane
      lane has no stream: its journal events and heartbeat are printed instead. <item> is the
      board item's ID, or its issue as owner/name#N, #N or N. --follow goes on until
      interrupted, printing a tool call once its result is known. Exit 0 on success, 1 on an
      error, 2 on bad usage.
  gh-hyperion lane record [-C dir] <item>
      Prints a claimed lane's record as JSON, from the state directory: what its turns are run
      from (the command, the variables to remove, the settings). <item> is the board item's ID.
      Never reads the worktree, which the agent controls. The record holds no token
      (ADR 0021), so nothing secret is printed.
  gh-hyperion lane sweep [-C dir] [--dry-run] [--json]
      Removes local branches and their worktrees whose GitHub pull request merged at the
      exact local tip (with no open PR for the branch) and whose worktree is clean (no
      tracked or untracked change, and no ignored file other than plain build output).
      Everything else is kept with its reason; fails closed on GitHub errors. Never touches
      the main checkout, the worktree the command runs in, or the default branch, and never
      uses --force (deletes branches by update-ref at the verified tip). Also prunes stale
      worktrees and remote tracking refs on origin, and lists (never deletes) remote
      branches whose pull request merged at the remote head.
      A worktree that holds an open lane (a lane record in the state directory names it) is
      closed as "lane done" would, under the same checks: Hyperion's own files in its
      .hyperion directory are not work (the brief, the record copy, the hooks and their
      .gitignore), any other file there is, and so is any of them in a worktree with no
      lane record. Closing frees the lane's slot and closes its journal too; the output
      says "closed lane <slot> <item>".
      Exit 0 on success, 1 on error, 2 on bad usage.
  gh-hyperion lane park [-C dir] --pool p --reset-at rfc3339 [--harness h] [--reason text] [--screen-hash h] [--json] <item>
      Journals a usage-limit park ("parked") for a lane so the foreman waits for the reset
      without spending a wake or posting on GitHub, and holds back new claims on that pool
      until --reset-at (ADR 0013). Repeatable for the same pool and reset time.
  gh-hyperion lane resume [-C dir] [--pool p] [--reset-at rfc3339] [--json] <item>
      Journals "resumed" for a parked lane once the foreman has resumed its session after
      the usage-limit reset. Repeatable.
  gh-hyperion lane review-wake [-C dir] --review-id id --pr n [--author login] [--head sha] [--round n] [--json] <item>
      Journals "review_wake" once per review ID for a lane woken to address a reviewer's
      CHANGES_REQUESTED review, carrying any bounded review payload saved by hyp tick.
      Repeatable.
  gh-hyperion lane report [-C dir] [--json] "<reason>"
      For a lane that is blocked (its environment is broken, or the task is unclear) and has
      no other way to hand itself back. Run inside the lane's worktree. Journals "report"
      with the reason (one line, cut at 300 bytes and marked "..." when cut), then moves the lane's item to
      Needs you with failure kind "blocked" and the same reason, as hyp needs-you does: the
      issue gets one line and the move is journaled. The foreman does not wake a lane in
      Needs you, so nothing wakes it until the operator hands it back. Outside a lane's
      worktree it refuses and changes nothing. Exit 0 on success, 1 on a refusal or error,
      2 on bad usage.
  gh-hyperion lane say [-C dir] [--json] <item> "<msg>"
      Leaves the operator's note for the running lane of an item: journals "say" with the
      message, and the lane's next brief (the one hyp brief writes before a wake) carries it
      once under Operator note; later briefs leave it out, and the journal keeps it. The
      message is one line, at most 500 bytes (a longer one is refused, not cut) and passes
      commands.scan. Refuses an item with no running lane on this host, an empty message,
      and a run from inside a lane's worktree: a lane does not steer itself or another.
      Changes no board Status. Exit 0 on success, 1 on a refusal or error, 2 on bad usage.
  gh-hyperion lane hold [-C dir] [--json] <item>
      Pauses a running lane without killing it: journals "hold", and the foreman neither wakes,
      nudges, reopens, escalates, parks, pushes nor sends to Needs you a held lane, whatever its
      turn or CI says (a merged pull request still closes it). hyp status shows it as "held".
      A turn that is running goes on; the harness is not touched. Refuses an item with no running lane
      on this host, an operator-run lane (nothing judges it, so there is nothing to hold), and
      a run from inside a lane's worktree. Holding a held lane changes nothing. Exit 0 on
      success, 1 on a refusal or error, 2 on bad usage.
  gh-hyperion lane release [-C dir] [--json] <item>
      Ends a hold: journals "release", and the foreman acts on the lane again on its next tick,
      judging it by what its turn and heartbeats did meanwhile (a hold does not pause the
      harness). Releasing a lane that is not held changes nothing. Same refusals as hold.
  gh-hyperion lane stop [-C dir] [--to Ready|Inbox] [--json] <item>
      Ends a running lane and returns its item to the board: ends its turn with every process
      of it, moves the item to --to (default Ready), frees the slot, journals "stop" and
      "close", removes the lane's record from the state directory and releases the claim lock.
      The branch and the worktree stay, with everything in them. If the turn cannot be ended,
      nothing is changed. A step that fails after that is named, and running it again finishes
      the stop. A pane lane left from before (ADR 0035) has a session hyp cannot end: it says
      so, and you close its terminal. Same refusals as hold, except that an operator-run lane
      can be stopped (it has no turn to end). Exit 0 on success, 1 on a refusal or error, 2 on
      bad usage.
  gh-hyperion lane override [-C dir] --reason "<text>" [--json] <item>
      Lifts one gate ADR 0024 allows and gives the lane its item back: the same-failure Needs
      you (the same failure twice in a row) and the Needs you a lane's own hyp lane report
      made. It moves the item to the status it left (In progress), journals "override" with
      the reason, the gate and the head SHA of the lane's branch, and leaves the reason as an
      operator note in the lane's next brief. hyp stats counts overrides. It never lifts the
      owner's approval, a human gate, CI or the verdict at the head. Refuses, changing nothing,
      without --reason (exit 2), an item not in Needs you, any other gate, an item with no
      running lane on this host, a reason over the size cap or one commands.scan stops, and a
      run from inside a lane's worktree. Exit 0 on success, 1 on a refusal or error, 2 on bad
      usage.
  gh-hyperion lane fresh-session [-C dir] <item>
      Gives a Claude lane's record and launch command a new session ID, so the foreman can
      reopen it in a fresh session for a failure wake.
  gh-hyperion lane escalate [-C dir] --class small|medium|large --model m --kind k [--reason text] [--json] <item>
      Moves a routed lane up one model class: updates its state-directory record and launch
      command to the higher class and model, and appends "escalate" to its journal with the
      reason. Refuses pinned lanes. Repeatable.`

// cleanupWait bounds the adapter's cleanup command.
const cleanupWait = 10 * time.Minute

func laneCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "headless" {
		return laneHeadlessCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "start" {
		return laneStartCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "tail" {
		return laneTailCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "record" {
		return laneRecordCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "sweep" {
		return laneSweepCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "park" {
		return laneParkCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "resume" {
		return laneResumeCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "review-wake" {
		return laneReviewWakeCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "escalate" {
		return laneEscalateCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "fresh-session" {
		return laneFreshSessionCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "report" {
		return laneReportCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "say" {
		return laneSayCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "hold" {
		return laneHoldCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "release" {
		return laneReleaseCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "stop" {
		return laneStopCmd(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "override" {
		return laneOverrideCmd(args[1:], stdout, stderr)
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

func laneParkCmd(args []string, stdout, stderr io.Writer) int {
	var dir, pool, resetStr, harness, reason, screenHash string
	var asJSON bool
	fs := flag.NewFlagSet("lane park", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&pool, "pool", "", "the quota pool that hit its limit")
	fs.StringVar(&resetStr, "reset-at", "", "when the usage limit resets (RFC 3339)")
	fs.StringVar(&harness, "harness", "", "the lane's harness")
	fs.StringVar(&reason, "reason", "", "the limit message seen in the pane")
	fs.StringVar(&screenHash, "screen-hash", "", "the hash of the pane when parked")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 || strings.TrimSpace(pool) == "" || strings.TrimSpace(resetStr) == "" {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	resetAt, err := time.Parse(time.RFC3339, strings.TrimSpace(resetStr))
	if err != nil {
		fmt.Fprintln(stderr, "lane park: invalid --reset-at:", err)
		return 2
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "lane park:", err)
		return 1
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "lane park:", err)
		return 1
	}
	jr.Now = clock
	p := foreman.Park{
		Pool:       strings.TrimSpace(pool),
		Harness:    strings.TrimSpace(harness),
		ResetAt:    resetAt.UTC(),
		Reason:     oneLine(reason, 300),
		ScreenHash: strings.TrimSpace(screenHash),
	}
	recorded, err := foreman.RecordPark(jr, a.Project.Name, rest[0], p)
	if err != nil {
		fmt.Fprintln(stderr, "lane park:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "lane park", struct {
			Item     string `json:"item"`
			Pool     string `json:"pool"`
			ResetAt  string `json:"reset_at"`
			Recorded bool   `json:"recorded"`
		}{Item: rest[0], Pool: p.Pool, ResetAt: p.ResetAt.Format(time.RFC3339), Recorded: recorded})
	}
	if recorded {
		fmt.Fprintf(stdout, "%s parked on pool %s until %s\n", rest[0], p.Pool, p.ResetAt.Format(time.RFC3339))
	} else {
		fmt.Fprintf(stdout, "%s is already parked on pool %s until %s\n", rest[0], p.Pool, p.ResetAt.Format(time.RFC3339))
	}
	return 0
}

func laneResumeCmd(args []string, stdout, stderr io.Writer) int {
	var dir, pool, resetStr string
	var asJSON bool
	fs := flag.NewFlagSet("lane resume", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&pool, "pool", "", "the quota pool that reset")
	fs.StringVar(&resetStr, "reset-at", "", "the reset time that passed (RFC 3339)")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	var resetAt time.Time
	if strings.TrimSpace(resetStr) != "" {
		if resetAt, err = time.Parse(time.RFC3339, strings.TrimSpace(resetStr)); err != nil {
			fmt.Fprintln(stderr, "lane resume: invalid --reset-at:", err)
			return 2
		}
		resetAt = resetAt.UTC()
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "lane resume:", err)
		return 1
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "lane resume:", err)
		return 1
	}
	jr.Now = clock
	recorded, err := foreman.RecordResume(jr, a.Project.Name, rest[0], strings.TrimSpace(pool), resetAt)
	if err != nil {
		fmt.Fprintln(stderr, "lane resume:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "lane resume", struct {
			Item     string `json:"item"`
			Pool     string `json:"pool,omitempty"`
			Recorded bool   `json:"recorded"`
		}{Item: rest[0], Pool: strings.TrimSpace(pool), Recorded: recorded})
	}
	if recorded {
		fmt.Fprintf(stdout, "%s resumed\n", rest[0])
	} else {
		fmt.Fprintf(stdout, "%s is not parked\n", rest[0])
	}
	return 0
}

func laneReviewWakeCmd(args []string, stdout, stderr io.Writer) int {
	var dir, reviewID, author, head string
	var pr, round int
	var asJSON bool
	fs := flag.NewFlagSet("lane review-wake", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&reviewID, "review-id", "", "the GitHub review ID")
	fs.IntVar(&pr, "pr", 0, "the pull request number")
	fs.StringVar(&author, "author", "", "the reviewer's login")
	fs.StringVar(&head, "head", "", "the commit SHA reviewed")
	fs.IntVar(&round, "round", 0, "the review round number")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 || strings.TrimSpace(reviewID) == "" || pr < 0 || round < 0 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "lane review-wake:", err)
		return 1
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "lane review-wake:", err)
		return 1
	}
	jr.Now = clock
	rw := foreman.ReviewWake{
		PR:    pr,
		Round: round,
		Review: watch.Review{
			ID:     strings.TrimSpace(reviewID),
			Author: strings.TrimSpace(author),
			Commit: strings.TrimSpace(head),
		},
	}
	recorded, err := foreman.RecordReviewWake(jr, a.Project.Name, rest[0], rw)
	if err != nil {
		fmt.Fprintln(stderr, "lane review-wake:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "lane review-wake", struct {
			Item     string `json:"item"`
			ReviewID string `json:"review_id"`
			PR       int    `json:"pr,omitempty"`
			Recorded bool   `json:"recorded"`
		}{Item: rest[0], ReviewID: rw.Review.ID, PR: pr, Recorded: recorded})
	}
	if recorded {
		fmt.Fprintf(stdout, "%s review_wake recorded (%s)\n", rest[0], rw.Review.ID)
	} else {
		fmt.Fprintf(stdout, "%s already woke for review %s\n", rest[0], rw.Review.ID)
	}
	return 0
}

func laneEscalateCmd(args []string, stdout, stderr io.Writer) int {
	var dir, class, model, kind, reason string
	var asJSON bool
	fs := flag.NewFlagSet("lane escalate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&class, "class", "", "target model class (small, medium, or large)")
	fs.StringVar(&model, "model", "", "concrete target model name")
	fs.StringVar(&kind, "kind", "", "failure kind that triggered escalation (ci_failed or choked)")
	fs.StringVar(&reason, "reason", "", "why the lane escalated")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 || strings.TrimSpace(class) == "" || strings.TrimSpace(model) == "" || strings.TrimSpace(kind) == "" {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "lane escalate:", err)
		return 1
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "lane escalate:", err)
		return 1
	}
	jr.Now = clock
	esc, recorded, err := foreman.RecordEscalate(jr, a.Project.Name, rest[0], class, model, kind, oneLine(reason, 300))
	if err != nil {
		fmt.Fprintln(stderr, "lane escalate:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "lane escalate", struct {
			Item       string             `json:"item"`
			Escalation foreman.Escalation `json:"escalation"`
			Recorded   bool               `json:"recorded"`
		}{Item: rest[0], Escalation: esc, Recorded: recorded})
	}
	if recorded {
		fmt.Fprintf(stdout, "%s escalated %s -> %s (%s)\n", rest[0], esc.FromClass, esc.ToClass, esc.ToModel)
	} else {
		fmt.Fprintf(stdout, "%s already escalated to %s (%s)\n", rest[0], esc.ToClass, esc.ToModel)
	}
	return 0
}

// laneFreshSessionCmd gives a Claude lane's record a new session ID, before the foreman
// reopens it fresh for a failure wake.
func laneFreshSessionCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	fs := flag.NewFlagSet("lane fresh-session", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "lane fresh-session:", err)
		return 1
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "lane fresh-session:", err)
		return 1
	}
	if err := foreman.RecordFreshSession(jr, a.Project.Name, rest[0]); err != nil {
		fmt.Fprintln(stderr, "lane fresh-session:", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s has a new session\n", rest[0])
	return 0
}

// reportKind is the failure kind of a lane's own report. No wake can fix it, so the foreman
// treats it as a move to Needs you at once.
const reportKind = "blocked"

// reportReasonMax bounds the reason a lane reports: one line, as long as other reasons.
const reportReasonMax = 300

// reportWait bounds a report: the journal, the board and the line on the issue.
const reportWait = 2 * time.Minute

// laneReportCmd lets a lane that is blocked hand itself back: it journals the reason and moves
// the item to Needs you, so a person looks and the foreman wakes nothing.
func laneReportCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	var asJSON bool
	fs := flag.NewFlagSet("lane report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the lane's worktree")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	reason := oneLine(strings.Join(rest, " "), reportReasonMax)
	if err != nil || reason == "" {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), reportWait)
	defer cancel()
	var res needsYouResult
	if socket := os.Getenv(hook.SocketEnv); socket != "" {
		res, err = reportToRunner(ctx, socket, reason)
	} else {
		res, err = doLaneReport(ctx, dir, reason, stderr)
	}
	if err != nil {
		fmt.Fprintln(stderr, "lane report:", err)
		if res.Item != "" && asJSON {
			printJSON(stdout, stderr, "lane report", res)
		}
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "lane report", res)
	}
	if !res.Moved && res.Commented {
		fmt.Fprintf(stdout, "%s is already in Needs you\n", res.Item)
	} else {
		fmt.Fprintf(stdout, "%s moved to Needs you: %s\n", res.Item, res.Line)
	}
	return 0
}

// doLaneReport finds the lane dir is the worktree of, from the state directory's record and
// never from the worktree, and files its report.
func doLaneReport(ctx context.Context, dir, reason string, stderr io.Writer) (needsYouResult, error) {
	jr, err := journal.New("")
	if err != nil {
		return needsYouResult{}, err
	}
	rec, err := lanerec.FindState(jr, dir)
	if errors.Is(err, lanerec.ErrNoLane) {
		return needsYouResult{}, fmt.Errorf("not in a lane: run it from the worktree of a claimed lane (no lane record names a worktree above %s)", dir)
	}
	if err != nil {
		return needsYouResult{}, err
	}
	return fileReport(ctx, jr, rec, dir, reason, stderr)
}

// fileReport journals a lane's report and hands the item to a person, with the adapter of the
// project at dir. A report repeated for the same reason, as after a board or comment failure,
// journals once.
func fileReport(ctx context.Context, jr *journal.Journal, rec lanerec.Info, dir, reason string, stderr io.Writer) (needsYouResult, error) {
	a, _, err := loadProject(dir)
	if err != nil {
		return needsYouResult{}, err
	}
	if a.Project.Name != rec.Project {
		return needsYouResult{}, fmt.Errorf("the lane belongs to project %s, but %s is project %s", rec.Project, dir, a.Project.Name)
	}
	entries, err := jr.Read(rec.Project, rec.Item)
	if err != nil {
		return needsYouResult{}, err
	}
	if last, ok := lastEntry(entries, lanerec.KindReport); !ok || last.Fields["reason"] != reason || last.Time.Before(claimTime(entries)) {
		jr.Now = clock
		if _, err := jr.Append(rec.Project, rec.Item, lanerec.KindReport, map[string]any{"reason": reason}); err != nil {
			return needsYouResult{}, err
		}
	}
	return doNeedsYou(ctx, dir, rec.Item, reportKind, reason, "", stderr)
}

// doneResult says what `lane done` did.
type doneResult struct {
	Item          string          `json:"item"`
	Branch        string          `json:"branch,omitempty"`
	BranchDeleted bool            `json:"branch_deleted,omitempty"`
	Worktree      string          `json:"worktree,omitempty"`
	Cost          *quota.LaneCost `json:"cost,omitempty"`
	Steps         []string        `json:"steps"` // one line per step, done or skipped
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
	case item.Lane == "" && (force || lockReleasePending(entries)):
		// The lane is already free: what is left is a claim lock a delete failed to drop,
		// or a stale one that --force names.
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
		// Run from inside a lane clone, -C is not the repository the branch is kept in.
		if _, ok := clonedir.Top(repo.Dir); ok {
			repo.Dir = root
		}
		// The cleanup and the sandbox are the main checkout's to say: -C may name a lane's
		// directory, whose adapter the lane can edit.
		ra, _, err := loadProject(root)
		if err != nil {
			return doneResult{}, err
		}
		rec, err := lane.ReadState(jr, a.Project.Name, item.ID)
		if err != nil {
			rec = lane.Info{Project: a.Project.Name, Item: item.ID}
		}
		rec.Root, rec.Worktree = root, res.Worktree
		if mode, _ := claim.Fields["mode"].(string); mode == lanerec.ModeOperator {
			rec.Mode = mode
		}
		if err := finishWorktree(ctx, ra, rec, repo, &res, force, step, stderr); err != nil {
			return doneResult{}, err
		}
	}
	merged := false
	if res.Branch != "" {
		merged = finishBranch(ctx, repo, item, entries, base, &res, step, stderr)
	}
	// A merged pull request finishes its item; anything else leaves the Status to a person.
	closeFields := map[string]any{
		"worktree": res.Worktree, "branch": res.Branch, "branch_deleted": res.BranchDeleted, "forced": force,
	}
	if merged && !force {
		finishItem(ctx, t, item, closeFields, step)
		if closeFields["status"] == board.Done {
			finishSplitParents(ctx, t, item.ID, closeFields, step)
		}
	}
	if open {
		lanerec.SummarizeRun(entries).ApplyFields(closeFields)
		recordCloseUsage(ctx, jr.Root, claim, entries, item.Size, merged, closeFields, &res, stderr)
		recordTurnCost(claim, entries, item.Size, merged, closeFields, &res)
		if res.Cost != nil {
			step("%s", res.Cost.Describe())
		}
		if _, err := jr.Append(a.Project.Name, item.ID, lane.KindClose, closeFields); err != nil {
			return doneResult{}, err
		}
		step("journal closed")
		if err := lane.TrimStream(jr, a.Project.Name, item.ID); err != nil {
			step("stream not trimmed: %v", err)
			fmt.Fprintf(stderr, "lane done: warning: the stream was left as it was: %v\n", err)
		}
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
	// The lane is free on the board; only now is its claim lock dropped, so a claim that sees
	// the lock gone sees the lane gone too (ADR 0019).
	releaseDoneLock(ctx, a, repo, jr, item.ID, lockReleasePending(entries), step, stderr)
	// Last, so that nothing it does can stop the close.
	if merged && !force {
		archiveAfterDone(ctx, t, item.ID, step, stderr)
	}
	return res, nil
}

// archivePerClose is the most items one `lane done` archives, and archiveWait the longest it
// spends on that; a backlog goes a few at a time, or at once with `board archive`.
const (
	archivePerClose = 5
	archiveWait     = 30 * time.Second
)

// archiveAfterDone runs `board archive`'s step after a merge. The item just closed stays, so
// `lane done` can be run on it again. A failure is a warning.
func archiveAfterDone(ctx context.Context, t board.Tracker, closed string, step func(string, ...any), stderr io.Writer) {
	ctx, cancel := context.WithTimeout(ctx, archiveWait)
	defer cancel()
	done, err := archiveDone(ctx, t, archiveKeep, archivePerClose, false, closed)
	if len(done) > 0 {
		step("archived %d old %s items", len(done), board.Done)
	}
	if err != nil {
		step("old %s items not archived: %v", board.Done, err)
		fmt.Fprintf(stderr, "lane done: warning: could not archive old %s items: %v\n", board.Done, err)
	}
}

// releaseDoneLock drops the item's claim lock on GitHub once its lane is free. A lock that is
// already gone is not an error. A failed delete never fails `lane done`: it is a warning and
// a lock_release_failed journal line, and running `lane done` again tries it once more.
func releaseDoneLock(ctx context.Context, a *adapter.Adapter, repo lane.Repo, jr *journal.Journal, item string, retry bool, step func(string, ...any), stderr io.Writer) {
	fail := func(err error) {
		step("claim lock not released: %v", err)
		fmt.Fprintf(stderr, "lane done: could not release the claim lock on %s (%v); run lane done again to retry\n", item, err)
		if _, jerr := jr.Append(a.Project.Name, item, lanerec.KindLockReleaseFail, map[string]any{"ref": claimRef(item), "error": err.Error()}); jerr != nil {
			fmt.Fprintln(stderr, "lane done: could not journal lock_release_failed:", jerr)
		}
	}
	rem, err := repo.Remote(ctx, a.Project.Base)
	if err != nil {
		fail(err)
		return
	}
	gh, err := openGitHub(ctx, rem.Owner, rem.Repo, lockPerms, stderr)
	if err != nil {
		fail(err)
		return
	}
	defer gh.Close()
	switch err := gh.DeleteRef(ctx, rem.Owner, rem.Repo, claimRef(item)); {
	case errors.Is(err, ghapp.ErrRefNotFound):
		step("claim lock already gone")
	case err != nil:
		fail(err)
		return
	default:
		step("claim lock released")
	}
	if retry {
		if _, jerr := jr.Append(a.Project.Name, item, lanerec.KindLockReleased, map[string]any{"ref": claimRef(item)}); jerr != nil {
			fmt.Fprintln(stderr, "lane done: could not journal lock_released:", jerr)
		}
	}
}

// recordCloseUsage records the harness's usage snapshot on the close journal line and, when
// the claim line carried a snapshot for the same pool, records the lane's measured quota cost
// with its model, size and outcome (merged, CI attempts, wakes). Missing snapshots or a
// failing poll never block closing a lane.
func recordCloseUsage(ctx context.Context, stateRoot string, claim journal.Entry, entries []journal.Entry, itemSize string, merged bool, closeFields map[string]any, res *doneResult, stderr io.Writer) {
	harness, _ := claim.Fields["harness"].(string)
	model, _ := claim.Fields["model"].(string)
	size, _ := claim.Fields["size"].(string)
	if strings.TrimSpace(size) == "" {
		size = itemSize
	}
	startSnap, hasStart := quota.SnapshotFromField(claim.Fields["usage"])
	preferredPool := ""
	var since time.Time
	if hasStart {
		preferredPool = startSnap.Pool
		for _, w := range startSnap.Windows {
			if w.SeenAt.After(since) {
				since = w.SeenAt
			}
		}
	}
	if harness != "" {
		if cfgDir, err := quota.DefaultConfigDir(); err == nil {
			if cfg, err := quota.LoadConfig(cfgDir); err == nil && len(cfg.PoolsForHarness(harness)) > 0 {
				if err := quota.PollHarnessSince(ctx, stateRoot, cfg, harness, model, since, clock()); err != nil {
					fmt.Fprintf(stderr, "lane done: usage poll (%s): %v\n", harness, err)
				}
			}
		}
	}
	endSnap, hasEnd := readHarnessSnapshot(stateRoot, harness, preferredPool)
	if !hasEnd {
		return
	}
	closeFields["usage"] = endSnap
	if !hasStart {
		return
	}
	outcome := quota.LaneOutcomeFromJournal(entries, merged)
	if cost, ok := quota.MeasureLaneCost(startSnap, endSnap, harness, model, size, outcome); ok {
		cost.Effort, _ = claim.Fields["effort"].(string)
		closeFields["cost"] = cost
		res.Cost = &cost
	}
}

// recordTurnCost adds a headless lane's measured cost, the sum of its turns, to the cost the
// close journals. A host with no usage pool has no estimate, and records the turns alone.
func recordTurnCost(claim journal.Entry, entries []journal.Entry, itemSize string, merged bool, closeFields map[string]any, res *doneResult) {
	turns, headless := quota.RunTurnCost(entries)
	if !headless {
		return
	}
	if res.Cost == nil {
		harness, _ := claim.Fields["harness"].(string)
		model, _ := claim.Fields["model"].(string)
		size, _ := claim.Fields["size"].(string)
		if strings.TrimSpace(size) == "" {
			size = itemSize
		}
		effort, _ := claim.Fields["effort"].(string)
		res.Cost = &quota.LaneCost{
			Effort:  effort,
			Harness: harness, Model: model, ModelClass: quota.ModelClass(model), Size: size,
			Outcome: quota.LaneOutcomeFromJournal(entries, merged),
		}
	}
	res.Cost.Source, res.Cost.Turns = quota.CostTurns, &turns
	closeFields["cost"] = *res.Cost
}

// finishItem moves the item of a lane whose pull request merged to Done. An item already
// there is not written. A board write that fails does not undo the close: it is reported as
// a step and recorded in fields, which the close's journal line carries.
func finishItem(ctx context.Context, t board.Tracker, item board.Item, fields map[string]any, step func(string, ...any)) {
	if item.Status == board.Done {
		step("status already %s", board.Done)
		fields["status"] = board.Done
		return
	}
	if _, err := t.Move(ctx, item.ID, board.Done); err != nil {
		step("status not set: %v", err)
		fields["status_error"] = err.Error()
		return
	}
	step("status %s", board.Done)
	fields["status"] = board.Done
}

// finishSplitParents moves to Done each split parent whose last part has just merged, so what
// depends on it can be claimed. A parent that holds a lane is left to that lane. Like
// finishItem, a board call that fails is reported and journaled, and does not undo the close.
func finishSplitParents(ctx context.Context, t board.Tracker, part string, fields map[string]any, step func(string, ...any)) {
	items, err := t.List(ctx, "")
	if err != nil {
		step("split parents not checked: %v", err)
		fields["parents_error"] = err.Error()
		return
	}
	var moved []string
	for _, p := range lane.FinishedSplitParents(items, part) {
		if p.Lane != "" {
			step("split parent %s left as it is: it holds lane %s", lane.Describe(p), p.Lane)
			// Its own parents wait for it.
			break
		}
		if _, err := t.Move(ctx, p.ID, board.Done); err != nil {
			step("split parent %s not moved: %v", lane.Describe(p), err)
			fields["parents_error"] = err.Error()
			break
		}
		step("split parent %s: status %s, its parts are done", lane.Describe(p), board.Done)
		moved = append(moved, p.ID)
	}
	if len(moved) > 0 {
		fields["parents_done"] = moved
	}
}

// commandRunner is how to run one of the project's commands, as the adapter writes it, on rec's
// lane. The command runs the lane's code, so on a host that sandboxes its lanes it runs in a
// sandbox of its own with env set inside (ADR 0038), and it is an error when it cannot: nothing
// runs unsandboxed instead. Elsewhere, and for an operator-run lane, which is the operator's
// session, it is plain.
func commandRunner(ctx context.Context, a *adapter.Adapter, rec lane.Info, written string, env map[string]string, plain hook.Runner) (hook.Runner, error) {
	box := sandboxOf(a)
	if box == nil || rec.Operator() {
		limits := a.Host.Limits()
		return func(ctx context.Context, dir, command string, timeout time.Duration) (string, int, bool) {
			return plain(sandbox.WithLimits(ctx, limits), dir, command, timeout)
		}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxWait)
	defer cancel()
	if err := box.TryCommand(ctx, rec, written, env); err != nil {
		return nil, err
	}
	return box.CommandRunner(rec, written, env), nil
}

// finishWorktree runs the project's cleanup in a lane's worktree and removes it. A worktree
// that is already gone is skipped, so the command can be run again. a is the main checkout's
// adapter.
func finishWorktree(ctx context.Context, a *adapter.Adapter, rec lane.Info, repo lane.Repo, res *doneResult, force bool, step func(string, ...any), stderr io.Writer) error {
	wt, cleanup := res.Worktree, a.Commands.Cleanup
	if _, err := os.Stat(wt); err != nil {
		step("worktree %s already gone", wt)
		forgetDir(ctx, repo, step)
		return nil
	}
	// A lane clone holds the only copy of its branch, and a cleanup may remove the directory.
	if lane.IsClone(wt) {
		if err := repo.KeepBranch(ctx, wt, force); err != nil {
			return fmt.Errorf("%w (--force removes it anyway)", err)
		}
		step("branch %s fetched from %s", res.Branch, wt)
	}
	var run hook.Runner
	var expanded string
	if cleanup != "" {
		var err error
		if expanded, err = adapter.ExpandRoot(cleanup, rec.Root); err != nil {
			return fmt.Errorf("commands.cleanup: %w", err)
		}
		env := map[string]string{"HYPERION_PROJECT": rec.Project, "HYPERION_ITEM": rec.Item, "HYPERION_BRANCH": res.Branch, "HYPERION_WORKTREE": wt}
		run, err = commandRunner(ctx, a, rec, cleanup, env, func(ctx context.Context, dir, command string, timeout time.Duration) (string, int, bool) {
			var vars []string
			for k, v := range env {
				vars = append(vars, k+"="+v)
			}
			return hook.Shell(ctx, dir, command, vars, timeout)
		})
		switch {
		case err == nil:
		case !force:
			return fmt.Errorf("cleanup `%s` did not run: %w; --force removes the lane without it", expanded, needsSandbox(ctx, rec, err))
		default:
			fmt.Fprintf(stderr, "lane done: cleanup `%s` did not run (%v); going on, --force\n", expanded, err)
			step("cleanup not run: no sandbox, forced past")
		}
	}
	if run != nil {
		out, code, timedOut := run(ctx, wt, expanded, cleanupWait)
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
		forgetDir(ctx, repo, step)
		step("worktree %s removed by the cleanup", wt)
		return nil
	}
	if err := repo.RemoveWorktree(ctx, wt, force); err != nil {
		return fmt.Errorf("%w (--force removes a worktree with uncommitted work)", err)
	}
	step("worktree %s removed", wt)
	return nil
}

// forgetDir drops what the repository records of a lane directory that is already gone.
func forgetDir(ctx context.Context, repo lane.Repo, step func(string, ...any)) {
	repo.Git(ctx, "worktree", "prune")
	if err := repo.ReleaseClones(ctx); err != nil {
		step("removed clones not released: %v", err)
	}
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
// reason. Never force-deletes, never touches a remote branch. It reports whether the lane's
// pull request merged at the branch's tip, which is what lets its item finish.
func finishBranch(ctx context.Context, repo lane.Repo, item board.Item, entries []journal.Entry, base string, res *doneResult, step func(string, ...any), stderr io.Writer) (merged bool) {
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
		return false
	}
	if !d.Delete {
		step("branch %s kept (%s)", branch, d.Reason)
		return false
	}
	// Delete is true for a merged pull request at the tip, and for a branch with no commits
	// beyond base, for which no pull request was read: only the first is a merge.
	merged = chk.PR != nil && strings.EqualFold(chk.PR.State, "merged")
	if err := repo.DeleteBranchAt(ctx, branch, chk.Tip); err != nil {
		step("branch %s kept (could not delete: %v)", branch, err)
		return merged
	}
	res.BranchDeleted = true
	step("branch %s deleted (%s)", branch, d.Reason)
	return merged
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

var sweepReadPerms = map[string]string{"pull_requests": "read", "contents": "read", "metadata": "read"}

const sweepRepoQuery = `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    defaultBranchRef { name }
  }
}`

const sweepBranchPRsQuery = `query($owner: String!, $name: String!, $branch: String!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequests(headRefName: $branch, states: [OPEN, CLOSED, MERGED], first: 100, after: $after, orderBy: {field: UPDATED_AT, direction: DESC}) {
      pageInfo { hasNextPage endCursor }
      nodes {
        number
        state
        url
        headRefOid
        isCrossRepository
      }
    }
  }
}`

func laneSweepCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	var dryRun, asJSON bool
	fs := flag.NewFlagSet("lane sweep", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the repository")
	fs.BoolVar(&dryRun, "dry-run", false, "print what would be removed or pruned without changing git state")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 0 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupWait+3*time.Minute)
	defer cancel()
	res, err := doLaneSweep(ctx, dir, dryRun, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "lane sweep:", err)
		return 1
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(stderr, "lane sweep: warning:", w)
	}
	if asJSON {
		return printJSON(stdout, stderr, "lane sweep", res)
	}
	res.Format(stdout)
	return 0
}

func doLaneSweep(ctx context.Context, dir string, dryRun bool, stderr io.Writer) (lane.SweepResult, error) {
	topDir, err := lane.Git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return lane.SweepResult{}, err
	}
	// A lane clone's own branches are not the project's: sweep the repository it came from.
	if source, ok := clonedir.Source(topDir); ok {
		topDir = source
	}
	repo := lane.Repo{Dir: topDir}

	var base string
	var protected []string
	var lanes []lane.Info
	var warnings []string
	a, _, err := loadProject(dir)
	var notFound *adapter.NotFoundError
	switch {
	case err == nil:
		base = a.Project.Base
		if b := baseBranchName(ctx, topDir, base); b != "" {
			protected = append(protected, b)
		}
		// The open lanes of this host: a worktree one of them names is closed as a lane.
		if jr, err := journal.New(""); err != nil {
			warnings = append(warnings, "lanes not closed, the state directory is unreadable: "+err.Error())
		} else if lanes, err = openLaneRecords(jr, a.Project.Name); err != nil {
			warnings = append(warnings, "lanes not closed: "+err.Error())
		}
	case errors.As(err, &notFound):
		// Sweep works in any git repository with an origin remote, even without .hyperion.toml.
	default:
		return lane.SweepResult{}, err
	}

	var rem push.Remote
	if base != "" {
		rem, err = repo.Remote(ctx, base)
	} else {
		rem, err = push.Origin(ctx, topDir)
	}
	if err != nil {
		return lane.SweepResult{}, err
	}

	gh, err := openGitHub(ctx, rem.Owner, rem.Repo, sweepReadPerms, stderr)
	if err != nil {
		return lane.SweepResult{}, err
	}
	defer gh.Close()

	defBranch := fetchDefaultBranch(ctx, gh, rem.Owner, rem.Repo)

	opts := lane.SweepOptions{
		WorkDir:           dir,
		DefaultBranch:     defBranch,
		ProtectedBranches: protected,
		Remote:            "origin",
		DryRun:            dryRun,
		LookupPRs: func(ctx context.Context, branch string) ([]lane.SweepPR, error) {
			return fetchSweepBranchPRs(ctx, gh, rem.Owner, rem.Repo, branch)
		},
		RemoteHeads: func(ctx context.Context) (map[string]string, error) {
			return fetchRemoteHeads(ctx, rem, gh)
		},
	}
	if len(lanes) > 0 {
		opts.Lanes = lanes
		opts.CloseLane = func(ctx context.Context, in lane.Info) (lane.LaneClosed, error) {
			res, err := doLaneDone(ctx, dir, in.Item, false, stderr)
			if err != nil {
				return lane.LaneClosed{}, err
			}
			return lane.LaneClosed{BranchDeleted: res.BranchDeleted, Steps: res.Steps}, nil
		}
	}
	res, err := repo.Sweep(ctx, opts)
	res.Warnings = append(warnings, res.Warnings...)
	return res, err
}

func baseBranchName(ctx context.Context, dir, base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	if rem, b, ok := strings.Cut(base, "/"); ok && rem != "" && b != "" {
		if _, err := lane.Git(ctx, dir, "remote", "get-url", rem); err == nil {
			return b
		}
	}
	return base
}

func fetchDefaultBranch(ctx context.Context, gh *gitHub, owner, name string) string {
	var data struct {
		Repository *struct {
			DefaultBranchRef *struct {
				Name string `json:"name"`
			} `json:"defaultBranchRef"`
		} `json:"repository"`
	}
	if err := gh.GraphQL(ctx, sweepRepoQuery, map[string]any{"owner": owner, "name": name}, &data); err != nil {
		return ""
	}
	if data.Repository == nil || data.Repository.DefaultBranchRef == nil {
		return ""
	}
	return data.Repository.DefaultBranchRef.Name
}

func fetchSweepBranchPRs(ctx context.Context, gh *gitHub, owner, name, branch string) ([]lane.SweepPR, error) {
	const maxPages = 5
	var out []lane.SweepPR
	var after any
	for page := 0; page < maxPages; page++ {
		var data struct {
			Repository *struct {
				PullRequests struct {
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
					Nodes []struct {
						Number            int    `json:"number"`
						State             string `json:"state"`
						URL               string `json:"url"`
						HeadRefOid        string `json:"headRefOid"`
						IsCrossRepository bool   `json:"isCrossRepository"`
					} `json:"nodes"`
				} `json:"pullRequests"`
			} `json:"repository"`
		}
		vars := map[string]any{"owner": owner, "name": name, "branch": branch, "after": after}
		if err := gh.GraphQL(ctx, sweepBranchPRsQuery, vars, &data); err != nil {
			return nil, err
		}
		if data.Repository == nil {
			return nil, fmt.Errorf("no repository %s/%s", owner, name)
		}
		for _, n := range data.Repository.PullRequests.Nodes {
			out = append(out, lane.SweepPR{
				Number:    n.Number,
				State:     n.State,
				Head:      n.HeadRefOid,
				URL:       n.URL,
				CrossRepo: n.IsCrossRepository,
			})
		}
		if !data.Repository.PullRequests.PageInfo.HasNextPage {
			return out, nil
		}
		after = data.Repository.PullRequests.PageInfo.EndCursor
	}
	return nil, fmt.Errorf("%s/%s has more than %d pull requests for branch %s", owner, name, maxPages*100, branch)
}

// fetchRemoteHeads lists refs/heads/* on remote using a throwaway directory so the token
// never enters a git process that reads the repository's config or hooks (ADR 0003).
func fetchRemoteHeads(ctx context.Context, rem push.Remote, gh *gitHub) (map[string]string, error) {
	tmp, err := os.MkdirTemp("", "hyp-sweep-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	url := pushURL(rem)
	var cfg [][2]string
	if strings.HasPrefix(url, "https://github.com/") {
		cfg = append(cfg, [2]string{"http.https://github.com/.extraheader", gh.GitAuthHeader()})
	}
	env := push.Env(os.Environ(), cfg...)
	out, err := push.Git(ctx, tmp, env, "ls-remote", "--heads", url)
	if err != nil {
		return nil, err
	}
	return lane.ParseLSRemoteHeads(out), nil
}
