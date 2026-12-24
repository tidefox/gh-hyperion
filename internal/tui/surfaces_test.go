package tui

import (
	"math"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// checkApart checks that each surface is told apart from what lies under it.
func checkApart(t *testing.T, name string, p Palette) {
	t.Helper()
	for _, c := range []struct {
		over, under string
		a, b        Colour
		least       float64
	}{
		{"panel", "background", p.Panel, p.Background, 1.13},
		{"raised", "background", p.Raised, p.Background, 1.35},
		{"raised", "panel", p.Raised, p.Panel, 1.15},
		{"selected", "panel", p.Selected, p.Panel, 1.2},
		{"needs you", "background", p.NeedsYouSurface, p.Background, 1.35},
		{"border", "raised", p.Border, p.Raised, 1.3},
	} {
		if r := contrast(hexRGB(t, c.a), hexRGB(t, c.b)); r < c.least {
			t.Errorf("%s: %s (%s) on %s (%s) is %.2f:1, want %.2f", name, c.over, c.a, c.under, c.b, r, c.least)
		}
	}
}

func TestSurfacesAreToldApart(t *testing.T) {
	checkApart(t, "tidefox-blue", tidefoxBlue())
	for name, c := range map[string]termColours{
		"dark":  colours(t, "#101216", "#c8ccd4", "#e06c75", "#98c379", "#e5c07b", "#61afef", "#c678dd", "#56b6c2"),
		"mocha": colours(t, "#1e1e2e", "#cdd6f4", "#f38ba8", "#a6e3a1", "#f9e2af", "#89b4fa", "#f5c2e7", "#94e2d5"),
		"light": colours(t, "#eff1f5", "#4c4f69", "#d20f39", "#40a02b", "#df8e1d", "#1e66f5", "#ea76cb", "#179299"),
	} {
		checkApart(t, name, derive(c))
	}
}

// Two colours with a meaning each are not one to the eye, whatever the terminal's own are.
func TestTheChecksColoursAreApart(t *testing.T) {
	for name, p := range map[string]Palette{
		"tidefox-blue": tidefoxBlue(),
		"dark":         derive(colours(t, "#101216", "#c8ccd4", "#e06c75", "#98c379", "#e5c07b", "#61afef", "#c678dd", "#56b6c2")),
		"mocha":        derive(colours(t, "#1e1e2e", "#cdd6f4", "#f38ba8", "#a6e3a1", "#f9e2af", "#89b4fa", "#f5c2e7", "#94e2d5")),
		"light":        derive(colours(t, "#eff1f5", "#4c4f69", "#d20f39", "#40a02b", "#df8e1d", "#1e66f5", "#ea76cb", "#179299")),
	} {
		all := map[string]Colour{"local": p.Local, "cloud": p.Cloud, "blue": p.Blue, "orange": p.Orange, "green": p.Green, "red": p.Red}
		for _, a := range []string{"local", "cloud"} {
			on := p.drawnOn()[all[a]]
			if !slices.Contains(on, p.NeedsYouSurface) || !slices.Contains(on, p.Raised) {
				t.Errorf("%s: %s is not held to its surfaces: %v", name, a, on)
			}
			for b, c := range all {
				if a == b {
					continue
				}
				l1, a1, b1 := oklab(hexRGB(t, all[a]))
				l2, a2, b2 := oklab(hexRGB(t, c))
				if d := math.Hypot(math.Hypot(l1-l2, a1-a2), b1-b2); d < 0.05 {
					t.Errorf("%s: %s and %s are %.3f apart", name, a, b, d)
				}
			}
		}
	}
}

func surfaced(t *testing.T, w, h int) Model {
	o := draftOptions(t)
	return draftModel(t, w, h, draftView(), o)
}

func TestTheBarsFrameTheScreen(t *testing.T) {
	m := surfaced(t, 160, 44)
	got := screenCells(t, screenOf(m), 160, 44)
	for _, y := range []int{0, 43} {
		for _, x := range []int{0, 60, 159} {
			if got[y][x].bg != "panel" {
				t.Errorf("line %d column %d is on %s", y+1, x+1, got[y][x].bg)
			}
		}
	}
}

func TestTheChosenActIsMarkedAcrossItsBox(t *testing.T) {
	m := press(surfaced(t, 160, 44), "ctrl+p")
	got := screenCells(t, screenOf(m), 160, 44)
	n, box := 0, 0
	for _, row := range got[bodyTop : len(got)-1] {
		for _, c := range row {
			switch c.bg {
			case "selected":
				n++
			case "panel":
				box++
			}
		}
	}
	if n < 40 || box < 400 {
		t.Errorf("%d cells are selected and %d are on the panel", n, box)
	}
}

// mapDots is where the dots of the map's ground are on screen.
func mapDots(t *testing.T, m Model, w, h int) map[[2]int]bool {
	t.Helper()
	out := map[[2]int]bool{}
	for y, row := range screenCells(t, screenOf(m), w, h) {
		for x, c := range row {
			if y >= bodyTop+mapHead && y < h-1 && x < m.mainWidth() && c.ch == "\u00b7" && c.fg == "dim" && c.bg == "background" {
				out[[2]int{x + m.chart.x, y + m.chart.y}] = true
			}
		}
	}
	return out
}

func TestTheMapHasADottedGroundThatMovesWithIt(t *testing.T) {
	m := press(surfaced(t, 100, 32), "M")
	before := mapDots(t, m, 100, 32)
	if len(before) < 50 {
		t.Fatalf("%d dots", len(before))
	}
	was := m.chart.x
	m.chart.x += 3
	after, same := mapDots(t, m, 100, 32), 0
	for at := range after {
		if before[at] {
			same++
		}
	}
	if m.chart.x == was || same < len(after)/2 {
		t.Errorf("%d of %d dots kept their place on the map", same, len(after))
	}
}

func TestTheMapHasNoDotsWithoutColour(t *testing.T) {
	g := newGrid(40, 10, "")
	th := NewTheme(PlainGlyphs())
	th.Colours = Palette{}
	g.dots(th, space{t: th}.dot)
	if s := strings.Join(g.lines(th), ""); strings.TrimSpace(s) != "" {
		t.Errorf("drew %q", s)
	}
}

func TestAClickTakesTheActUnderItInTheBox(t *testing.T) {
	m := press(surfaced(t, 160, 44), "ctrl+p")
	for y, row := range screenCells(t, screenOf(m), 160, 44) {
		if !strings.HasPrefix(strings.TrimSpace(rowText(row)), "resume") {
			continue
		}
		m = send(m, tea.MouseClickMsg{X: 60, Y: y, Button: tea.MouseLeft})
		if m.palette.act.name != "resume" {
			t.Errorf("the click took %q at step %d", m.palette.act.name, m.palette.step)
		}
		return
	}
	t.Error("no resume in the box")
}
