package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// The path line moves the conversation down a row: a click on a card's choice must still pick
// the choice under it.
func TestAClickPicksTheChoiceUnderThePathLine(t *testing.T) {
	m, jr := cardAsked(t, 160, 34)
	if _, err := jr.Append("acme-widgets", streamItem, lanerec.KindClaim, map[string]any{"lane": "2"}); err != nil {
		t.Fatal(err)
	}
	ask(t, jr, question)
	m = run(m, m.pollStream())
	if m.headRows() != 2 {
		t.Fatalf("no path line:\n%s", plain(m))
	}
	for y, l := range strings.Split(plain(m), "\n") {
		if !strings.Contains(l, "b) a TTL of one minute") {
			continue
		}
		got := send(m, tea.MouseMsg{X: 50, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		if got.palette.step != paletteConfirm || !strings.Contains(plain(got), "TTL of one minute") {
			t.Fatalf("a click on b:\n%s", plain(got))
		}
		return
	}
	t.Fatalf("no card:\n%s", plain(m))
}
