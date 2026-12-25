package tui

import (
	"testing"

	"github.com/tidefox/gh-hyperion/internal/view"
)

func TestReadyItemSaysWhyItIsHeld(t *testing.T) {
	m := Model{theme: Theme{}}
	for _, c := range []struct {
		it         view.Item
		card, list string
	}{
		{view.Item{Status: statusReady, Held: "waits on a ruling"}, "waits on a ruling", "Waits on a ruling"},
		// The claim's reason comes first: it judges a ruling before depends_on.
		{view.Item{Status: statusReady, Held: "waits on lane 2 (paths overlap)", WaitsOn: []string{"#41"}},
			"waits on lane 2 (paths overlap)", "Waits on lane 2 (paths overlap)"},
		{view.Item{Status: statusReady, WaitsOn: []string{"#41"}}, "waits on #41", "Waits on #41"},
		{view.Item{Status: statusReady}, "next free lane", "Ready for a free lane"},
	} {
		if got := m.cardState(c.it).text.s; got != c.card {
			t.Errorf("card of %+v says %q, want %q", c.it, got, c.card)
		}
		if got := m.doing(c.it, true).s; got != c.list {
			t.Errorf("row of %+v says %q, want %q", c.it, got, c.list)
		}
	}
}
