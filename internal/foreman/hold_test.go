package foreman

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

func TestHeldReadsTheLatestHoldOrRelease(t *testing.T) {
	for _, tc := range []struct {
		name string
		es   []journal.Entry
		want bool
	}{
		{"no hold", []journal.Entry{entry(0, "claim")}, false},
		{"held", []journal.Entry{entry(0, "claim"), entry(1, KindHold)}, true},
		{"held twice", []journal.Entry{entry(0, "claim"), entry(1, KindHold), entry(2, KindHold)}, true},
		{"released", []journal.Entry{entry(0, "claim"), entry(1, KindHold), entry(2, KindRelease)}, false},
		{"held again", []journal.Entry{entry(0, "claim"), entry(1, KindHold), entry(2, KindRelease), entry(3, KindHold)}, true},
		{"a release with no hold", []journal.Entry{entry(0, "claim"), entry(1, KindRelease)}, false},
		// A hold ends with its run: the next claim of the item starts free.
		{"held, closed, claimed again", []journal.Entry{entry(0, "claim"), entry(1, KindHold), entry(2, "close"), entry(3, "claim")}, false},
		{"a hold before the latest claim", []journal.Entry{entry(0, "claim"), entry(1, KindHold), entry(2, "claim")}, false},
	} {
		if got := Held(tc.es); got != tc.want {
			t.Errorf("%s: Held = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A held lane is left alone: the facts that would wake it, send it to Needs you, park or
// resume it, or reopen its pane all plan nothing.
func TestPlanHeldLaneIsLeftAlone(t *testing.T) {
	held := func(mods ...func(*Facts)) Facts {
		return facts(append([]func(*Facts){func(f *Facts) {
			f.Entries = []journal.Entry{entry(0, "claim"), entry(1, KindHold)}
		}}, mods...)...)
	}
	for _, tc := range []struct {
		name string
		f    Facts
	}{
		{"a choked lane", held(func(f *Facts) { f.Choke = Choke{State: StateChoked, Reason: "silent"} })},
		{"a stale lane whose pane is gone", held(func(f *Facts) { f.Pane = PaneMissing; f.Choke = Choke{State: StateStale} })},
		{"a turn that ended with no commit", held(func(f *Facts) { f.Ahead = 0; f.Pushed = "" })},
		{"a turn that ended with a failed verify", held(func(f *Facts) { f.Choke = Choke{State: StateTurnEnded, TurnFailed: true} })},
		{"a permission prompt", held(func(f *Facts) { f.Choke = Choke{State: StatePermissionPrompt} })},
		{"red CI", held(func(f *Facts) { f.PR = verdict(watch.Red, "ci_failed") })},
		{"green CI", held(func(f *Facts) { f.PR = verdict(watch.Green, "") })},
		{"a usage limit on the screen", held(func(f *Facts) { f.Screen = "You've hit your usage limit. Resets at 11pm" })},
		{"a lane choked that would escalate", held(func(f *Facts) {
			f.Routed, f.ModelClass, f.Choke = true, "small", Choke{State: StateChoked, Reason: "silent"}
		})},
	} {
		s := Plan(tc.f)
		if s.Action != ActNone || len(s.Ops) != 0 || s.Record != nil || s.Escalation != nil {
			t.Errorf("%s: %+v", tc.name, s)
		}
		if !strings.Contains(s.Reason, "held") {
			t.Errorf("%s: reason %q does not say held", tc.name, s.Reason)
		}
	}
	// Released, the same facts are acted on again.
	f := facts(func(f *Facts) {
		f.Entries = []journal.Entry{entry(0, "claim"), entry(1, KindHold), entry(2, KindRelease)}
		f.Choke = Choke{State: StateChoked, Reason: "silent"}
	})
	if s := Plan(f); s.Action != ActWake {
		t.Errorf("after a release: %+v", s)
	}
}

// What is true whatever a person said still holds: a merged pull request closes the lane.
func TestPlanHeldLaneStillClosesOnAMerge(t *testing.T) {
	f := facts(func(f *Facts) {
		f.Entries = []journal.Entry{entry(0, "claim"), entry(1, KindHold)}
		f.PR = verdict(watch.Merged, "")
	})
	if s := Plan(f); s.Action != ActClose {
		t.Errorf("a merged held lane: %+v", s)
	}
}

func TestDetectShowsAHeldLane(t *testing.T) {
	in := ChokeInput{
		Entries: []journal.Entry{entry(0, "claim"), entry(1, KindHold)},
		Pane:    PaneMissing,
		Now:     at.Add(time.Hour),
	}
	if c := Detect(in); c.State != StateHeld {
		t.Fatalf("held: %+v", c)
	}
	in.Entries = append(in.Entries, entry(2, KindRelease))
	if c := Detect(in); c.State == StateHeld {
		t.Fatalf("released: %+v", c)
	}
	// An operator-run lane keeps its own state: nothing judges it, so there is nothing to hold.
	in.Entries = []journal.Entry{entry(0, "claim", "mode", "operator"), entry(1, KindHold)}
	if c := Detect(in); c.State != StateOperator {
		t.Fatalf("operator: %+v", c)
	}
}

// A hold does not pause the harness, so what it did meanwhile still counts once the hold is
// released: a turn that ended during the hold reads as ended, not as old news.
func TestReleaseKeepsWhatTheLaneDidDuringTheHold(t *testing.T) {
	in := ChokeInput{
		Entries: []journal.Entry{entry(0, "claim"), entry(1, KindHold), entry(100, KindRelease)},
		Beat:    &hook.Beat{Time: at.Add(50 * time.Minute), Event: "Stop"},
		Pane:    PaneAlive,
		Now:     at.Add(101 * time.Minute),
	}
	if c := Detect(in); c.State != StateTurnEnded {
		t.Fatalf("after a release: %+v", c)
	}
}
