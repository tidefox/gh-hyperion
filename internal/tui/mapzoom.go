package tui

import (
	"fmt"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The map's other levels (docs/ui-design.md, "Map"). Further out every item is one line, so that
// a full board fits on a screen. Closer, each lane's track opens into the steps it took.

// mapZoom is how near the map is looked at.
type mapZoom int

const (
	zoomLines mapZoom = iota - 1 // one line an item
	zoomCards                    // the level the map opens on
	zoomClose
)

const mapMinLine = 13 // the narrowest a column is at one line an item: all five fit 80 columns

const (
	mapCloseCard = 30 // the width of a queued item's card and a merged one's close up
	mapStep      = 25 // the width of a step
	mapStepGap   = 3  // the line between two
	mapSteps     = 8  // the most steps on a track
)

// mapLineWidth is the width of a column at one line an item, on a map of w cells: a fifth of
// what the margins, the gaps and the base branch's line leave.
func mapLineWidth(w int) int { return max(mapMinLine, min((w-13)/5, mapMaxCard)) }

// drawMapLine draws an item as its one line: its mark, its number and its title.
func (m Model) drawMapLine(g *grid, c mapCard, on Colour, edge seg) {
	t := m.theme
	mark, _ := m.cardMarks(c.it, c.col)
	g.put(c.x, c.y, on, edge, t.text(strings.Repeat(" ", c.w-1)))
	g.put(c.x+1, c.y, on, t.cutSegs([]seg{mark.strong(), t.text(" "), t.dim(cardNumber(c.it)), t.text(" "),
		t.bold(shortTitle(clean(c.it.Title)))}, c.w-2)...)
}

// mapRow is one line of a card close up.
type mapRow struct{ left, right []seg }

// closeRows is what the card of a queued or a merged item says close up, in w cells of card.
func (m Model) closeRows(it view.Item, col, w int) []mapRow {
	t := m.theme
	room := w - 3
	mark, news := m.cardMarks(it, col)

	var out []mapRow
	add := func(left ...seg) { out = append(out, mapRow{left: left}) }
	indent := t.text("  ")
	for i, s := range wrapText(clean(it.Title), max(1, room-2-news.width())) {
		if i == 0 {
			out = append(out, mapRow{[]seg{mark.strong(), t.text(" "), t.bold(s)}, []seg{news}})
		} else {
			add(indent, t.bold(s))
		}
	}
	say := func(s seg, most int) {
		for _, l := range cutLines(s.s, max(1, room-2), most, t.Glyphs.Ellipsis) {
			s.s = l
			add(indent, s)
		}
	}
	switch col {
	case mapQueue:
		say(m.doing(it, true), 2)
	case mapMerged:
		say(t.second(formatAge(m.now().Sub(it.DoneAt))+" ago"), 1)
	}
	return out
}

// trackSteps is the steps drawn on an item's track: the latest, after one that says how many came
// before them.
func (m Model) trackSteps(it view.Item) []laneStep {
	all := m.stepsOf(it)
	if len(all) == 0 {
		return []laneStep{{state: stepRuns, title: "Just started", note: m.facts[it.ID].latest}}
	}
	if n := len(all) - mapSteps + 1; n > 1 {
		return append([]laneStep{{title: fmt.Sprintf("%d earlier steps", n), note: "enter shows them"}}, all[n:]...)
	}
	return all
}

// drawTrack draws a lane's name and its steps, joined by the line of its track. The name stays on
// screen as the steps scroll under it.
func (m Model) drawTrack(g *grid, c mapCard, pad int) {
	t, marks := m.theme, m.theme.Glyphs.mapLines()
	sel, asks := c.it.ID == m.chart.sel, c.it.Status == view.GroupNeedsYou
	name := m.trackName(c, max(mapStep, min(m.mainWidth()-2, c.w)))
	g.put(max(c.x, min(m.chart.x+1, c.x+c.w-segsWidth(name))), c.y, "", name...)

	for i, s := range c.steps {
		x, last := c.x+i*(mapStep+mapStepGap), i == len(c.steps)-1
		on := t.Colours.Raised
		switch {
		case sel:
			on = t.Colours.Selected
		case last && asks:
			on = t.Colours.NeedsYouSurface
		}
		edge := t.text(" ")
		if sel && last {
			edge = t.blue(t.Glyphs.Cursor).strong()
		}
		for y := 1; y < c.h; y++ {
			g.put(x, c.y+y, on, edge, t.text(strings.Repeat(" ", mapStep-1)))
		}
		if i > 0 {
			g.put(x-mapStepGap, c.y+1+pad, "", t.green(strings.Repeat(marks.passed, mapStepGap-1)+marks.next))
		}
		stepMark, title, note := t.stepMarkOf(s), t.bold(s.title), t.second(s.note)
		if s.state == stepBroke {
			note = t.red(s.note)
		}
		if i == 0 && len(c.steps) == mapSteps && s.took == 0 && s.note == "enter shows them" {
			stepMark, title = t.dim(t.Glyphs.Ellipsis), t.second(s.title)
		}
		g.put(x+1, c.y+1+pad, on, t.cutSegs([]seg{stepMark.strong(), t.text(" "), title}, mapStep-2)...)
		took := t.dim(m.stepTime(s))
		if took.s != "" {
			g.put(x+mapStep-1-took.width(), c.y+2+pad, on, took)
		}
		g.put(x+3, c.y+2+pad, on, t.cutSegs([]seg{note}, mapStep-4-took.width()-min(1, took.width()))...)
	}
}

// zoomMap goes a level nearer or further out, where there is one, and keeps the selected card on
// screen.
func (m *Model) zoomMap(in bool) {
	d := mapZoom(-1)
	if in {
		d = 1
	}
	m.chart.zoom = max(zoomLines, min(m.chart.zoom+d, zoomClose))
	m.reveal()
}
