package foreman

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// replyEntries is a lane whose head abc is pushed, woken for a review, followed by more.
func replyEntries(more ...journal.Entry) []journal.Entry {
	return append([]journal.Entry{
		entry(0, "claim"),
		entry(1, "push", "sha", "abc", "pr", 7.0),
		entry(2, "review_wake", "review_id", "R1", "pr", 7.0),
	}, more...)
}

// replied plans a lane that answered the review without a new commit: head equals pushed.
func replied(es []journal.Entry) Step {
	return Plan(facts(func(f *Facts) { f.HasReviewReply, f.Entries = true, es }))
}

func replyFailure(minute int, output string) journal.Entry {
	return entry(minute, "pre_pr_failed", "sha", "abc", "reason", "check failed", "output", output)
}

// The replay: review reply, push, pre_pr_failed, tick. No tick after the failure plans the
// same push again, except the one rerun for a woken lane that changed nothing.
func TestReviewReplyPrePRFailureStopsThePushes(t *testing.T) {
	es := replyEntries()
	if s := replied(es); s.Action != ActPush || ops(s) != "hyp:push" || !strings.Contains(s.Reason, "review reply") {
		t.Fatalf("review reply: %s %q ops %q; want a push", s.Action, s.Reason, ops(s))
	}

	es = append(es, replyFailure(3, "--- FAIL: TestWidget"))
	if s := replied(es); s.Action != ActWake || s.Kind != KindPrePRFailed {
		t.Fatalf("after pre_pr_failed: %s %q %q; want a wake", s.Action, s.Kind, s.Reason)
	}

	es = append(es,
		entry(4, "wake", "failure_kind", "pre_pr_failed"),
		entry(5, "verify_passed", "sha", "abc", "dirty", false, "state", "pass"))
	if s := replied(es); s.Action != ActPush || !strings.Contains(s.Reason, "rerun") {
		t.Fatalf("woken, nothing changed: %s %q; want one rerun", s.Action, s.Reason)
	}

	es = append(es, replyFailure(6, "--- FAIL: TestWidget"))
	if s := replied(es); s.Action != ActNeedsYou || s.Kind != KindPrePRFailed {
		t.Errorf("same failure after the rerun: %s %q %q; want Needs you", s.Action, s.Kind, s.Reason)
	}
}

func TestReviewReplyPrePRFailureUsesTheWakeBudget(t *testing.T) {
	es := replyEntries(
		entry(3, "wake", "failure_kind", "pre_pr_failed"),
		entry(4, "wake", "failure_kind", "pre_pr_failed"),
		replyFailure(5, "--- FAIL: TestGadget"))
	if s := replied(es); s.Action != ActNeedsYou || s.Kind != KindPrePRFailed {
		t.Errorf("wakes used up: %s %q %q; want Needs you", s.Action, s.Kind, s.Reason)
	}
}

// Only a failure since the last push counts: one that a later push got past does not.
func TestReviewReplyPrePRFailureBeforeThePushDoesNotCount(t *testing.T) {
	es := []journal.Entry{
		entry(0, "claim"),
		replyFailure(1, "--- FAIL: TestWidget"),
		entry(2, "push", "sha", "abc", "pr", 7.0),
		entry(3, "review_wake", "review_id", "R1", "pr", 7.0),
	}
	if s := replied(es); s.Action != ActPush || !strings.Contains(s.Reason, "review reply") {
		t.Errorf("review reply: %s %q; want a push", s.Action, s.Reason)
	}
}
