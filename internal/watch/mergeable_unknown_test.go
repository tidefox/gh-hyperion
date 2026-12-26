package watch_test

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

var (
	pushedAt   = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	unkLimits  = watch.Limits{CI: 45 * time.Minute, CIStart: 10 * time.Minute}
	unchecked  = watch.Snapshot{Repo: "acme/widgets", Number: 7, State: "open", Head: "abc", Base: "main"}
	sincePush  = watch.Since{Time: pushedAt, Source: "push"}
	afterStart = 14 * time.Minute
)

func judged(mergeable string, age time.Duration) watch.Verdict {
	s := unchecked
	s.Mergeable = mergeable
	return watch.Evaluate(s, unkLimits, sincePush, pushedAt.Add(age))
}

func TestNoChecksAndUnknownMergeability(t *testing.T) {
	for _, tc := range []struct {
		mergeable     string
		age           time.Duration
		verdict, kind string
		reason        string
	}{
		{"unknown", time.Minute, watch.Pending, "", "whether #7 conflicts with main"},
		{"unknown", afterStart, watch.Pending, "", "whether #7 conflicts with main"},
		{"unknown", 45 * time.Minute, watch.NoStart, watch.KindCINoStart, "no checks reported"},
		{"mergeable", afterStart, watch.NoStart, watch.KindCINoStart, "no checks reported"},
		{"conflicting", afterStart, watch.Red, watch.KindConflict, "conflicts with main"},
		{"conflicting", time.Hour, watch.Red, watch.KindConflict, "conflicts with main"},
	} {
		v := judged(tc.mergeable, tc.age)
		if v.Verdict != tc.verdict || v.Kind != tc.kind || !strings.Contains(v.Reason, tc.reason) {
			t.Errorf("%s at %s: %s/%s (%s), want %s/%s (%s)", tc.mergeable, tc.age, v.Verdict, v.Kind, v.Reason, tc.verdict, tc.kind, tc.reason)
		}
	}
}

// A check that has not started is no question of mergeability: its deadline stands.
func TestUnknownMergeabilityWithAQueuedCheck(t *testing.T) {
	s := unchecked
	s.Mergeable = "unknown"
	s.Checks = []watch.Check{{Name: "build", Source: "check_run", Status: "queued"}}
	if v := watch.Evaluate(s, unkLimits, sincePush, pushedAt.Add(afterStart)); v.Verdict != watch.NoStart {
		t.Errorf("%s (%s), want %s", v.Verdict, v.Reason, watch.NoStart)
	}
}

// The default branch moves under a conflicting pull request, and GitHub answers unknown for a
// while: no look at the lane hands it to a person.
func TestConflictThenUnknownKeepsTheLane(t *testing.T) {
	for i, mergeable := range []string{"conflicting", "unknown", "conflicting"} {
		v := judged(mergeable, afterStart+time.Duration(i)*time.Minute)
		step := foreman.Plan(foreman.Facts{
			Item:  board.Item{ID: "PVTI_x", Kind: "issue", Status: board.InProgress, Lane: "1", Repo: "acme/widgets", Number: 31},
			Local: true, Dir: "/src/acme-widgets", Worktree: "/src/acme-widgets-x", Branch: "feat/x",
			Entries: []journal.Entry{{Time: pushedAt.Add(-time.Hour), Kind: "claim"}},
			Choke:   foreman.Choke{State: foreman.StateTurnEnded}, Ahead: 1, Head: "abc", Pushed: "abc",
			PR: &v, Now: pushedAt.Add(time.Hour),
		})
		if step.Action == foreman.ActNeedsYou {
			t.Fatalf("look %d, %s: handed to a person as %s (%s)", i+1, mergeable, step.Kind, step.Reason)
		}
	}
}
