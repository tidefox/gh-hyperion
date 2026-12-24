package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// longSummary is a summary of n points, each a line at any width.
func longSummary(n int) string {
	var s strings.Builder
	for i := range n {
		fmt.Fprintf(&s, "- point %03d\n", i)
	}
	return s.String()
}

// shown is the panel's lines as they are on screen.
func shown(m Model) []string {
	w := teleCols - 4
	if m.w < threeFrom {
		w = m.w - 4
	}
	var out []string
	for _, l := range (telemetryView{}).lines(m, w) {
		out = append(out, strings.TrimRight(ansi.Strip(l), " "))
	}
	return out[:min(len(out), m.listHeight())]
}

func roll(m Model, x int, b tea.MouseButton) Model {
	return send(m, tea.MouseWheelMsg{X: x, Y: bodyTop + 2, Button: b})
}

func page(m Model, key rune) Model { return send(m, tea.KeyPressMsg{Code: key}) }

func TestTheSummaryTakesTheLinesThePanelHasLeft(t *testing.T) {
	m := panelOn(t, 160, 80, "PVTI_42", summaryWorktree(t, longSummary(20)))
	got := strings.Join(shown(m), "\n")
	has(t, got, []string{"point 019", "This lane"}, []string{"more line"})

	m = panelOn(t, 160, 80, "PVTI_42", summaryWorktree(t, longSummary(200)))
	lines := shown(m)
	got = strings.Join(lines, "\n")
	if len(lines) != m.listHeight() || !strings.Contains(lines[len(lines)-1], "more below") {
		t.Fatalf("the last of %d lines does not say there is more:\n%s", m.listHeight(), got)
	}
	// The numbers are all there, down to the last of them, with more summary than summaryRows.
	has(t, got, []string{"point 020", "This lane", "Setup"}, []string{"point 199"})
}

func TestTheSummaryTakesAtLeastItsRowsOnAShortScreen(t *testing.T) {
	m := panelOn(t, 160, 24, "PVTI_42", summaryWorktree(t, longSummary(30)))
	got := panel(m)
	has(t, got, []string{fmt.Sprintf("point %03d", summaryRows-2), "19 more lines"}, []string{fmt.Sprintf("point %03d", summaryRows-1)})
}

// scrollThrough pages down until nothing moves and returns every line that was on screen.
func scrollThrough(t *testing.T, m Model) (string, Model) {
	t.Helper()
	var seen []string
	for range 200 {
		lines := shown(m)
		seen = append(seen, lines...)
		next := page(m, tea.KeyPgDown)
		if strings.Join(shown(next), "\n") == strings.Join(lines, "\n") {
			return strings.Join(seen, "\n"), next
		}
		m = next
	}
	t.Fatal("it never ends")
	return "", m
}

func TestTheWholeSummaryIsReachedByScrolling(t *testing.T) {
	for _, size := range [][2]int{{160, 16}, {160, 44}, {160, 90}, {100, 16}, {80, 44}} {
		m := panelOn(t, size[0], size[1], "PVTI_42", summaryWorktree(t, longSummary(120)))
		got, end := scrollThrough(t, m)
		for i := range 120 {
			if p := fmt.Sprintf("point %03d", i); !strings.Contains(got, p) {
				t.Fatalf("%v: %q was never on screen", size, p)
			}
		}
		has(t, got, []string{"Which rounding", "This lane", "Setup"}, nil)
		last := shown(end)
		if strings.Contains(last[len(last)-1], "more below") {
			t.Errorf("%v: the end says there is more:\n%s", size, strings.Join(last, "\n"))
		}
		for range 200 {
			end = page(end, tea.KeyPgUp)
		}
		if strings.Join(shown(end), "\n") != strings.Join(shown(m), "\n") {
			t.Errorf("%v: paging up does not get back to the top", size)
		}
	}
}

func TestTheWheelScrollsThePanelAndMovesTheSelectionOverTheMap(t *testing.T) {
	m := panelOn(t, 160, 24, "PVTI_42", summaryWorktree(t, longSummary(60)))
	top := strings.Join(shown(m), "\n")
	down := roll(m, 150, tea.MouseWheelDown)
	if down.chart.sel != "PVTI_42" || strings.Join(shown(down), "\n") == top {
		t.Errorf("the wheel over the panel: selected %q, panel\n%s", down.chart.sel, strings.Join(shown(down), "\n"))
	}
	if up := roll(down, 150, tea.MouseWheelUp); strings.Join(shown(up), "\n") != top {
		t.Error("the wheel did not come back")
	}
	if over := roll(m, 10, tea.MouseWheelDown); over.chart.sel == "PVTI_42" {
		t.Error("the wheel over the map did not move the selection")
	}

	// Below 160 columns the panel is swapped in over the whole body.
	m = panelOn(t, 100, 24, "PVTI_42", summaryWorktree(t, longSummary(60)))
	down = roll(m, 10, tea.MouseWheelDown)
	if down.chart.sel != "PVTI_42" || strings.Join(shown(down), "\n") == strings.Join(shown(m), "\n") {
		t.Errorf("the wheel over the swapped panel: selected %q", down.chart.sel)
	}
}

func TestAnotherItemStartsThePanelAtTheTop(t *testing.T) {
	m := panelOn(t, 160, 24, "PVTI_42", summaryWorktree(t, longSummary(60)))
	top := strings.Join(shown(m), "\n")
	m = page(m, tea.KeyPgDown)
	other := roll(m, 10, tea.MouseWheelDown)
	if other.chart.sel == "PVTI_42" || other.scroll.at != 0 {
		t.Fatalf("selected %q, scrolled %d", other.chart.sel, other.scroll.at)
	}
	back := roll(other, 10, tea.MouseWheelUp)
	if back.chart.sel != "PVTI_42" || strings.Join(shown(back), "\n") != top {
		t.Errorf("back on the item, not at the top: %q scrolled %d", back.chart.sel, back.scroll.at)
	}
}

func TestOtherPanelsDoNotScroll(t *testing.T) {
	m := panelOn(t, 160, 16, "PVTI_42", summaryWorktree(t, longSummary(60)))
	m = do(m, "M")
	before := strings.Join(shown(m), "\n")
	has(t, before, nil, []string{"more below"})
	if got := roll(m, 150, tea.MouseWheelDown); strings.Join(shown(got), "\n") != before {
		t.Error("the lane list's panel scrolled")
	}
}
