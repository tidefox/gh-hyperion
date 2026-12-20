package foreman

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

// reviewable is a lane whose turn ended with a new commit def that is not pushed, on tier M
// with a reviewer named in the adapter.
func reviewable(mods ...func(*Facts)) Facts {
	return facts(append([]func(*Facts){func(f *Facts) {
		f.Head, f.Pushed, f.Tier, f.ReviewerStep = "def", "", board.TierM, true
	}}, mods...)...)
}

func with(es ...journal.Entry) func(*Facts) {
	return func(f *Facts) { f.Entries = append(f.Entries, es...) }
}

func TestReviewerRunsAheadOfThePushOncePerHead(t *testing.T) {
	s := Plan(reviewable())
	if s.Action != ActReviewer || ops(s) != "hyp:reviewer" {
		t.Fatalf("a tier M head with no review: %s %q (%s)", s.Action, ops(s), s.Reason)
	}
	if got := strings.Join(s.Ops[0].Argv, " "); got != "reviewer -C /src/acme-widgets PVTI_x" {
		t.Errorf("argv = %q", got)
	}

	// Whatever the reviewer said at this head, it is not asked again at the same head.
	for _, kind := range []string{"reviewer_passed", "reviewer_skipped"} {
		s := Plan(reviewable(with(entry(5, kind, "sha", "def"))))
		if s.Action != ActPush {
			t.Errorf("%s at the head: action %s (%s), want push", kind, s.Action, s.Reason)
		}
	}
	// A review of another commit does not count for this head.
	if s := Plan(reviewable(with(entry(5, "reviewer_passed", "sha", "old")))); s.Action != ActReviewer {
		t.Errorf("a review of another head: action %s, want reviewer", s.Action)
	}
	// A review from an earlier claim does not count either.
	if s := Plan(reviewable(func(f *Facts) {
		f.Entries = []journal.Entry{entry(-30, "reviewer_passed", "sha", "def"), entry(0, "claim")}
	})); s.Action != ActReviewer {
		t.Errorf("a review from an earlier run: action %s, want reviewer", s.Action)
	}
}

func TestReviewerStepOnlyForTierMWithTheAdapterRead(t *testing.T) {
	for name, mod := range map[string]func(*Facts){
		"tier S":           func(f *Facts) { f.Tier = board.TierS },
		"tier L":           func(f *Facts) { f.Tier = board.TierL },
		"no tier":          func(f *Facts) { f.Tier = "" },
		"adapter not read": func(f *Facts) { f.ReviewerStep = false },
		"a review reply with the head already pushed": func(f *Facts) { f.Pushed, f.HasReviewReply = "def", true },
	} {
		s := Plan(reviewable(mod))
		if s.Action == ActReviewer {
			t.Errorf("%s: the reviewer was scheduled", name)
		}
	}
	// An operator-run lane is the operator's session's: the foreman schedules nothing for it.
	if s := Plan(reviewable(func(f *Facts) { f.Operator = true })); s.Action == ActReviewer {
		t.Error("the reviewer was scheduled for an operator-run lane")
	}
}

func TestBlockingFindingsWakeTheLaneThenAskAPerson(t *testing.T) {
	blocked := func(min int, sha string) journal.Entry { return entry(min, "reviewer_blocked", "sha", sha) }

	s := Plan(reviewable(with(blocked(5, "def"))))
	if s.Action != ActWake || s.Kind != KindReviewerBlocked {
		t.Fatalf("first blocking review: %s %s (%s), want a wake", s.Action, s.Kind, s.Reason)
	}
	if got := ops(s); got != "hyp:brief hyp:wake-decision send key:enter" {
		t.Errorf("ops = %q: the brief is rewritten before the wake", got)
	}
	if strings.Contains(s.Reason+WakeText(s.Kind), "bug") {
		t.Error("model text reached the wake")
	}

	// The lane fixed it, and the next head is blocked too: a second wake.
	second := reviewable(func(f *Facts) { f.Head = "ghi" }, with(blocked(5, "def"), entry(6, "wake", "failure_kind", KindReviewerBlocked), blocked(9, "ghi")))
	if s := Plan(second); s.Action != ActWake {
		t.Errorf("second blocking review: %s (%s), want a wake", s.Action, s.Reason)
	}

	// Past the cap, the item goes to a person, with no more wakes.
	third := reviewable(func(f *Facts) { f.Head = "jkl" }, with(
		blocked(5, "def"), entry(6, "wake", "failure_kind", KindReviewerBlocked),
		blocked(9, "ghi"), entry(10, "wake", "failure_kind", KindReviewerBlocked),
		blocked(13, "jkl")))
	s = Plan(third)
	if s.Action != ActNeedsYou || s.Kind != KindReviewerRounds {
		t.Fatalf("past the cap: %s %s (%s), want needs-you reviewer_rounds", s.Action, s.Kind, s.Reason)
	}
	if len(s.Ops) == 0 || s.Ops[0].Argv[0] != "needs-you" {
		t.Errorf("ops = %q", ops(s))
	}
}

func TestBlockingFindingsInAContextGatedDiffGoStraightToNeedsYou(t *testing.T) {
	s := Plan(reviewable(with(entry(5, "reviewer_blocked", "sha", "def")), func(f *Facts) { f.ContextFiles = []string{"AGENTS.md"} }))
	if s.Action != ActNeedsYou {
		t.Errorf("action %s (%s), want needs-you", s.Action, s.Reason)
	}
}

func TestReviewerRoundsCountsOnlyThisRun(t *testing.T) {
	es := []journal.Entry{entry(0, "claim"), entry(1, "reviewer_blocked", "sha", "a"), entry(2, "close"), entry(3, "claim"), entry(4, "reviewer_blocked", "sha", "b"), entry(5, "reviewer_passed", "sha", "c")}
	if n := ReviewerRounds(es); n != 1 {
		t.Errorf("rounds = %d, want 1", n)
	}
}
