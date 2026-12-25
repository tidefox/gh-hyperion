package tui

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// cardText is what the card of an item says, its lines joined by newlines.
func cardText(t *testing.T, m Model, id string) string {
	t.Helper()
	var out strings.Builder
	for _, r := range mapCardOf(t, m, id).rows {
		for _, s := range r.left {
			out.WriteString(s.s)
		}
		out.WriteString(" ")
		for _, s := range r.right {
			out.WriteString(s.s)
		}
		out.WriteString("\n")
	}
	return out.String()
}

// unwrapped is a card's text as one line, for what wraps.
func unwrapped(s string) string { return strings.Join(strings.Fields(s), " ") }

func ctrlWheel(m Model, b tea.MouseButton) Model {
	return send(m, tea.MouseWheelMsg{X: 5, Y: bodyTop + 5, Button: b, Mod: tea.ModCtrl})
}

func TestGoldenMapClose(t *testing.T) {
	for _, s := range [][2]int{{160, 44}, {80, 30}} {
		var got strings.Builder
		for _, l := range strings.Split(plain(do(mapOn(t, s[0], s[1], draftView()), "+", "+")), "\n") {
			got.WriteString(strings.TrimRight(l, " ") + "\n")
		}
		path := filepath.Join("testdata", fmt.Sprintf("map_close_%d.txt", s[0]))
		if *update {
			if err := os.WriteFile(path, []byte(got.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if want, err := os.ReadFile(path); err != nil || got.String() != string(want) {
			t.Errorf("%d columns differ from %s (%v):\n%s", s[0], path, err, got.String())
		}
	}
}

func TestKeysAndCtrlWheelZoomTheMap(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	far := mapCardOf(t, m, "PVTI_41")
	footer := func(m Model) string {
		ls := strings.Split(plain(m), "\n")
		return ls[len(ls)-1]
	}
	has(t, footer(m), []string{"+ zoom in", "- zoom out"}, nil)
	has(t, footer(mapOn(t, 80, 30, draftView())), []string{"+ zoom in", "ctrl+p commands"}, nil)
	for _, in := range []string{"+", "="} {
		z := press(m, in, in)
		if c := mapCardOf(t, z, "PVTI_41"); z.chart.zoom != zoomClose || len(c.steps) == 0 || far.steps != nil {
			t.Errorf("%s: the card is %dx%d, was %dx%d", in, c.w, c.h, far.w, far.h)
		}
		has(t, footer(z), []string{"- zoom out"}, []string{"+ zoom in"})
		if back := press(z, "-", "-"); back.chart.zoom != zoomCards || plain(back) != plain(m) {
			t.Errorf("%s then - did not come back", in)
		}
	}
	z := ctrlWheel(ctrlWheel(m, tea.MouseWheelUp), tea.MouseWheelUp)
	if z.chart.zoom != zoomClose || z.chart.sel != m.chart.sel {
		t.Errorf("ctrl with the wheel up: level %d, selected %s", z.chart.zoom, z.chart.sel)
	}
	if back := ctrlWheel(ctrlWheel(z, tea.MouseWheelDown), tea.MouseWheelDown); back.chart.zoom != zoomCards || back.chart.sel != m.chart.sel {
		t.Errorf("ctrl with the wheel down: level %d, selected %s", back.chart.zoom, back.chart.sel)
	}
}

func TestQueuedAndMergedCardsShowTheirWholeTitleCloseUp(t *testing.T) {
	v := draftView()
	long := "docs: say in full how orders are exported and which of their columns can be left out"
	v.Groups[3].Items[0].Title = long
	v.Columns[5].Items[0].Title = long
	m := press(mapOn(t, 80, 30, v), "+", "+")
	for _, id := range []string{"PVTI_45", "PVTI_38"} {
		has(t, unwrapped(strings.ReplaceAll(cardText(t, m, id), "○ ", "")), []string{"can be left out", "docs: say in full"}, nil)
	}
}

func TestTheSelectionStaysOnScreenThroughAZoom(t *testing.T) {
	for _, size := range [][2]int{{160, 44}, {160, 24}, {80, 30}, {80, 24}} {
		m := mapOn(t, size[0], size[1], draftView())
		on := func(m Model, what string) {
			t.Helper()
			c := mapCardOf(t, m, m.chart.sel)
			x, cw := c.focus()
			x, y := x-m.chart.x, c.y-m.chart.y
			if x < 0 || x+cw > m.mainWidth() || y < 0 || y+min(c.h, m.listHeight()-mapHead) > m.listHeight()-mapHead {
				t.Errorf("%v %s: %s is off the screen", size, what, m.chart.sel)
			}
		}
		for _, card := range m.mapLaid(m.mainWidth()).cards {
			m.chart.sel = card.it.ID
			m.reveal()
			z := press(m, "+", "+")
			if z.chart.sel != card.it.ID {
				t.Fatalf("%v: zooming in selected %s for %s", size, z.chart.sel, card.it.ID)
			}
			on(z, "in")
			on(press(z, "-", "-"), "out")
		}
	}
}

func TestArrowsReachEveryCardCloseUp(t *testing.T) {
	for _, w := range []int{160, 80} {
		m := press(mapOn(t, w, 30, draftView()), "+", "+")
		seen := map[string]bool{}
		var walk func(m Model)
		walk = func(m Model) {
			if seen[m.chart.sel] {
				return
			}
			seen[m.chart.sel] = true
			for _, k := range []string{"up", "down", "left", "right"} {
				walk(press(m, k))
			}
		}
		walk(m)
		if all := m.mapLaid(m.mainWidth()).cards; len(seen) != len(all) {
			t.Errorf("%d columns: the arrows reach %d of %d cards", w, len(seen), len(all))
		}
	}
}

func TestClicksTracksAndWaitingLinesCloseUp(t *testing.T) {
	m := press(mapOn(t, 160, 44, draftView()), "+", "+")
	m.chart.sel = "PVTI_45"
	m.reveal()
	l := m.mapLaid(m.mainWidth())
	screen := strings.Split(plain(m), "\n")
	marks := m.theme.Glyphs.mapLines()
	// The queued item waits on #41: their lines are joined, and #41's track comes to its card.
	from, to := mapCardOf(t, m, "PVTI_45"), mapCardOf(t, m, "PVTI_41")
	line := screen[bodyTop+mapHead+to.line(l.pad)-m.chart.y]
	has(t, line, []string{marks.passed + marks.passed}, nil)
	has(t, screen[bodyTop+mapHead+from.y+l.pad-m.chart.y], []string{marks.straight}, nil)
	// A click on a card's last line selects it.
	c := mapCardOf(t, m, "PVTI_46")
	m = send(m, leftClick(c.x-m.chart.x+3, bodyTop+mapHead+c.y+c.h-1-m.chart.y))
	if m.chart.sel != "PVTI_46" {
		t.Errorf("a click selected %s", m.chart.sel)
	}
}

func TestTheZoomIsKeptThroughTheOtherViews(t *testing.T) {
	m := press(mapOn(t, 160, 44, draftView()), "+", "+")
	for _, keys := range [][]string{{"b", "b"}, {"T", "T"}, {"M", "M"}, {"c", "esc", "esc"}, {"enter", "esc"}} {
		if m = do(m, keys...); m.chart.zoom != zoomClose {
			t.Errorf("%v lost the zoom", keys)
		}
	}
}

func TestEveryLineOfTheMapFitsCloseUp(t *testing.T) {
	v := draftView()
	titles := []string{"ตะกร้าสินค้าว่างเปล่าน้ำ", "購物車總金額不得低於零元", "family 👨‍👩‍👧‍👦 cart \x1b[31mred", strings.Repeat("long", 30)}
	n := 0
	for _, items := range v.Groups {
		for i := range items.Items {
			items.Items[i].Title = titles[n%len(titles)]
			n++
		}
	}
	for _, w := range []int{200, 160, 80, 41, 12} {
		for _, h := range []int{44, 30, 9} {
			m := press(mapOn(t, w, h, v), "+", "+")
			for _, k := range []string{"", "left", "left", "down", "right"} {
				if k != "" {
					m = press(m, k)
				}
				ls := strings.Split(m.View().Content, "\n")
				if i := slices.IndexFunc(ls, func(l string) bool { return cells.StringWidth(l) != w }); len(ls) != h || i >= 0 {
					t.Fatalf("%dx%d after %q: %d lines, line %d: %q", w, h, k, len(ls), i, ansi.Strip(ls[max(0, i)]))
				}
			}
		}
	}
}

// yardstick is work of the kind drawing does, building and measuring short strings, that no
// change to the UI can touch.
func yardstick() {
	n := 0
	for i := range 12_000 {
		var b strings.Builder
		for _, word := range []string{"queued", "piece", "of", "work"} {
			b.WriteString(word)
			b.WriteByte(' ')
		}
		b.WriteString(strconv.Itoa(i))
		n += utf8.RuneCountInString(strings.ToUpper(b.String()))
	}
	runtime.KeepAlive(n)
}

// No wall-clock limit holds on a busy machine, so the test compares: a key press against the
// yardstick, which takes about as long, so that load slows them alike.
func TestAKeyOnABusyMapDrawsWithinAFrame(t *testing.T) {
	v := draftView()
	// Four lanes, and twenty other items: the draft's two ready and nine merged, and nine more.
	for i := range 9 {
		it := draftItem(100+i, fmt.Sprintf("Another queued piece of work, number %d", i), "Ready", "P2", "S")
		v.Groups[3].Items = append(v.Groups[3].Items, it)
	}
	v.Columns[1].Items = v.Groups[3].Items
	for _, zoom := range []string{"", "+"} {
		m := mapOn(t, 160, 44, v)
		if zoom != "" {
			m = press(m, zoom, zoom)
		}
		if n := len(m.mapLaid(m.mainWidth()).cards); n != 24 {
			t.Fatalf("%d cards", n)
		}
		timed := func(f func()) time.Duration {
			began := time.Now()
			f()
			return time.Since(began)
		}
		// In turns, so that a change in the machine's load reaches both, and the best of each.
		runtime.GC()
		best, yard := time.Duration(math.MaxInt64), time.Duration(math.MaxInt64)
		for range 200 {
			best = min(best, timed(func() { _ = press(m, "down").View() }))
			yard = min(yard, timed(yardstick))
		}
		t.Logf("zoom %q: a key press %s, the yardstick %s", zoom, best, yard)
		if best > 3*yard {
			t.Errorf("zoom %q: a key press took %s to draw, over 3 times the yardstick's %s", zoom, best, yard)
		}
	}
}
