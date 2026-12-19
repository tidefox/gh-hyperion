package foreman

import (
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// TestChokeAlreadyPushedLaneStaysTurnEnded reproduces the largest unfixed cause of choked
// wakes in local lane journals: a lane whose commits were already pushed (waiting on CI or
// review, with no Stop beat) was read as choked on a frozen screen or stale/choked on a
// missing or exited pane, triggering spurious choked wakes and Needs you.
func TestChokeAlreadyPushedLaneStaysTurnEnded(t *testing.T) {
	pushed := []journal.Entry{
		entry(0, lanerec.KindClaim, "harness", "agy"),
		entry(10, lanerec.KindPush, "sha", "abc123", "pr", 7.0),
		entry(11, "review_requested", "pr", "https://github.com/acme/widgets/pull/7"),
	}

	for _, tc := range []struct {
		name string
		in   ChokeInput
	}{
		{
			name: "missing pane after push stays turn-ended",
			in: ChokeInput{
				Entries: pushed,
				Pane:    PaneMissing,
				Now:     at.Add(15 * time.Minute),
			},
		},
		{
			name: "exited pane after push stays turn-ended",
			in: ChokeInput{
				Entries: pushed,
				Pane:    PaneExited,
				Screen:  Screen{Hash: "h1", Since: at.Add(9 * time.Minute), Seen: at.Add(10 * time.Minute)},
				Now:     at.Add(25 * time.Minute),
			},
		},
		{
			name: "frozen screen after push stays turn-ended without idle marker",
			in: ChokeInput{
				Entries: pushed,
				Pane:    PaneAlive,
				Screen:  Screen{Hash: "h1", Since: at.Add(9 * time.Minute), Seen: at.Add(25 * time.Minute)},
				Text:    "Done.\n",
				Now:     at.Add(25 * time.Minute),
			},
		},
		{
			name: "frozen screen after push with hookless harness and non-idle text stays turn-ended",
			in: ChokeInput{
				Entries:    pushed,
				Pane:       PaneAlive,
				Screen:     Screen{Hash: "h1", Since: at.Add(9 * time.Minute), Seen: at.Add(25 * time.Minute)},
				Text:       "Waiting for CI\n",
				IdleMarker: "? for shortcuts",
				Now:        at.Add(25 * time.Minute),
			},
		},
		{
			name: "old screen sample after push stays turn-ended instead of stale",
			in: ChokeInput{
				Entries: pushed,
				Screen:  Screen{Hash: "h1", Since: at.Add(8 * time.Minute), Seen: at.Add(9 * time.Minute)},
				Now:     at.Add(45 * time.Minute),
			},
		},
		{
			name: "stale prompt text on screen after push does not become permission-prompt",
			in: ChokeInput{
				Entries: pushed,
				Pane:    PaneAlive,
				Screen:  Screen{Hash: "h1", Since: at.Add(9 * time.Minute), Seen: at.Add(25 * time.Minute)},
				Text:    "Do you want to proceed?\n",
				Now:     at.Add(25 * time.Minute),
			},
		},
		{
			name: "pre-push tool heartbeat does not override push turn-ended",
			in: ChokeInput{
				Entries: pushed,
				Beat:    beat(8, "PostToolUse"),
				Pane:    PaneMissing,
				Now:     at.Add(30 * time.Minute),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Detect(tc.in)
			if got.State != StateTurnEnded {
				t.Fatalf("Detect() = %s (%s), want %s", got.State, got.Reason, StateTurnEnded)
			}
			if got.RecheckSecs != 0 {
				t.Errorf("RecheckSecs = %d, want 0", got.RecheckSecs)
			}
		})
	}

	// End-to-end with Plan: an already-pushed lane in review with a missing pane does not wake
	// as choked, and a red PR still wakes for ci_failed (reopening the pane).
	chokeMissing := Detect(ChokeInput{Entries: pushed, Pane: PaneMissing, Now: at.Add(25 * time.Minute)})
	inReview := Plan(facts(func(f *Facts) {
		f.Item.Status = board.InReview
		f.Entries = pushed
		f.Pane = PaneMissing
		f.Head = "abc123"
		f.Pushed = "abc123"
		f.Choke = chokeMissing
		f.PR = &watch.Verdict{PR: 7, URL: "https://github.com/acme/widgets/pull/7", Verdict: watch.Green, Reason: "all checks green"}
	}))
	if inReview.Action != ActNone {
		t.Fatalf("in-review missing pane after push: got %s (%s), want none", inReview.Action, inReview.Reason)
	}

	redCI := Plan(facts(func(f *Facts) {
		f.Entries = pushed
		f.Pane = PaneMissing
		f.Head = "abc123"
		f.Pushed = "abc123"
		f.Choke = chokeMissing
		f.PR = &watch.Verdict{PR: 7, URL: "https://github.com/acme/widgets/pull/7", Verdict: watch.Red, Kind: watch.KindCIFailed, Reason: "test failed"}
	}))
	if redCI.Action != ActWake || redCI.Kind != watch.KindCIFailed {
		t.Fatalf("red CI with missing pane after push: got %s/%s (%s), want wake/ci_failed", redCI.Action, redCI.Kind, redCI.Reason)
	}
}

// TestChokePostPushResetByNewTurn ensures a push from an earlier turn does not mask a real
// stall or missing pane after the lane is woken, resumed, escalated, or re-claimed.
func TestChokePostPushResetByNewTurn(t *testing.T) {
	base := []journal.Entry{
		entry(0, lanerec.KindClaim, "harness", "agy"),
		entry(10, lanerec.KindPush, "sha", "abc123", "pr", 7.0),
	}

	for _, tc := range []struct {
		name  string
		extra []journal.Entry
	}{
		{"ci wake after push", []journal.Entry{entry(15, lanerec.KindWake, "failure_kind", "ci_failed")}},
		{"review wake after push", []journal.Entry{entry(15, lanerec.KindReviewWake, "review_id", "r1")}},
		{"resume after push", []journal.Entry{entry(15, lanerec.KindResumed, "pool", "agy")}},
		{"escalate after push", []journal.Entry{entry(15, lanerec.KindEscalate, "to_class", "large")}},
		{"re-claimed after close", []journal.Entry{entry(12, lanerec.KindClose), entry(15, lanerec.KindClaim, "harness", "agy")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			es := append(append([]journal.Entry{}, base...), tc.extra...)
			gotMissing := Detect(ChokeInput{
				Entries: es,
				Pane:    PaneMissing,
				Now:     at.Add(20 * time.Minute),
			})
			if gotMissing.State != StateStale {
				t.Errorf("missing pane: got %s (%s), want %s", gotMissing.State, gotMissing.Reason, StateStale)
			}
			gotFrozen := Detect(ChokeInput{
				Entries: es,
				Pane:    PaneAlive,
				Screen:  Screen{Hash: "h1", Since: at.Add(15 * time.Minute), Seen: at.Add(30 * time.Minute)},
				Text:    "working...\n",
				Now:     at.Add(30 * time.Minute),
			})
			if gotFrozen.State != StateChoked {
				t.Errorf("frozen screen: got %s (%s), want %s", gotFrozen.State, gotFrozen.Reason, StateChoked)
			}
		})
	}

	// A non-Stop heartbeat recorded after a push (e.g. manual push mid-turn) means the harness
	// is still running, not turn-ended.
	active := Detect(ChokeInput{
		Entries: base,
		Beat:    beat(12, "PostToolUse"),
		Pane:    PaneAlive,
		Screen:  Screen{Hash: "h1", Since: at.Add(12 * time.Minute), Seen: at.Add(13 * time.Minute)},
		Now:     at.Add(13 * time.Minute),
	})
	if active.State != StateWorking {
		t.Fatalf("post-push PostToolUse beat: got %s (%s), want %s", active.State, active.Reason, StateWorking)
	}

	// A recent pre-push heartbeat with a live/unchecked pane stays working inside the frozen
	// window (only stall/stale paths resolve to turn-ended from the push record).
	recentBeforePush := Detect(ChokeInput{
		Entries: base,
		Beat:    beat(8, "PostToolUse"),
		Now:     at.Add(11 * time.Minute),
	})
	if recentBeforePush.State != StateWorking {
		t.Fatalf("recent pre-push beat inside frozen window: got %s (%s), want %s", recentBeforePush.State, recentBeforePush.Reason, StateWorking)
	}

	// A Stop beat still takes precedence over push so TurnFailed and BeatEvent are preserved.
	failedStop := &hook.Beat{Time: at.Add(9 * time.Minute), Event: "Stop", Failed: true}
	gotStop := Detect(ChokeInput{
		Entries: base,
		Beat:    failedStop,
		Pane:    PaneMissing,
		Now:     at.Add(25 * time.Minute),
	})
	if gotStop.State != StateTurnEnded || !gotStop.TurnFailed || gotStop.BeatEvent != "Stop" {
		t.Fatalf("failed Stop with push: got %+v, want turn-ended with TurnFailed and Stop", gotStop)
	}
}
