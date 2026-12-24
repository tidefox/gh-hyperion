package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func dragTo(m Model, x, y int) Model {
	return send(m, tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseLeft})
}

func TestShiftAndTheArrowsMoveTheMap(t *testing.T) {
	m := press(mapOn(t, 100, 30, draftView()), "+", "+")
	x, sel := m.chart.x, m.chart.sel
	for _, keys := range [][2]string{{"shift+left", "shift+right"}, {"H", "L"}} {
		l := press(m, keys[0])
		if l.chart.x != x-panX || l.chart.sel != sel {
			t.Errorf("%s: at %d, was %d; selected %s", keys[0], l.chart.x, x, l.chart.sel)
		}
		if back := press(l, keys[1]); back.chart.x != x {
			t.Errorf("%s: at %d, was %d", keys[1], back.chart.x, x)
		}
	}
	for range 99 {
		m = press(m, "shift+left", "shift+up")
	}
	// It goes past its edges, but never off the screen.
	x, y := m.chart.x, m.chart.y
	if x != keepX-m.mainWidth() || y != keepY-m.mapRows() {
		t.Errorf("the map stopped at %d, %d", x, y)
	}
	// It stays there as the clock ticks, until something is chosen.
	if m = send(m, viewMsg{v: draftView(), changed: true}); m.chart.x != x || m.chart.y != y {
		t.Errorf("a new view moved the map to %d", m.chart.x)
	}
	if m = press(m, "down"); m.chart.x == x {
		t.Error("choosing a lane left it off the screen")
	}
}

func TestTheMapIsDragged(t *testing.T) {
	m := press(mapOn(t, 100, 30, draftView()), "+", "+")
	x := m.chart.x
	if x < 20 {
		t.Fatalf("the map is at %d: nothing to drag to", x)
	}
	c := mapCardOf(t, m, m.chart.sel)
	fx, _ := c.focus()
	at := leftClick(fx-x+3, bodyTop+mapHead+c.y+1-m.chart.y) // on the selected card
	m = dragTo(send(m, at), at.X+10, at.Y)
	if m.chart.x != x-10 {
		t.Errorf("dragged 10 to the right, the map is at %d, was %d", m.chart.x, x)
	}
	if m = send(m, tea.MouseReleaseMsg{X: at.X + 10, Y: at.Y, Button: tea.MouseLeft}); m.entered() {
		t.Error("a drag opened the lane")
	}
	if m = dragTo(m, at.X+20, at.Y); m.chart.x != x-10 {
		t.Error("the map moved with the button up")
	}
}

func TestFitShowsTheWholeMap(t *testing.T) {
	m := press(mapOn(t, 160, 44, draftView()), "+", "+")
	if !m.overflows() || !strings.Contains(plain(m), "0 fit") {
		t.Fatal("the map fits close up")
	}
	if m = press(m, "0"); m.overflows() || m.chart.x != 0 || m.chart.y != 0 {
		t.Errorf("0 went to level %d at %d, %d", m.chart.zoom, m.chart.x, m.chart.y)
	}
	if strings.Contains(plain(m), "0 fit") {
		t.Error("the key is hinted where it does nothing")
	}
}

func TestTheOverviewShowsWhereTheScreenIs(t *testing.T) {
	m := press(mapOn(t, 160, 44, draftView()), "+", "+")
	marks := func(m Model) int { return strings.Count(plain(m), "▪") }
	if marks(m) == 0 {
		t.Fatalf("no overview:\n%s", plain(m))
	}
	if n := marks(press(m, "0")); n != 0 {
		t.Errorf("a map that fits has an overview of %d marks", n)
	}
	// It is never over the selected card.
	for _, c := range m.mapLaid(m.mainWidth()).cards {
		m.chart.sel = c.it.ID
		m.reveal()
		fx, _ := c.focus()
		ls := strings.Split(plain(m), "\n")
		for y := c.y; y < c.y+c.h; y++ {
			l := []rune(ls[bodyTop+mapHead+y-m.chart.y])
			if x := fx - m.chart.x; strings.ContainsRune(string(l[x:min(len(l), x+mapStep)]), '▪') {
				t.Errorf("the overview is over %s", c.it.ID)
			}
		}
	}
}
