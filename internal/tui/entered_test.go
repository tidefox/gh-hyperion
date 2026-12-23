package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// While a lane's conversation is read, it is what is selected: the highlight, the telemetry and
// the acts are of one item.
func TestWhileALaneIsReadEverythingIsOfIt(t *testing.T) {
	for _, w := range []int{130, 170} {
		m, _ := noteOn(t, true, w, lanerec.RunnerHeadless)
		m = send(m, tea.MouseWheelMsg{X: 5, Y: 8, Button: tea.MouseWheelDown})
		if got := selectedID(t, m); got != streamItem || m.keyOf(m.rows[m.cursor]) != "i:"+streamItem {
			t.Fatalf("width %d: the wheel selected %q", w, got)
		}
		m = do(m, "ctrl+p", "stop", "enter")
		has(t, plain(m), []string{"lane stop -C /work/acme-widgets PVTI_w1"}, nil)
	}
	// The item left the list: no other row is drawn as the selected one.
	m, _ := noteOn(t, true, 170, lanerec.RunnerHeadless)
	m = send(m, viewMsg{v: without(streamItem, true), changed: true})
	has(t, plain(m), nil, []string{">@ Conductor", "What it can see"})
}

// Under 160 columns t swaps the telemetry in over a conversation. The keys then go back to it,
// and choose nothing in the list that is under both.
func TestTheTelemetryOverAConversationGoesBackToIt(t *testing.T) {
	for _, back := range []string{"t", "esc", "enter"} {
		m, _ := noteOn(t, true, 100, lanerec.RunnerHeadless)
		m = do(m, "t", "down", "down")
		has(t, plain(m), []string{"feat: widget sizes", "esc back to the conversation"}, []string{"feat: widget colours", "up/down lane"})
		if m = do(m, back); !m.reading() || m.pane.log.item != streamItem {
			t.Errorf("%s did not go back:\n%s", back, plain(m))
		}
	}
	for _, back := range []string{"t", "esc", "enter"} {
		m, _ := proposed(t, 130, 44, &ran{})
		m = do(m, "enter", "t", "down")
		has(t, plain(m), []string{"What it can see", "esc back to the conversation"}, []string{"up/down lane"})
		has(t, plain(do(m, back)), []string{"/state/aaaa.json", "y accept"}, []string{"What should we work on?"})
	}
}
