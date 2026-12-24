package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const reviewDefaultAdapter = claimAdapter + "\n[review]\nreviewers = [\"dana\", \"lee\"]\n"

// End-to-end test of the review-requested wake lifecycle with fake reviews:
// reviewer requests changes -> tick moves In review -> In progress, journals review_wake,
// rewrites brief with "Review to address" above "Last failure" -> review wakes once across
// restarts and spends no CI wake -> pushback with review-reply.md triggers push -> third
// round goes to Needs you with "three review rounds: the spec may be unclear".
func TestTickReviewRequestedLifecycle(t *testing.T) {
	e := newLaneEnvWith(t, reviewDefaultAdapter)
	t0 := time.Now().UTC().Add(time.Minute) // strictly after the claim timestamp
	now := t0
	clock = func() time.Time { return now }
	e.jr.Now = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })

	head := e.commit(t)
	e.pushed(t, head, 7)
	e.beat(t, hook.Beat{Time: now, Event: "Stop"})
	e.gh.pr = "pr_green.json"
	e.gh.defaultAdapter = reviewDefaultAdapter
	e.s.On("Items", "foreman-items-inreview.json").On("SetStatus", "set-status-in-progress.json")

	// Untrusted reviewer (and bot impersonator) are ignored.
	e.gh.reviews = "reviews/untrusted.json"
	if s := e.tick(t, "done\n"); s.Action != foreman.ActNone {
		t.Fatalf("untrusted review should be ignored: %+v", s)
	}

	// Plain comment review from an allowed reviewer is ignored.
	e.gh.reviews = "reviews/commented.json"
	if s := e.tick(t, "done\n"); s.Action != foreman.ActNone {
		t.Fatalf("commented review should be ignored: %+v", s)
	}

	// Even if the lane edits .hyperion.toml in its own worktree to add "stranger", the
	// default branch adapter governs and ignores "stranger".
	if err := os.WriteFile(filepath.Join(e.info.Worktree, ".hyperion.toml"),
		[]byte(claimAdapter+"\n[review]\nreviewers = [\"stranger\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.gh.reviews = "reviews/untrusted.json"
	if s := e.tick(t, "done\n"); s.Action != foreman.ActNone {
		t.Fatalf("worktree adapter must not authorize stranger: %+v", s)
	}

	// Reviewer in default-branch review.reviewers submits CHANGES_REQUESTED while lane is
	// still working: waits for the turn to end.
	e.gh.reviews = "reviews/changes_requested.json"
	now = t0.Add(6 * time.Minute)
	turn, err := e.jr.File("acme-widgets", "PVTI_claim0102", ".turn")
	if err != nil {
		t.Fatal(err)
	}
	release, ok, err := lane.TryLock(turn)
	if err != nil || !ok {
		t.Fatal("the turn lock is not free:", err)
	}
	if s := e.tick(t, "working\n"); s.Action != foreman.ActNone || !strings.Contains(s.Reason, "working") {
		t.Fatalf("review during active turn must wait: %+v", s)
	}
	release()

	// Turn ends: tick wakes the lane, moves In review -> In progress, journals review_wake,
	// and rewrites the brief with "Review to address".
	e.beat(t, hook.Beat{Time: now, Event: "Stop"})
	s := e.tick(t, "done\n")
	if s.Action != foreman.ActWake || s.Kind != foreman.KindReviewChanges || opNames(s) != "hyp:board hyp:lane hyp:brief hyp:lane reopen" {
		t.Fatalf("changes_requested wake: %+v (%s)", s, opNames(s))
	}
	// Run the hyp ops as the foreman does (a moment after the Stop beat).
	now = t0.Add(6*time.Minute + 5*time.Second)
	for _, o := range s.Ops {
		if o.Op != "hyp" {
			continue
		}
		if code, out, errb := hyp(o.Argv...); code != 0 {
			t.Fatalf("op %v failed: code=%d out=%q err=%q", o.Argv, code, out, errb)
		}
	}
	if set, ok := e.s.Last("SetStatus"); !ok || set.Vars["option"] != "opt_in_progress" {
		t.Errorf("board did not move In review -> In progress: %+v", set)
	}
	briefBytes, err := os.ReadFile(e.info.Brief)
	if err != nil {
		t.Fatal(err)
	}
	brief := string(briefBytes)
	for _, want := range []string{
		"## Review to address",
		"Changes requested by `dana` on PR #7",
		"Please tighten the validation",
		"internal/export/csv.go",
		"line 42",
		"Return an error when rows is empty",
		".hyperion/review-reply.md",
		"Never resolve review threads",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief missing %q:\n%s", want, brief)
		}
	}
	// Journal has review_wake with the review ID, and CI wake budget is untouched.
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if countKind(es, lanerec.KindReviewWake) != 1 {
		t.Fatalf("expected 1 review_wake entry, got %+v", es)
	}
	if d, err := foreman.Decide(es, "ci_failed"); err != nil || d.Wakes != 0 {
		t.Fatalf("review_wake spent CI wake: %+v, %v", d, err)
	}

	// After the wake, the old Stop before review_wake does not re-trigger; lane is working.
	e.s.On("Items", "claim-items-running.json")
	now = t0.Add(7 * time.Minute)
	if s := e.tick(t, "addressing review\n"); s.Action != foreman.ActNone || !strings.Contains(s.Reason, "working") {
		t.Fatalf("after review wake: %+v", s)
	}

	// Lane pushes back with .hyperion/review-reply.md and NO new commit, then ends its turn.
	replyPath := filepath.Join(e.info.Worktree, lanerec.Dir, lanerec.FileReviewReply)
	if err := os.WriteFile(replyPath, []byte("- csv.go:42: kept empty write for compatibility\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now = t0.Add(8 * time.Minute)
	e.beat(t, hook.Beat{Time: now, Event: "Stop"})
	s = e.tick(t, "done\n")
	if s.Action != foreman.ActPush || opNames(s) != "hyp:push" {
		t.Fatalf("pushback reply should schedule push: %+v (%s)", s, opNames(s))
	}

	// Simulate hyp push completing (removes reply file, appends push entry).
	_ = os.Remove(replyPath)
	now = t0.Add(9 * time.Minute)
	e.pushed(t, head, 7)

	// Next tick with the same review still on GitHub: review_wake already recorded -> does NOT
	// wake again; green CI moves back to In review.
	s = e.tick(t, "done\n")
	if s.Action != foreman.ActReview || opNames(s) != "hyp:in-review" {
		t.Fatalf("same review must not wake twice: %+v (%s)", s, opNames(s))
	}

	// Third CHANGES_REQUESTED review on the same PR -> Needs you with the exact reason.
	e.s.On("Items", "foreman-items-inreview.json")
	e.gh.reviews = "reviews/three_rounds.json"
	now = t0.Add(50 * time.Minute)
	s = e.tick(t, "done\n")
	if s.Action != foreman.ActNeedsYou || s.Kind != foreman.KindReviewRounds || s.Reason != foreman.ThreeReviewRoundsReason || opNames(s) != "hyp:needs-you" {
		t.Fatalf("third round: %+v (%s)", s, opNames(s))
	}
}

func TestNextShowsChangesRequestedForOperatorLaneEvenWithForemanRunning(t *testing.T) {
	e := newOperatorLaneEnv(t)
	head := e.commit(t)
	e.pushed(t, head, 7)

	fg := &nextFakeGitHub{
		t:         t,
		wantToken: boardtest.Token,
		prs: []nextFakePR{{
			Number:         7,
			Title:          "feat(export): Add widget export",
			Branch:         e.info.Branch,
			Head:           head,
			ReviewDecision: "CHANGES_REQUESTED",
			Checks:         []map[string]any{greenCheck("build")},
		}},
	}
	srv := httptest.NewServer(fg)
	t.Cleanup(srv.Close)
	oldAPI := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = oldAPI })
	t.Setenv("HYPERION_APP_ID", "")
	t.Setenv(board.TokenEnv, boardtest.Token)

	oldFind := findForeman
	findForeman = func(string, string, time.Time) nextForeman { return nextForeman{Running: true, PID: 999} }
	t.Cleanup(func() { findForeman = oldFind })

	code, out, errb := hyp("next", "-C", e.root)
	if code != 0 {
		t.Fatalf("next: code=%d err=%q", code, errb)
	}
	if !strings.Contains(out, "changes requested") || !strings.Contains(out, "address review feedback on PR #7") {
		t.Fatalf("next output missing changes requested for operator lane:\n%s", out)
	}
}
