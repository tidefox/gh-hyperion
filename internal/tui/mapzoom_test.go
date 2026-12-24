package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/view"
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
		for _, l := range strings.Split(plain(do(mapOn(t, s[0], s[1], draftView()), "+")), "\n") {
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
		z := press(m, in)
		if c := mapCardOf(t, z, "PVTI_41"); z.chart.zoom != zoomClose || c.w <= far.w || c.h <= far.h {
			t.Errorf("%s: the card is %dx%d, was %dx%d", in, c.w, c.h, far.w, far.h)
		}
		has(t, footer(z), []string{"- zoom out"}, []string{"+ zoom in"})
		if back := press(z, "-"); back.chart.zoom != zoomCards || plain(back) != plain(m) {
			t.Errorf("%s then - did not come back", in)
		}
	}
	z := ctrlWheel(m, tea.MouseWheelUp)
	if z.chart.zoom != zoomClose || z.chart.sel != m.chart.sel {
		t.Errorf("ctrl with the wheel up: level %d, selected %s", z.chart.zoom, z.chart.sel)
	}
	if back := ctrlWheel(z, tea.MouseWheelDown); back.chart.zoom != zoomCards || back.chart.sel != m.chart.sel {
		t.Errorf("ctrl with the wheel down: level %d, selected %s", back.chart.zoom, back.chart.sel)
	}
}

func TestACardCloseUpSaysHowItsLaneIsGettingOn(t *testing.T) {
	v := draftView()
	v.Groups[1].Items[0].Title = "feat(cart): keep the total of a cart with several coupons at zero or above"
	m := press(mapOn(t, 160, 44, v), "+")
	got := cardText(t, m, "PVTI_41")
	has(t, unwrapped(got), []string{"feat(cart): keep the total of a cart with several", "at zero or above",
		"3 of 4 checks met", "#41 lane 1", "12m $0.31"}, nil)
	for _, name := range stepNames {
		has(t, got, []string{name}, nil)
	}
	f := m.facts["PVTI_41"]
	if len(f.acts) != mapActs || f.acts[mapActs-1] != verifyingNow {
		t.Fatalf("the last acts are %q", f.acts)
	}
	has(t, got, []string{"Commit the fix", "The rule holds", verifyingNow}, []string{"Run the cart tests"})
	// The step it is on has its own mark.
	has(t, got, []string{m.theme.Glyphs.cell(m.theme.Glyphs.Pending) + " " + stepNames[f.step]}, nil)
}

func TestACardInNeedsYouShowsItsQuestion(t *testing.T) {
	m := press(mapOn(t, 160, 44, draftView()), "+")
	got := cardText(t, m, "PVTI_42")
	has(t, unwrapped(got), []string{"Asks: Which rounding rule should tax use? Both pass today's tests. They differ by a cent on some orders.",
		"0 of 2 checks met", "Approval"}, nil)
	for _, s := range m.facts["PVTI_42"].acts {
		has(t, got, nil, []string{s})
	}
}

func TestQueuedAndMergedCardsShowTheirWholeTitleCloseUp(t *testing.T) {
	v := draftView()
	long := "docs: say in full how orders are exported and which of their columns can be left out"
	v.Groups[3].Items[0].Title = long
	v.Columns[5].Items[0].Title = long
	m := press(mapOn(t, 80, 30, v), "+")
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
			x, y := c.x-m.chart.x, c.y-m.chart.y
			if x < 0 || x+c.w > m.mainWidth() || y < 0 || y+min(c.h, m.listHeight()-mapHead) > m.listHeight()-mapHead {
				t.Errorf("%v %s: %s is off the screen", size, what, m.chart.sel)
			}
		}
		for _, card := range m.mapLaid(m.mainWidth()).cards {
			m.chart.sel = card.it.ID
			m.reveal()
			z := press(m, "+")
			if z.chart.sel != card.it.ID {
				t.Fatalf("%v: zooming in selected %s for %s", size, z.chart.sel, card.it.ID)
			}
			on(z, "in")
			on(press(z, "-"), "out")
		}
	}
}

func TestArrowsReachEveryCardCloseUp(t *testing.T) {
	for _, w := range []int{160, 80} {
		m := press(mapOn(t, w, 30, draftView()), "+")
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
	m := press(mapOn(t, 160, 44, draftView()), "+")
	m.chart.sel = "PVTI_45"
	m.reveal()
	l := m.mapLaid(m.mainWidth())
	screen := strings.Split(plain(m), "\n")
	marks := m.theme.Glyphs.mapLines()
	// The queued item waits on #41: their lines are joined, and #41's track comes to its card.
	from, to := mapCardOf(t, m, "PVTI_45"), mapCardOf(t, m, "PVTI_41")
	line := screen[bodyTop+mapHead+to.y+l.pad-m.chart.y]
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
	m := press(mapOn(t, 160, 44, draftView()), "+")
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
			m := press(mapOn(t, w, h, v), "+")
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
			m = press(m, zoom)
		}
		if n := len(m.mapLaid(m.mainWidth()).cards); n != 24 {
			t.Fatalf("%d cards", n)
		}
		// The best of several, so that a busy machine does not fail it.
		best := time.Hour
		for range 10 {
			began := time.Now()
			_ = press(m, "down").View()
			best = min(best, time.Since(began))
		}
		if best > 16*time.Millisecond {
			t.Errorf("zoom %q: a key press took %s to draw", zoom, best)
		}
	}
}

// A lane with no journal of its claim still has a card close up.
func TestACardWithNoPathSaysSo(t *testing.T) {
	m := press(mapOn(t, 160, 44, draftView()), "+")
	m.facts["PVTI_44"] = laneFacts{latest: "cannot read the lane"}
	has(t, cardText(t, m, "PVTI_44"), []string{"its step is not known", "cannot read the lane"}, []string{stepNames[stepClaimed]})
}

func TestActWords(t *testing.T) {
	j := rowJob{worktree: "/w", verify: "go test ./...", it: view.Item{}}
	for want, b := range map[string]LaneBlock{
		"Read internal/a.go":  {Kind: BlockTool, Tool: "Read", Text: "/w/internal/a.go"},
		"ls":                  {Kind: BlockTool, Tool: "Bash", Text: "ls"},
		"Ran the full verify": {Kind: BlockTool, Tool: "Bash", Text: "go test ./...", Status: "ok"},
		"":                    {Kind: BlockThink},
	} {
		if got := actWords(b, j); got != want {
			t.Errorf("%+v is %q, not %q", b, got, want)
		}
	}
}
