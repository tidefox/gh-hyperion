package foreman

import (
	"strings"
	"testing"
)

// With review.reviewer = "none" the step still runs, to journal the skip, but its reason must
// not say a reviewer reads the head.
func TestReviewerOffReasonSaysTheStepSkips(t *testing.T) {
	s := Plan(reviewable(func(f *Facts) { f.ReviewerOff = true }))
	if s.Action != ActReviewer || ops(s) != "hyp:reviewer" {
		t.Fatalf("%s %q (%s), want the step that journals the skip", s.Action, ops(s), s.Reason)
	}
	for _, want := range []string{"reviewer is off", "skipped"} {
		if !strings.Contains(s.Reason, want) {
			t.Errorf("reason %q does not say %q", s.Reason, want)
		}
	}
	if strings.Contains(s.Reason, "fresh reviewer") {
		t.Errorf("reason %q says a reviewer reads the head", s.Reason)
	}
}
