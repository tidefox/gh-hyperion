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
	zoomLines mapZoom = iota - 2 // one line an item
	zoomSmall                    // the cards without their empty lines
	zoomCards                    // the level the map opens on
	zoomLarge                    // the cards with their latest steps
	zoomClose
)

const mapMinLine = 13 // the narrowest a column is at one line an item: all five fit 80 columns

const (
	mapLargeCard = 48 // the width of a card with its steps
	mapLargeHas  = 3  // how many of them it has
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
	g.put(c.x+1, c.y, on, t.cutSegs([]seg{mark.strong(), t.text(" "), t.second(cardNumber(c.it)).strong(), t.text(" "),
		t.bold(shortTitle(clean(c.it.Title)))}, c.w-2)...)
}

// mapRow is one line of a card close up.
type mapRow struct{ left, right []seg }

// closeRows is what a card says close up, in w cells of it: the whole title, and of one in a lane the
// latest steps.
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
		say(m.cardNow(it, col, room-2, 1), 1)
	default:
		say(m.cardNow(it, col, room-2, 2), 2)
		if steps := m.stepsOf(it); len(steps) > 0 {
			add()
			for _, s := range steps[max(0, len(steps)-mapLargeHas):] {
				r := mapRow{left: []seg{indent, t.stepMarkOf(s), t.text(" "), t.stepTitle(s, t.second(clean(s.title)))}}
				if s.note != "" {
					r.left = append(append(r.left, t.text("  ")), t.stepNote(s, t.dim)...)
				}
				if took := m.stepTime(s); took != "" {
					r.right = []seg{t.dim(took)}
				}
				out = append(out, r)
			}
			add()
		}
		if left, right := m.crewOf(it).ends(t, room-2); left != nil || right != nil {
			out = append(out, mapRow{append([]seg{indent}, left...), right})
		}
		out = append(out, m.cardFoot(it, room))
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
	sel, asks := c.it.ID == m.chart.sel, m.needOf(c.it) == needBlocked
	now := workNone
	if m.moving() {
		now = m.workOn(c.it)
	}
	name := m.trackName(c, max(mapStep, min(m.mainWidth()-2, c.w)))
	g.put(max(c.x, min(1-g.dx, c.x+c.w-segsWidth(name))), c.y, "", name...)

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
			for j := range mapStepGap {
				cell := t.green(marks.passed)
				if j == mapStepGap-1 {
					cell.s = marks.next
				}
				if now == workLane {
					cell = m.lit(cell, x-mapStepGap+j, c.x, c.x+c.w)
				}
				g.put(x-mapStepGap+j, c.y+1+pad, "", cell)
			}
		}
		stepMark, title, note := t.stepMarkOf(s), t.stepTitle(s, t.bold(s.title)), t.stepNote(s, t.second)
		if last && s.state == stepRuns && now != workNone {
			stepMark = m.spinner(c.it)
			if now == workCI {
				stepMark = m.ciOf(c.it).mark(m)
			}
		}
		if s.state == stepBroke {
			note = []seg{t.red(s.note)}
		}
		if i == 0 && len(c.steps) == mapSteps && s.took == 0 && s.note == "enter shows them" {
			stepMark, title = t.dim(t.Glyphs.Ellipsis), t.second(s.title)
		}
		g.put(x+1, c.y+1+pad, on, t.cutSegs([]seg{stepMark.strong(), t.text(" "), title}, mapStep-2)...)
		took := t.dim(m.stepTime(s))
		if took.s != "" {
			g.put(x+mapStep-1-took.width(), c.y+2+pad, on, took)
		}
		g.put(x+3, c.y+2+pad, on, t.cutSegs(note, mapStep-4-took.width()-min(1, took.width()))...)
		if share, ok := m.footBar(c.it); ok && last && s.state != stepAsks && pad > 0 {
			m.drawScan(g, c.it, share, x+1, c.y+c.h-1, mapStep-1, on)
		}
	}
}

// zoomMap goes a level nearer or further out, where there is one, and keeps the selected card on
// screen: in its place, on a map that was moved by hand.
func (m *Model) zoomMap(in bool) {
	x, y, x0, y0 := m.mainWidth()/2, m.mapRows()/2, m.chart.x, m.chart.y
	if c, ok := m.mapLaid(m.mainWidth()).find(m.chart.sel); ok {
		cx, cw := c.focus()
		x, y = cx+cw/2-m.chart.x, c.y+c.h/2-m.chart.y
	}
	m.zoomAt(in, x, y)
	if !m.chart.free {
		m.chart.x, m.chart.y = x0, y0
	}
	m.reveal()
}

// wheelMap zooms on what is under the pointer, which stays there. The turns of the wheel that come
// at once are one.
func (m *Model) wheelMap(in bool, x, y int) {
	now := m.now()
	if mo := &m.chart.motion; mo.on {
		if now.Sub(mo.zoomed) < zoomEvery {
			return
		}
		mo.zoomed = now
	}
	if m.zoomAt(in, x, y) {
		m.panMap(m.chart.x, m.chart.y)
	}
}

// zoomAt changes the level so that what of the map is at x, y of the screen is still there: of the
// card nearest to it, the same part. It is false when there is no other level.
func (m *Model) zoomAt(in bool, x, y int) bool {
	d := mapZoom(-1)
	if in {
		d = 1
	}
	to := m.chart.zoom + d
	if to == zoomSmall && !m.roomy() { // on a short screen the cards are small already
		to += d
	}
	if to < zoomLines || to > zoomClose {
		return false
	}
	at := func() (int, int) { return x + m.chart.x, y + m.chart.y }
	px, py := at()
	best, near := -1, mapCard{}
	for _, c := range m.mapLaid(m.mainWidth()).cards {
		cx, cw := c.focus()
		off := func(p, from, n int) int { return max(from-p, p-(from+n-1), 0) }
		if far := off(px, cx, cw) + 2*off(py, c.y, c.h); best < 0 || far < best {
			best, near = far, c
		}
	}
	m.chart.zoom = to
	if now, ok := m.mapLaid(m.mainWidth()).find(near.it.ID); ok {
		// Where p is on n cells from from, on n2 cells from from2.
		same := func(p, from, n, from2, n2 int) int {
			on := max(0, min(p-from, n-1))
			return from2 + on*n2/max(1, n) + p - from - on
		}
		ox, ow := near.focus()
		nx, nw := now.focus()
		m.chart.x, m.chart.y = same(px, ox, ow, nx, nw)-x, same(py, near.y, near.h, now.y, now.h)-y
	}
	return true
}
