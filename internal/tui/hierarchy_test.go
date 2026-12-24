package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// Headings are bold blue on every view, and what is under them is not.
func TestHeadingsStandApartFromTheirText(t *testing.T) {
	m := surfaced(t, 160, 44)
	lane := draftOpen(t, m, "PVTI_41")
	for text, m := range map[string]Model{
		"Working  ": m, "Up next": m, "This lane": lane, "Activity": lane, "Done when": lane, "Files  ": lane,
		"Inbox 7": press(m, "b"), "Weekly quota": press(m, "T"), "What just happened": press(m, "T"),
	} {
		wantInk(t, m, text, "blue", true, "")
	}
	wantInk(t, m, "Needs you    ◆", "orange", true, "") // the one heading with a meaning of its own
	wantInk(t, press(m, "b"), "Pick the rounding rule", "text", true, "")
	wantInk(t, press(m, "b"), "#42", "secondary", true, "")
}

func TestThePanelsListsAreColouredByState(t *testing.T) {
	lane := draftOpen(t, surfaced(t, 160, 44), "PVTI_41")
	wantInk(t, lane, "+28", "green", false, "")
	wantInk(t, lane, "✓ Total never", "green", false, "")
	wantInk(t, lane, "Full verify passes", "local", true, "")
	th := lane.theme
	for name, c := range map[string]struct {
		got  []seg
		want []Colour
	}{
		"lines":          {th.changed(5, 1), []Colour{th.Colours.Green, "", th.Colours.Red}},
		"none removed":   {th.changed(5, 0), []Colour{th.Colours.Green, "", th.Colours.Dim}},
		"nothing at all": {th.changed(0, 0), []Colour{th.Colours.Dim, "", th.Colours.Dim}},
		"a path":         {th.pathSegs("internal/cart/total.go"), []Colour{th.Colours.Dim, th.Colours.Text}},
		"a name":         {th.pathSegs("total.go"), []Colour{th.Colours.Text}},
	} {
		if len(c.got) != len(c.want) {
			t.Errorf("%s: %+v", name, c.got)
			continue
		}
		for i, w := range c.want {
			if w != "" && c.got[i].fg != w {
				t.Errorf("%s: %q is %s, want %s", name, c.got[i].s, c.got[i].fg, w)
			}
		}
	}
}

// The model ends where the cost ends, on every card that says who works on it.
func TestTheModelIsFlushRightOnTheCard(t *testing.T) {
	for _, size := range [][2]int{{160, 44}, {200, 50}} {
		m := press(surfaced(t, size[0], size[1]), "M")
		var model, cost int
		for _, l := range strings.Split(plain(m), "\n") {
			if i := strings.Index(l, "Sonnet 5.6"); i >= 0 && cost == 0 {
				model = ansi.StringWidth(l[:i]) + len("Sonnet 5.6")
			}
			if i := strings.Index(l, "$0.31"); i >= 0 {
				cost = ansi.StringWidth(l[:i]) + len("$0.31")
			}
		}
		if model == 0 || model != cost {
			t.Errorf("%v: the model ends at %d and the cost at %d:\n%s", size, model, cost, plain(m))
		}
	}
}

func TestTheCrewGivesWayFromTheLeft(t *testing.T) {
	th := NewTheme(PlainGlyphs())
	c := crew{"Claude Code", "Sonnet 5.6", "medium"}
	for w, want := range map[int][2]string{
		40: {"Claude Code  medium", "Sonnet 5.6"}, 24: {"Claude Code", "Sonnet 5.6"}, 20: {"Claude", "Sonnet 5.6"}, 12: {"", "Sonnet 5.6"},
	} {
		left, right := c.ends(th, w)
		if got := [2]string{textOf(left), textOf(right)}; got != want {
			t.Errorf("%d cells: %q, want %q", w, got, want)
		}
	}
}
