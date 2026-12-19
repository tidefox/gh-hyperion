package foreman

import (
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

const recheckIdle = "Done.\n? for shortcuts\n"

func TestDetectRecheckOfAStillIdlePane(t *testing.T) {
	claim := []journal.Entry{entry(0, "claim")}
	idle := func(since time.Time, now time.Time, mod func(*ChokeInput)) Choke {
		in := ChokeInput{
			Entries: claim, Screen: Screen{Hash: "h", Since: since, Seen: now}, Text: recheckIdle,
			IdleMarker: "? for shortcuts", CleanWorktree: true, Now: now,
		}
		if mod != nil {
			mod(&in)
		}
		return Detect(in)
	}
	base := at.Add(2 * time.Minute)

	// An idle pane seen 10 s ago still has 20 s to go: look again then.
	got := idle(base.Add(-10*time.Second), base, nil)
	if got.State != StateWorking || got.RecheckSecs != 20 {
		t.Fatalf("idle for 10s: %s, recheck %d, want working and 20", got.State, got.RecheckSecs)
	}
	// A part of a second left rounds up, so the look is never early.
	if got := idle(base.Add(-10500*time.Millisecond), base, nil); got.RecheckSecs != 20 {
		t.Fatalf("idle for 10.5s: recheck %d, want 20", got.RecheckSecs)
	}
	// Just changed: the whole idleStill is left.
	if got := idle(base, base, nil); got.RecheckSecs != int(idleStill/time.Second) {
		t.Fatalf("idle for 0s: recheck %d, want %d", got.RecheckSecs, int(idleStill/time.Second))
	}
	// Still long enough: the turn has ended, nothing to look at again.
	got = idle(base.Add(-idleStill), base, nil)
	if got.State != StateTurnEnded || got.RecheckSecs != 0 {
		t.Fatalf("idle for %s: %s, recheck %d, want turn-ended and 0", idleStill, got.State, got.RecheckSecs)
	}

	for name, mod := range map[string]func(*ChokeInput){
		"a harness with a Stop hook": func(in *ChokeInput) { in.IdleMarker = "" },
		"a dirty worktree":           func(in *ChokeInput) { in.CleanWorktree = false },
		"a pane not at the prompt":   func(in *ChokeInput) { in.Text = "Working...\nesc to cancel\n" },
		"a screen from before a wake": func(in *ChokeInput) {
			in.Entries = []journal.Entry{entry(0, "claim"), entry(2, "wake", "failure_kind", "ci_failed")}
		},
		"an operator-run lane": func(in *ChokeInput) { in.Entries = []journal.Entry{entry(0, "claim", "mode", "operator")} },
	} {
		if got := idle(base.Add(-10*time.Second), base, mod); got.RecheckSecs != 0 {
			t.Errorf("%s: recheck %d, want 0", name, got.RecheckSecs)
		}
	}
}

func TestPlanCarriesTheRecheck(t *testing.T) {
	s := Plan(facts(func(f *Facts) { f.Choke = Choke{State: StateWorking, RecheckSecs: 12} }))
	if s.RecheckSecs != 12 {
		t.Fatalf("recheck %d, want 12 (%+v)", s.RecheckSecs, s)
	}
	if s := Plan(facts()); s.RecheckSecs != 0 {
		t.Fatalf("recheck %d, want 0 for a lane with nothing to look at again", s.RecheckSecs)
	}
}
