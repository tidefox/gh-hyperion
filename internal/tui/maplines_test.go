package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// fullBoard is the drawings' project with a long queue and a busy day.
func fullBoard(ready, merged int) view.View {
	v := draftView()
	for i := range ready {
		v.Groups[3].Items = append(v.Groups[3].Items, draftItem(100+i, fmt.Sprintf("Queued work %d", i), "Ready", "P2", "S"))
	}
	v.Columns[1].Items = v.Groups[3].Items
	for i := range merged {
		it := draftItem(200+i, fmt.Sprintf("Merged work %d", i), "Done", "P2", "S")
		it.DoneAt = draftNow
		v.Columns[5].Items = append(v.Columns[5].Items, it)
	}
	return v
}

func TestGoldenMapLines(t *testing.T) {
	for _, s := range [][2]int{{160, 44}, {80, 30}} {
		var got strings.Builder
		for _, l := range strings.Split(plain(do(mapOn(t, s[0], s[1], draftView()), "-", "-")), "\n") {
			got.WriteString(strings.TrimRight(l, " ") + "\n")
		}
		path := filepath.Join("testdata", fmt.Sprintf("map_lines_%d.txt", s[0]))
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

func TestMinusAndCtrlWheelZoomOutToOneLineAnItem(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	footer := func(m Model) string {
		ls := strings.Split(plain(m), "\n")
		return ls[len(ls)-1]
	}
	has(t, footer(m), []string{"+ zoom in", "- zoom out"}, nil)
	z := press(m, "-", "-")
	for _, c := range z.mapLaid(z.mainWidth()).cards {
		if c.h != 1 {
			t.Errorf("%s is %d lines high", c.it.ID, c.h)
		}
	}
	has(t, footer(z), []string{"+ zoom in"}, []string{"- zoom out"})
	if further := press(z, "-"); plain(further) != plain(z) {
		t.Error("- went further than one line an item")
	}
	if back := press(z, "+", "+"); back.chart.zoom != zoomCards || plain(back) != plain(m) {
		t.Error("- then + did not come back")
	}
	if two := press(z, "+", "+", "+", "+"); two.chart.zoom != zoomClose {
		t.Errorf("+ four times from the furthest is level %d", two.chart.zoom)
	}
	w := ctrlWheel(ctrlWheel(m, tea.MouseWheelDown), tea.MouseWheelDown)
	if w.chart.zoom != zoomLines || w.chart.sel != m.chart.sel {
		t.Errorf("ctrl with the wheel down: level %d, selected %s", w.chart.zoom, w.chart.sel)
	}
}

func TestAFullBoardFitsOnOneScreen(t *testing.T) {
	for _, w := range []int{160, 80} {
		m := press(mapOn(t, w, 44, fullBoard(30, 25)), "-", "-")
		l := m.mapLaid(m.mainWidth())
		if l.w > m.mainWidth() || l.h > m.mapRows() {
			t.Errorf("%d columns: the map is %dx%d, the screen %dx%d", w, l.w, l.h, m.mainWidth(), m.mapRows())
		}
		screen := plain(m)
		for _, c := range l.cards {
			has(t, screen, []string{cardNumber(c.it)}, nil)
		}
	}
}

func TestALineSaysMarkNumberAndTitleCutToItsColumn(t *testing.T) {
	v := draftView()
	v.Groups[1].Items[0].Title = "feat(cart): keep the total of a cart with several coupons at zero or above"
	for _, w := range []int{160, 80} {
		m := press(mapOn(t, w, 44, v), "-", "-")
		c := mapCardOf(t, m, "PVTI_41")
		mark, _ := m.cardMarks(c.it, c.col)
		line := []rune(strings.Split(plain(m), "\n")[bodyTop+mapHead+c.y])
		got := string(line[c.x : c.x+c.w])
		has(t, got, []string{mark.s + " #41 keep", m.theme.Glyphs.Ellipsis}, []string{"feat", "zero or above"})
	}
}

func TestMarksTellTheStatesApartAtOneLine(t *testing.T) {
	for _, g := range []Glyphs{NerdGlyphs(), PlainGlyphs()} {
		m := press(mapOn(t, 160, 44, draftView()), "-", "-")
		m.theme.Glyphs = g
		f := m.facts["PVTI_44"]
		f.step, f.failed, f.pathKnown = stepCI, true, true
		m.facts["PVTI_44"] = f
		seen := map[string]string{}
		// Queued, working, failed, needs you and merged.
		for _, id := range []string{"PVTI_45", "PVTI_41", "PVTI_44", "PVTI_42", "PVTI_38"} {
			c := mapCardOf(t, m, id)
			mark, _ := m.cardMarks(c.it, c.col)
			if other, ok := seen[mark.s]; ok {
				t.Errorf("%s: %s and %s have the same mark %q", g.Name, other, id, mark.s)
			}
			seen[mark.s] = id
		}
	}
}

func TestNeedsYouAndTheSelectionKeepTheirSurfacesAtOneLine(t *testing.T) {
	m := press(mapOn(t, 160, 44, draftView()), "-", "-")
	m.chart.sel = "PVTI_41"
	m.reveal()
	got := screenCells(t, screenOf(m), 160, 44)
	for id, want := range map[string]string{"PVTI_41": "selected", "PVTI_42": "needs-you-surface", "PVTI_44": "raised"} {
		c := mapCardOf(t, m, id)
		if bg := got[bodyTop+mapHead+c.y][c.x+c.w-1].bg; bg != want {
			t.Errorf("%s is on %q, not %q", id, bg, want)
		}
	}
}

func TestArrowsClicksTracksAndWaitingLinesAtOneLine(t *testing.T) {
	for _, w := range []int{160, 80} {
		m := press(mapOn(t, w, 30, draftView()), "-", "-")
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

	m := press(mapOn(t, 160, 44, draftView()), "-", "-")
	screen := strings.Split(plain(m), "\n")
	marks := m.theme.Glyphs.mapLines()
	from, to := mapCardOf(t, m, "PVTI_45"), mapCardOf(t, m, "PVTI_41")
	has(t, screen[bodyTop+mapHead+to.y], []string{marks.passed + marks.passed}, nil)
	has(t, screen[bodyTop+mapHead+from.y], []string{marks.straight}, nil)
	c := mapCardOf(t, m, "PVTI_46")
	m = send(m, leftClick(c.x-m.chart.x+3, bodyTop+mapHead+c.y-m.chart.y))
	if m.chart.sel != "PVTI_46" {
		t.Errorf("a click selected %s", m.chart.sel)
	}
}

func TestEveryLineOfTheMapFitsAtOneLine(t *testing.T) {
	v := fullBoard(30, 25)
	v.Groups[1].Items[0].Title = "購物車總金額不得低於零元 👨‍👩‍👧‍👦 \x1b[31mred"
	for _, w := range []int{200, 160, 80, 41, 12} {
		for _, h := range []int{44, 9} {
			m := press(mapOn(t, w, h, v), "-", "-")
			for _, k := range []string{"", "left", "down", "right"} {
				if k != "" {
					m = press(m, k)
				}
				ls := strings.Split(m.View().Content, "\n")
				if len(ls) != h {
					t.Fatalf("%dx%d has %d lines", w, h, len(ls))
				}
				for i, l := range ls {
					if cells.StringWidth(l) != w {
						t.Fatalf("%dx%d after %q: line %d is %d cells", w, h, k, i, cells.StringWidth(l))
					}
				}
			}
		}
	}
}
