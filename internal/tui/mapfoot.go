package tui

import (
	"slices"
	"strconv"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The line at the foot of the map (docs/ui-design.md, "Map"): what Hyperion is doing, and the last
// thing that happened. A click on it opens the foreman's panel.

const footScan = 8 // the cells of the light before it

// mapFoot is the lines the foot takes: the line and, where there is room, a rule over it.
func (m Model) mapFoot() int {
	switch h := m.listHeight(); {
	case h >= overviewFromHeight:
		return 2
	case h >= 10:
		return 1
	}
	return 0
}

// mapRows is the lines the map itself has: all but its head and its foot.
func (m Model) mapRows() int { return max(1, m.listHeight()-mapHead-m.mapFoot()) }

// hyperionDoes is what Hyperion is doing, in a few words, and whether that is work.
func (m Model) hyperionDoes() (does seg, busy bool) {
	t, f := m.theme, m.v.Foreman
	lanes, checks := m.lanesAtWork()
	var parts []string
	if lanes > 0 {
		parts = append(parts, plural(lanes, "lane", "lanes")+" at work")
	}
	if checks > 0 {
		parts = append(parts, strconv.Itoa(checks)+" in CI")
	}
	at := strings.Join(parts, ", ")
	busy = at != ""
	held := func(s, reason string) string {
		if reason = clean(reason); reason != "" {
			s += ": " + reason
		}
		if busy {
			s += ". " + at
		}
		return s
	}
	switch {
	case f.Halted != nil:
		return t.red(held("Halted", f.Halted.Reason)), busy
	case f.Run.State == view.ForemanEnded:
		return t.red(held("The foreman ended without a stop", "")), busy
	case f.Run.State == view.ForemanStopped:
		return t.bold(held("The foreman is not running", "")), busy
	case f.Paused != nil:
		return t.bold(held("Paused", f.Paused.Reason)), busy
	case f.Refused != nil:
		return t.bold(held("Claims wait for a trusted agent-context file", "")), busy
	case f.RefusedUnread != "":
		return t.bold(held("Cannot read whether claims wait", "")), busy
	}
	blocked, review := m.needs(m.needing())
	var wait []string
	if blocked > 0 {
		wait = append(wait, strconv.Itoa(blocked)+" blocked")
	}
	if review > 0 {
		wait = append(wait, strconv.Itoa(review)+" to review")
	}
	waits := strings.Join(wait, ", ")
	ready, _ := m.v.Group(view.GroupReady)
	switch {
	case busy && waits != "":
		return t.text(at + ", " + waits), true
	case busy:
		return t.text(at), true
	case waits != "":
		return t.text("Waits for you: " + waits), false
	case len(ready.Items) == 0:
		return t.text("Nothing is ready to claim"), false
	case f.Run.NoClaim != nil:
		return t.text("Claims nothing: " + clean(f.Run.NoClaim.Reason)), false
	}
	return t.text("Looks for the next item to claim"), false
}

// drawFoot draws it over the grid's last lines.
func (m Model) drawFoot(g *grid) {
	t, n := m.theme, m.mapFoot()
	if n == 0 {
		return
	}
	if n > 1 {
		g.put(0, g.h-2, "", t.border(strings.Repeat(t.Glyphs.Line, g.w)))
	}
	y := g.h - 1
	g.put(0, y, "", t.text(strings.Repeat(" ", g.w)))
	does, busy := m.hyperionDoes()
	left := append([]seg{t.text(" ")}, m.footLight(busy)...)
	left = append(left, t.text("  "), t.blue("Hyperion").strong(), t.text("  "), does)

	var right []seg
	if len(m.v.Events) > 0 {
		e := m.v.Events[0]
		mark, said := m.eventWords(0)
		if ref := m.itemRefs()[e.Item]; ref != "" {
			said = ref + " " + said
		}
		right = []seg{mark, t.second(" " + said), t.dim("  " + formatAge(m.now().Sub(e.Time)) + " ago ")}
	}
	if r := segsWidth(right); r > 0 && segsWidth(left)+3+r <= g.w {
		g.put(g.w-r, y, "", right...)
	}
	g.put(0, y, "", t.cutSegs(left, g.w)...)
}

// footLight is a row of cells with a light that goes to and fro while there is work.
func (m Model) footLight(busy bool) []seg {
	t := m.theme
	full, small := "\u25a0", "\u00b7" // ■ ·
	if t.Glyphs.Name == "plain" {
		full, small = "#", "."
	}
	out := slices.Repeat([]seg{t.dim(small)}, footScan)
	if !busy {
		return out
	}
	at, back := 0, false
	if m.moving() {
		at = m.beat(frameWork) % (2 * (footScan - 1))
		if back = at >= footScan; back {
			at = 2*(footScan-1) - at
		}
	}
	for i := range 3 { // the light, and what trails behind it
		j := at - i
		if back {
			j = at + i
		}
		if j < 0 || j >= footScan {
			continue
		}
		if out[j] = t.blue(full); i > 0 {
			out[j] = t.blue("\u25aa") // ▪
			if t.Glyphs.Name == "plain" {
				out[j] = t.blue("=")
			}
		}
	}
	return out
}
