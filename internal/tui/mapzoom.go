package tui

import (
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The map's other levels (docs/ui-design.md, "Map"). Further out every item is one line, so that
// a full board fits on a screen. Closer, larger cards say how each lane is getting on: a card is
// as high as what it says, so the tracks are not evenly apart.

// mapZoom is how near the map is looked at.
type mapZoom int

const (
	zoomLines mapZoom = iota - 1 // one line an item
	zoomCards                    // the level the map opens on
	zoomClose
)

const mapMinLine = 13 // the narrowest a column is at one line an item: all five fit 80 columns

const (
	mapCloseCard = 44 // the narrowest a card is drawn close up, where the screen has the room
	mapCloseMax  = 56
	mapCloseDone = 36 // the width of a merged item's card
	mapActs      = 3  // the acts and words a lane's card ends with
	mapAskLines  = 6  // the most lines of a question on a card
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

// mapCloseWidths is the width of a card and of a merged one on a map of w cells.
func mapCloseWidths(w int) (card, done int) {
	most := max(mapMinCard, w-2)
	return min(max(mapCloseCard, min(w/2-7, mapCloseMax)), most), min(mapCloseDone, most)
}

// closeRows is what the card of it says close up, in w cells of card.
func (m Model) closeRows(it view.Item, col, w int) []mapRow {
	t, f := m.theme, m.facts[it.ID]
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
		say(m.doing(it, true), mapAskLines)
		return out
	case mapMerged:
		say(t.second(formatAge(m.now().Sub(it.DoneAt))+" ago"), 1)
		return out
	}

	if f.pathKnown {
		line, used := []seg{indent}, 0
		for _, s := range m.pathSteps(it, f.step, f.failed) {
			n := segsWidth(s)
			if used > 0 && used+2+n > room-2 {
				add(line...)
				line, used = []seg{indent}, 0
			}
			if used > 0 {
				line, used = append(line, indent), used+2
			}
			line, used = append(line, s...), used+n
		}
		add(line...)
	} else {
		add(indent, t.dim("its step is not known"))
	}
	if len(it.Checks) > 0 {
		add(indent, t.second(checksMet(it.Checks)+" checks met"))
	}

	switch {
	case it.Status == view.GroupNeedsYou:
		say(t.orange(m.doing(it, false).s), mapAskLines)
	default:
		acts := f.acts
		if len(acts) == 0 && f.latest != "" { // a lane with no stream, or one that cannot be read
			acts = []string{f.latest}
		}
		for _, s := range acts {
			say(t.second(s), 1)
		}
	}

	spent, id := t.dim(m.mapSpent(it)), "  "+cardNumber(it)
	if lane := id + "  lane " + clean(it.Lane); it.Lane != "" && cells.StringWidth(lane)+spent.width() < room {
		id = lane
	}
	out = append(out, mapRow{[]seg{t.dim(id)}, []seg{spent}})
	return out
}

// lastActs is the latest things a lane did or said, the oldest first, each on one line.
func lastActs(blocks []LaneBlock, j rowJob) []string {
	var out []string
	for i := len(blocks) - 1; i >= 0 && len(out) < mapActs; i-- {
		if s := actWords(blocks[i], j); s != "" {
			out = append(out, s)
		}
	}
	slices.Reverse(out)
	return out
}

// actWords is one block as a card says it, "" for one that is neither an act nor words.
func actWords(b LaneBlock, j rowJob) string {
	switch b.Kind {
	case BlockText:
		return proseLine(b.Text)
	case BlockEvent:
		return oneLineText(blockLines(b)[0])
	case BlockTool:
		switch {
		case b.hook || b.Tool == "Bash" && view.RunsVerify(b.Text, j.verify):
			if b.Status == ToolRunning {
				return verifyingNow
			}
			return "Ran the full verify"
		case b.desc != "":
			return oneLineText(b.desc)
		case b.Tool == "Bash":
			return oneLineText(b.Text)
		}
		text := b.Text
		if j.worktree != "" {
			text = strings.TrimPrefix(text, j.worktree+"/")
		}
		return oneLineText(b.Tool + " " + text)
	}
	return ""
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
