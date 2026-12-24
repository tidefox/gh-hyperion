package foreman

import (
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/watch"
)

// The snapshot tells checks that GitHub never started from checks that failed.
func TestASnapshotSaysThatCIDidNotRun(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for never, want := range map[string]bool{"no runner": true, "": false} {
		v := watch.Evaluate(watch.Snapshot{Number: 1, State: "open", Created: now, Checks: []watch.Check{
			{Name: "test", Status: "completed", Conclusion: "failure", NeverStarted: never},
		}}, watch.Limits{CI: time.Hour, CIStart: time.Hour}, watch.Since{}, now)
		if p := SnapshotPRFrom("a", v, now); p.DidNotRun() != want || p.Verdict != watch.Red {
			t.Errorf("never started %q: %+v", never, p)
		}
	}
}
