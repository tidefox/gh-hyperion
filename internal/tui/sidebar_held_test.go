package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/view"
)

func TestSidebarSaysWhyAReadyItemIsHeld(t *testing.T) {
	const long = "waits on quota (claude seven_day 99% used, pace 35%, resets 2026-12-20T22:00:00Z)"
	for _, c := range []struct {
		name string
		it   view.Item
		want []string
		not  []string
	}{
		{"a long reason", view.Item{Held: long}, []string{"Held back " + long}, []string{"Waits on"}},
		{"a reason and dependencies", view.Item{Held: "waits on a ruling", WaitsOn: []string{"#41", "#42"}},
			[]string{"Held back waits on a ruling", "Waits on #41, #42"}, nil},
		{"claimable", view.Item{}, nil, []string{"Held back", "Waits on"}},
	} {
		c.it.ID, c.it.Title, c.it.Status = "PVTI_ready", "feat: x", statusReady
		m := start(t, 160, 40, testView())
		p := &factPanel{m: m, w: 30}
		p.item(c.it)
		var b strings.Builder
		for _, l := range p.out {
			s := ansi.Strip(l)
			if got := cells.StringWidth(s); got > p.w {
				t.Errorf("%s: a line of %d cells in a panel of %d: %q", c.name, got, p.w, s)
			}
			b.WriteString(s + "\n")
		}
		// Without spaces, as a wrap may break a word too, such as a date at its hyphen.
		squeeze := func(s string) string { return strings.Join(strings.Fields(s), "") }
		words := strings.Join(strings.Fields(b.String()), " ")
		for _, want := range c.want {
			if !strings.Contains(squeeze(words), squeeze(want)) {
				t.Errorf("%s: the panel lacks %q:\n%s", c.name, want, b.String())
			}
		}
		for _, not := range c.not {
			if strings.Contains(words, not) {
				t.Errorf("%s: the panel says %q:\n%s", c.name, not, b.String())
			}
		}
	}
}
