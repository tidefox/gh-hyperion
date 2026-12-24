package tui

import (
	"github.com/charmbracelet/x/ansi"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

func TestEveryPathStep(t *testing.T) {
	entry := func(kind string, kv ...string) journal.Entry {
		f := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			f[kv[i]] = kv[i+1]
		}
		return journal.Entry{Kind: kind, Fields: f}
	}
	claim, turn := entry("claim"), entry("headless_turn")
	push := entry("push", "sha", "aaa")
	pr := func(head, verdict string) view.Item {
		return view.Item{PR: &foreman.SnapshotPR{Head: head, Verdict: verdict}}
	}
	for _, c := range []struct {
		name    string
		entries []journal.Entry
		item    view.Item
		step    pathStep
		failed  bool
	}{
		{"claimed", []journal.Entry{claim}, view.Item{}, stepClaimed, false},
		{"building", []journal.Entry{claim, turn}, view.Item{}, stepBuilding, false},
		{"verify failed", []journal.Entry{claim, turn, entry("verify_failed")}, view.Item{}, stepVerify, true},
		{"gave up", []journal.Entry{claim, turn, {Kind: "verify_failed", Fields: map[string]any{"try": 2.0}}, entry("failure", "reason", "tries")}, view.Item{}, stepVerify, true},
		{"woken", []journal.Entry{claim, entry("verify_failed"), entry("wake")}, view.Item{}, stepBuilding, false},
		{"verified", []journal.Entry{claim, turn, entry("verify_passed", "sha", "aaa")}, view.Item{}, stepPush, false},
		{"push failed", []journal.Entry{claim, entry("push_failed")}, view.Item{}, stepPush, true},
		{"pushed", []journal.Entry{claim, push}, view.Item{}, stepCI, false},
		{"verified again", []journal.Entry{claim, push, entry("verify_passed", "sha", "aaa")}, view.Item{}, stepCI, false},
		{"ci green", []journal.Entry{claim, push}, pr("aaa", watch.Green), stepApproval, false},
		{"ci red", []journal.Entry{claim, push}, pr("aaa", watch.Red), stepCI, true},
		{"old head's green", []journal.Entry{claim, push}, pr("old", watch.Green), stepCI, false},
		{"woken past an old red", []journal.Entry{claim, push, entry("wake")}, pr("aaa", watch.Red), stepBuilding, false},
		{"in review", []journal.Entry{claim, push, entry("review_requested")}, view.Item{}, stepApproval, false},
		{"merged", []journal.Entry{claim, push, entry("close", "status", "Done")}, view.Item{}, stepMerged, false},
		{"closed unmerged", []journal.Entry{claim, push, entry("close")}, view.Item{}, stepCI, false},
		{"claimed again", []journal.Entry{claim, push, claim}, view.Item{}, stepClaimed, false},
	} {
		step, failed, ok := lanePath(c.entries, c.item, false)
		if !ok || step != c.step || failed != c.failed {
			t.Errorf("%s: %s failed=%t ok=%t, want %s failed=%t", c.name, stepNames[step], failed, ok, stepNames[c.step], c.failed)
		}
	}
	if _, _, ok := lanePath([]journal.Entry{push}, view.Item{}, true); ok {
		t.Error("a path with no claim")
	}
}

// pathOn is conversationOn with the lane's claim and turn in its journal.
func pathOn(t *testing.T, w, h int, stream ...string) Model {
	t.Helper()
	jr, _ := streamState(t, lanerec.RunnerHeadless)
	for _, kind := range []string{"claim", "headless_turn"} {
		if _, err := jr.Append("acme-widgets", streamItem, kind, nil); err != nil {
			t.Fatal(err)
		}
	}
	appendStream(t, jr, lines(stream...))
	return send(openStream(t, w, jr), tea.WindowSizeMsg{Width: w, Height: h})
}

func TestThePathLineIsDrawnAndFitsItsColumn(t *testing.T) {
	m := pathOn(t, 80, 24, recorded()...)
	has(t, plain(m), []string{"+ * Building ooooo"}, nil)
	// A click lands on the line it is over, under the path.
	m = press(m, "up")
	rows := m.visible(m.mainWidth())
	for i, r := range rows {
		if r.key == "c2" {
			m.clickStream(i + bodyTop + m.headRows())
		}
	}
	if !m.pane.toggled["c2"] {
		t.Errorf("%d head rows, toggled %v", m.headRows(), m.pane.toggled)
	}
	// Beside the list it is whole where it fits, and else names the step the lane is on.
	m = pathOn(t, 120, 24, recorded()...)
	for w, want := range map[int]string{76: "+ Claimed - * Building - o = Verify - o Push - o % CI - o Review - o Merged", 60: "+ * Building ooooo"} {
		has(t, ansi.Strip(m.pathLine(w)), []string{want}, nil)
	}
	m.theme = NewTheme(NerdGlyphs())
	for w, want := range map[int]string{76: "✓ Claimed ─ ● Building ─ ○ ⌂ Verify", 30: "✓ ● Building ○○○○○"} {
		has(t, ansi.Strip(m.pathLine(w)), []string{want}, nil)
	}
}
