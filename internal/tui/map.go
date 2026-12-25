package tui

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The map (docs/ui-design.md, "Map"): the whole factory on one screen, and the view the UI opens
// on. Every item in a lane has a track of its own, from the queue to the base branch, and its card
// stands on it where the lane is on its way there. The Ready items queue on the left and what was
// merged today is on the right. What does not fit is scrolled to as the selection moves.

// The map's columns, left to right.
const (
	mapQueue = iota
	mapBuilding
	mapChecks
	mapYou
	mapMerged
)

const (
	mapHead     = 3  // the lines above the cards: an empty one, the columns' names, an empty one
	mapMinCard  = 22 // the narrowest a card is drawn
	mapGoodCard = 28 // from here on width goes to the track first
	mapMaxCard  = 36
	mapCrewed   = 5  // the lines of text of a lane's card with one for who works on it
	mapDone     = 17 // the width of a merged item's card, at least
	mapGap      = 4  // between the queue and what is being built, at least
	mapMaxGap   = 10
)

// mapState is the map's part of the Model. on says it is the home view, in front when neither the
// board nor the Telemetry view is; the lane list is home otherwise.
type mapState struct {
	on   bool
	zoom mapZoom // how near the cards are drawn (mapzoom.go)
	sel  string  // the selected item
	x, y int     // the first cell of the map on screen
	free bool    // it was moved by hand, and may stand past the map's edges (mapmove.go)
	hold mapHeld // ...and stays there
	drag mapDrag

	motion mapMotion // mapmotion.go
}

// onMap says whether the map is the view in front, or under a conversation entered on it. The
// conductor's conversation has the lane list beside it, not the map.
func (m Model) onMap() bool {
	return m.chart.on && !m.board && !m.trends.open && !m.set.open && !m.talk.focus
}

// homeName names the view that the board and the Telemetry view go back to.
func (m Model) homeName() string {
	if m.chart.on {
		return "map"
	}
	return "lanes"
}

// mapCard is an item's place on the map, in the map's own cells.
type mapCard struct {
	it         view.Item
	col        int
	x, y, w, h int
	rows       []mapRow   // its text close up; nil further out
	steps      []laneStep // of a lane close up: its track
	between    bool       // on its way from one level to another (mapmotion.go)
	broke      bool       // its lane's step failed
	rams       bool       // it flies into the pile of what was merged (mapspace.go)
}

// mapLayout is where everything on the map is.
type mapLayout struct {
	cols  [mapMerged + 1]int // each column's first cell
	queue int                // the width of the queue's cards
	trunk int                // the base branch's line
	w, h  int
	cards []mapCard
	pad   int // the empty lines over and under a card's text
}

// mapColumn is the column a lane's card stands in: where the lane is on its path, or Needs you
// when the next step is the operator's.
func (m Model) mapColumn(it view.Item) int {
	f := m.facts[it.ID]
	switch {
	case it.Status == view.GroupNeedsYou, f.pathKnown && f.step >= stepApproval, m.needOf(it) != needNone:
		return mapYou
	case f.pathKnown && f.step >= stepVerify, !f.pathKnown && it.Status == statusInReview:
		return mapChecks
	}
	return mapBuilding
}

// mapLanes is the items that have a track, in an order that does not change as they move along
// it: by lane, those without one after them, the first claimed first.
func (m Model) mapLanes() []view.Item {
	var out []view.Item
	for _, name := range []string{view.GroupNeedsYou, view.GroupWorking, view.GroupInReview} {
		g, _ := m.v.Group(name)
		out = append(out, g.Items...)
	}
	slot := func(it view.Item) int {
		if n, err := strconv.Atoi(it.Lane); err == nil {
			return n
		}
		return 1 << 30
	}
	claimed := func(it view.Item) int64 {
		if it.Telemetry == nil || it.Telemetry.Claimed.IsZero() {
			return 1 << 62
		}
		return it.Telemetry.Claimed.Unix()
	}
	slices.SortStableFunc(out, func(a, b view.Item) int {
		return cmp.Or(cmp.Compare(slot(a), slot(b)), cmp.Compare(claimed(a), claimed(b)), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// mapMergedToday is what was closed today, the latest first.
func (m Model) mapMergedToday() []view.Item {
	for _, c := range m.allColumns() {
		if c.status == statusDone {
			out := slices.Clone(c.items)
			slices.SortStableFunc(out, func(a, b view.Item) int { return b.DoneAt.Compare(a.DoneAt) })
			return out
		}
	}
	return nil
}

// mapLaid lays the map out for w cells. The columns share the width, and keep a least one: on a
// narrower screen the map is wider than it.
func (m Model) mapLaid(w int) mapLayout {
	// Before Building there is room for the lines of what waits on what, and once the cards are wide
	// enough to read, for the engines.
	free := w - mapDone - 13
	card := max(mapMinCard, min((free-max(0, min(free-4*mapGoodCard, mapMaxGap-mapGap)))/4, mapMaxCard))
	gap := mapGap
	if m.chart.zoom == zoomSmall || m.chart.zoom == zoomCards {
		gap += max(0, min(free-4*card, mapMaxGap-mapGap))
	}
	least := mapDone
	switch m.chart.zoom {
	case zoomLines:
		card = mapLineWidth(w)
		least = card
	case zoomLarge:
		card = min(mapLargeCard, max(mapMinCard, w-2))
		least = card
	case zoomClose:
		card = min(mapCloseCard, max(mapMinCard, w-2))
	}
	var l mapLayout
	l.queue = card
	l.cols[mapQueue] = 1
	l.cols[mapBuilding] = l.cols[mapQueue] + card + gap
	l.cols[mapChecks] = l.cols[mapBuilding] + card + 2
	l.cols[mapYou] = l.cols[mapChecks] + card + 2
	l.trunk = l.cols[mapYou] + card + 1
	l.cols[mapMerged] = l.trunk + 2
	done := max(least, min(w-l.cols[mapMerged]-1, mapMaxCard))
	if m.chart.zoom == zoomSmall {
		done = card
	}
	lanes := m.mapLanes()
	tracks := map[string][]laneStep{}
	if m.chart.zoom == zoomClose { // one column of tracks, as wide as the longest
		done, l.trunk = card, l.cols[mapBuilding]+mapStep+mapStepGap
		for _, it := range lanes {
			tracks[it.ID] = m.trackSteps(it)
			l.trunk = max(l.trunk, l.cols[mapBuilding]+len(tracks[it.ID])*(mapStep+mapStepGap))
		}
		l.cols[mapChecks], l.cols[mapYou] = l.cols[mapBuilding], l.cols[mapBuilding]
		l.cols[mapMerged] = l.trunk + 2
	}
	l.w = l.cols[mapMerged] + done + 1

	// On a tall screen a card has a line more, for a long title, and empty ones around its text.
	pitch, more := 7, 1
	l.pad = 1
	if !m.roomy() || m.chart.zoom == zoomSmall {
		pitch, more, l.pad = 4, 0, 0
	}
	// Where all the lanes still fit, their cards have a line more, for who works on them.
	lanePitch, crewed := pitch, 0
	if l.pad > 0 && m.chart.zoom == zoomCards && len(lanes)*(pitch+1)-1 <= m.mapRows() {
		lanePitch, crewed = pitch+1, 1
	}
	// Close up, a card is as high as its text, and stands under the one before it in its stack:
	// the tracks', the queue's or the merged items'.
	var below [3]int
	add := func(it view.Item, col, stack, row, h int) {
		c := mapCard{it: it, col: col, x: l.cols[col], y: row * pitch, w: card, h: h}
		if col == mapMerged {
			c.w = done
		}
		if stack == 0 {
			c.y = row * lanePitch
			c.broke = m.facts[it.ID].pathKnown && m.facts[it.ID].failed
		}
		switch m.chart.zoom {
		case zoomLines: // no empty line between one item and the next
			c.y, c.h = row, 1
		case zoomLarge:
			c.rows = m.closeRows(it, col, c.w)
			c.y, c.h = below[stack], len(c.rows)+2*l.pad
			below[stack] += c.h + 1 + l.pad
		case zoomClose:
			if c.steps = tracks[it.ID]; c.steps != nil {
				c.w, c.h = len(c.steps)*(mapStep+mapStepGap)-mapStepGap, 3+2*l.pad
				c.x = l.trunk - mapStepGap - c.w // what each lane does now is in one column
				c.y = below[stack]
				below[stack] += c.h + 1 + l.pad
				break
			}
			c.rows = m.closeRows(it, col, c.w)
			c.y, c.h = below[stack], len(c.rows)+2*l.pad
			below[stack] += c.h + 1
		}
		l.cards = append(l.cards, c)
		l.h = max(l.h, c.y+c.h)
	}
	if m.chart.zoom == zoomLines {
		l.pad = 0
	}
	for i, it := range lanes {
		add(it, m.mapColumn(it), 0, i, 3+more+crewed+2*l.pad)
	}
	ready, _ := m.v.Group(view.GroupReady)
	for i, it := range ready.Items {
		add(it, mapQueue, 1, i, 2+more+2*l.pad)
	}
	for i, it := range m.mapMergedToday() {
		add(it, mapMerged, 2, i, 2+more+2*l.pad)
	}
	return l
}

// cardMarks is the mark of a card's state, and what says that its lane has news.
func (m Model) cardMarks(it view.Item, col int) (mark, news seg) {
	t, f := m.theme, m.facts[it.ID]
	switch col {
	case mapQueue:
		return t.dim(t.Glyphs.Open), news
	case mapMerged:
		return t.green(t.Glyphs.cell(t.Glyphs.Pass)), news
	}
	mark = m.stateMark(it)
	if it.Status != view.GroupNeedsYou && f.pathKnown && f.failed {
		mark = t.red(t.Glyphs.cell(t.Glyphs.Fail))
	}
	if n := m.needOf(it); n != needNone {
		mark = t.needMark(n)
	} else if c := m.ciOf(it); c.alone(m, it) {
		mark = c.mark(m)
	} else if m.moving() && m.workOn(it) != workNone {
		mark = m.spinner(it)
	}
	if f.news.After(m.seen.at[it.ID]) {
		news = t.green("new")
	}
	return mark, news
}

// line is the line of the map its track runs on: under the lane's name where that stands over it.
func (c mapCard) line(pad int) int {
	if c.steps != nil {
		return c.y + 1 + pad
	}
	return c.y + pad
}

// focus is the part of the card that is to be on screen: of a track, its latest step.
func (c mapCard) focus() (x, w int) {
	if c.steps != nil {
		return c.x + c.w - mapStep, mapStep
	}
	return c.x, c.w
}

// middle is where the card stands to one that looks for the nearest.
func (c mapCard) middle() int {
	if c.steps != nil {
		return c.x + c.w - mapStep/2
	}
	return c.x + c.w/2
}

func (l mapLayout) find(id string) (mapCard, bool) {
	i := slices.IndexFunc(l.cards, func(c mapCard) bool { return c.it.ID == id })
	if i < 0 {
		return mapCard{}, false
	}
	return l.cards[i], true
}

// settleMap keeps the selection on an item that is on the map: with none, the first that needs the
// operator, else a running lane, else what is next, else what was merged last.
func (m *Model) settleMap() {
	l := m.mapLaid(m.mainWidth())
	if _, ok := l.find(m.chart.sel); ok {
		return
	}
	m.chart.sel = ""
	best := 0
	for _, c := range l.cards {
		rank := 1
		switch {
		case c.it.Status == view.GroupNeedsYou:
			rank = 4
		case c.col != mapQueue && c.col != mapMerged:
			rank = 3
		case c.col == mapQueue:
			rank = 2
		}
		if rank > best {
			best, m.chart.sel = rank, c.it.ID
		}
	}
}

// revealMap scrolls the map so that the selected card is on screen, no further than it goes until it
// is moved by hand.
func (m *Model) revealMap() {
	w, h := m.mainWidth(), m.mapRows()
	l := m.mapLaid(w)
	if c, ok := l.find(m.chart.sel); ok && !m.chart.held() {
		x, cw := c.focus()
		m.chart.x = min(max(m.chart.x, x+cw+1-w), max(0, x-1))
		m.chart.y = min(max(m.chart.y, c.y+c.h-h), c.y)
	}
	if m.chart.free {
		m.chart.x, m.chart.y = l.within(m.chart.x, m.chart.y, w, h)
		return
	}
	m.chart.x = max(0, min(m.chart.x, l.w-w))
	m.chart.y = max(0, min(m.chart.y, l.h-h))
}

// openMap puts the map in front, on the item that was selected.
func (m *Model) openMap() {
	it, ok := m.Selected()
	m.pane, m.detail, m.trends.open, m.board, m.set.open = streamPane{}, false, false, false, false
	m.leaveTalk()
	m.chart.on = true
	if ok {
		m.chart.sel = it.ID
	}
	m.settleMap()
	m.reveal()
}

// closeMap puts the lane list in front, on the item that was selected if it is listed there.
func (m *Model) closeMap() {
	it, ok := m.Selected()
	m.pane, m.detail, m.trends.open, m.board, m.set.open = streamPane{}, false, false, false, false
	m.leaveTalk()
	m.chart.on = false
	if i := slices.IndexFunc(m.rows, func(r row) bool { return m.keyOf(r) == "i:"+it.ID }); ok && i >= 0 {
		m.cursor = i
	}
	m.reveal()
}

// moveMap selects the nearest card in a direction: along the track for left and right, across the
// tracks for up and down.
func (m *Model) moveMap(dx, dy int) {
	l := m.mapLaid(m.mainWidth())
	from, ok := l.find(m.chart.sel)
	if !ok {
		m.settleMap()
		m.reveal()
		return
	}
	abs := func(n int) int { return max(n, -n) }
	best := -1
	for _, c := range l.cards {
		// A line is about two cells high.
		x, y := c.middle()-from.middle(), 2*(c.y-from.y)
		if x*dx < 0 || y*dy < 0 || dx != 0 && (c.col == from.col || x == 0) || dy != 0 && y == 0 {
			continue
		}
		far := abs(x) + 2*abs(y)
		if dy != 0 {
			far = abs(y) + 2*abs(x)
		}
		if best < 0 || far < best {
			best, m.chart.sel = far, c.it.ID
		}
	}
	m.reveal()
}

type mapView struct{}

func (mapView) own(Model) []binding { return nil }

func (mapView) does(m Model, a action) string {
	switch a {
	case actMove, actSide:
		if m.chart.sel != "" {
			return "choose"
		}
	case actPage:
		if m.SidebarVisible() {
			return "scroll the panel"
		}
	case actPan:
		return "move the map"
	case actFit:
		if m.overflows() || m.chart.x != 0 || m.chart.y != 0 {
			return "fit"
		}
	case actZoomIn:
		if m.chart.zoom < zoomClose {
			return "zoom in"
		}
	case actZoomOut:
		if m.chart.zoom > zoomLines {
			return "zoom out"
		}
	case actOpen:
		it, ok := m.Selected()
		switch {
		case !ok:
		case m.opens(it) != "":
			return m.opens(it)
		case !m.SidebarVisible():
			return "facts"
		}
	}
	return ""
}

func (mapView) hinted(m Model) []named {
	out := []named{{act: actMove, key: m.theme.Glyphs.MoveAll}, {act: actOpen, what: "open"}, {act: actBack},
		{act: actNext}, {act: actZoomIn}, {act: actZoomOut}, {act: actCommands}, {act: actFit}, {act: actMap}, {act: actBoard}, {act: actForeman}, {act: actConductor}, {act: actHelp}}
	// Where both zooms do something, going further out gives way to the commands on a narrow line.
	if m.chart.zoom > zoomLines && m.chart.zoom < zoomClose {
		out[5], out[6] = out[6], out[5]
	}
	if m.w < threeFrom {
		out = slices.Insert(out, 4, named{act: actTelemetry})
	}
	return out
}

func (mapView) run(m *Model, a action, key string) tea.Cmd {
	d := 1
	if back1(key) {
		d = -1
	}
	switch a {
	case actMove:
		m.moveMap(0, d)
	case actSide:
		m.moveMap(d, 0)
	case actPage:
		// The last line says there is more, so a page is one less than the panel's.
		m.scrollPanel(d * max(1, m.listHeight()-1))
	case actOpen:
		return m.openMapped()
	case actPan:
		m.panKey(key)
	case actFit:
		m.fitMap()
	case actZoomIn, actZoomOut:
		m.zoomMap(a == actZoomIn)
	}
	return nil
}

// openMapped opens the selected item: its card or its conversation, else its facts.
func (m *Model) openMapped() tea.Cmd {
	if m.openChoice() {
		return nil
	}
	if cmd, ok := m.openStream(); ok {
		return cmd
	}
	m.showTelemetry()
	m.reveal()
	return nil
}

// mouse selects the card clicked, and opens it when a second click on it is let go; between the two
// the map is dragged (dragMap). The wheel zooms on what is under the pointer, and a wheel that goes
// sideways moves the map. The small map takes the screen to where it is pressed.
func (mapView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	at := msg.Mouse()
	line := at.Y - bodyTop - mapHead
	switch at.Button {
	case tea.MouseWheelUp, tea.MouseWheelDown:
		m.wheelMap(at.Button == tea.MouseWheelUp, at.X, line)
	case tea.MouseWheelLeft:
		m.panMap(m.chart.x-panX, m.chart.y)
	case tea.MouseWheelRight:
		m.panMap(m.chart.x+panX, m.chart.y)
	case tea.MouseLeft:
		if line >= m.mapRows() && at.Y == bodyTop+m.listHeight()-1 {
			m.fm = foremanPanel{open: true}
			return nil
		}
		if line < 0 || line >= m.mapRows() {
			return nil
		}
		l := m.mapLaid(m.mainWidth())
		x, y := at.X+m.chart.x, line+m.chart.y
		m.chart.drag = mapDrag{on: true, x: at.X, y: at.Y, mapX: m.chart.x, mapY: m.chart.y}
		if o, ok := m.overviewOf(l); ok && o.holds(at.X, line) {
			m.chart.drag.small = true
			m.overviewTo(o, at.X, line)
			return nil
		}
		for _, c := range l.cards {
			if x < c.x || x >= c.x+c.w || y < c.y || y >= c.y+c.h {
				continue
			}
			if m.chart.sel == c.it.ID {
				m.chart.drag.open = true
				return nil
			}
			m.chart.sel = c.it.ID
			m.chart.hold = mapHeld{true, m.chart.sel, m.chart.zoom} // it is under the pointer
			return nil
		}
	}
	return nil
}

// mapLines are the marks the tracks are drawn with.
type mapLines struct{ next, passed, ahead, trunk, join, wait, waitDown, down, turnDown, turnUp, enter, straight string }

func (g Glyphs) mapLines() mapLines {
	if g.Name == "plain" {
		return mapLines{">", "=", "-", "|", "|", ".", "+", ":", "+", "+", "+", "."}
	}
	return mapLines{
		next:   "\u25b8",                                                   // ▸
		passed: "\u2501", ahead: "\u2500", trunk: "\u2503", join: "\u252b", // ━ ─ ┃ ┫
		wait: "\u2504", down: "\u2506", // ┄ ┆
		turnDown: "\u256e", turnUp: "\u256f", // ╮ ╯
		enter: "\u2570", waitDown: "\u256d", straight: "\u2504", // ╰ ╭ ┄
	}
}

func (mapView) lines(m Model, w int) []string {
	t, h, s := m.theme, m.listHeight(), m.sceneShown()
	l, g := s.l, newGrid(w, h, m.theme.Colours.Background)
	marks := t.Glyphs.mapLines()
	g.dx, g.dy, g.top, g.end = -s.x, mapHead-s.y, mapHead, min(h, mapHead+m.mapRows())

	moving := m.moving()
	if moving {
		g.dots(t, m.spaceNow(s, m.mapRows()).dot)
		m.drawComet(g, s.x, s.y)
	} else {
		g.dots(t, space{t: t}.dot)
	}
	for y := s.y; y < s.y+h; y++ {
		g.put(l.trunk, y, "", t.green(marks.trunk))
	}
	for _, c := range l.cards {
		if c.col == mapQueue || c.col == mapMerged {
			continue
		}
		from, y := l.cols[mapQueue]+l.queue+2, c.line(l.pad)
		now := workNone
		if moving {
			now = m.workOn(c.it)
		}
		m.drawLine(g, from, y, c.x-from, t.green(marks.passed), now == workLane)
		m.drawLine(g, c.x+c.w, y, l.trunk-c.x-c.w, t.border(marks.ahead), now == workCI)
		if _, lit := m.chart.motion.lit[c.it.ID]; now == workLane || lit && moving {
			m.drawEngine(g, c, from, y)
			g.put(c.x+c.w, y, "", t.blue(marks.next).strong())
		}
		g.put(l.trunk, y, "", t.green(marks.join))
	}
	m.drawWaits(g, l, marks)
	for _, c := range l.cards {
		if c.steps != nil {
			m.drawTrack(g, c, l.pad)
			continue
		}
		if !c.rams {
			m.drawMapCard(g, c, l.pad)
		}
	}
	for _, c := range l.cards { // over all others
		if c.rams {
			m.drawTrail(g, c)
			m.drawMapCard(g, c, l.pad)
		}
	}
	m.drawMapEmpty(g, l)
	if moving {
		m.drawCheers(g, l)
	}

	// The columns' names stay as the cards scroll under them.
	g.dy, g.top, g.end = 0, 0, h
	g.dx = 0
	g.put(0, mapHead-1, "", t.border(strings.Repeat(t.Glyphs.Line, w)))
	g.dx = -s.x
	for i, name := range []string{"Queue", "Building", "Checks", "Needs you", orElse(clean(m.v.BaseCI.Branch), "main") + " today"} {
		steps := m.chart.zoom == zoomClose && i == mapBuilding
		if m.chart.zoom == zoomClose && (i == mapChecks || i == mapYou) {
			continue
		}
		if steps {
			name = "What each lane did"
		}
		n := 0
		for _, c := range l.cards {
			if c.col == i || steps && c.steps != nil && c.col != i {
				n++
			}
		}
		head := []seg{t.head(name), t.dim("  " + strconv.Itoa(n))}
		switch blocked, review, room := 0, 0, l.queue-segsWidth(head[:1])-2; {
		case i == mapYou:
			for _, c := range l.cards {
				if c.col == mapYou {
					b, r := m.needs([]view.Item{c.it})
					blocked, review = blocked+b, review+r
				}
			}
			if counts := t.needCounts(blocked, review, room); segsWidth(counts) > room { // they say it
				head = counts
			} else if counts != nil {
				head = append([]seg{t.orange(name).strong(), t.text("  ")}, counts...)
			}
		case i == mapChecks && !steps:
			local, cloud := 0, 0
			for _, c := range l.cards {
				if c.col != mapChecks {
					continue
				}
				switch m.checkedAt(c.it) {
				case localCheck:
					local++
				case cloudCheck:
					cloud++
				}
			}
			if counts := t.checkCounts(local, cloud, room+2); n > 0 && local+cloud == n && segsWidth(counts) <= room+2 {
				head = append(head[:1], counts...)
			}
		}
		x := l.cols[i]
		if steps { // it stays as the steps scroll under it
			x = max(x, min(s.x+1, l.trunk-mapStep))
		}
		g.put(x, 1, "", head...)
	}
	g.dx = 0
	m.drawOverview(g, l, s.x, s.y)
	m.drawProblems(g, w, h-m.mapFoot())
	m.drawFoot(g)
	return g.lines(t)
}

// drawWaits joins each queued item to the tracks of the running ones it waits on.
func (m Model) drawWaits(g *grid, l mapLayout, marks mapLines) {
	t := m.theme
	for _, c := range l.cards {
		if c.col != mapQueue {
			continue
		}
		for _, d := range l.cards {
			if d.col == mapQueue || d.col == mapMerged || !slices.Contains(c.it.WaitsOn, cardNumber(d.it)) {
				continue
			}
			x, from, to := c.x+c.w, c.line(l.pad), d.line(l.pad)
			if from == to {
				g.put(x, from, "", t.blue(marks.straight+marks.straight))
				continue
			}
			first, last := marks.turnDown, marks.enter
			if to < from {
				first, last = marks.turnUp, marks.waitDown
			}
			g.put(x, from, "", t.blue(marks.wait+first))
			for y := min(from, to) + 1; y < max(from, to); y++ {
				g.put(x+1, y, "", t.blue(marks.down))
			}
			g.put(x+1, to, "", t.blue(last))
		}
	}
}

func (m Model) drawMapCard(g *grid, c mapCard, pad int) {
	t, it := m.theme, c.it
	sel := it.ID == m.chart.sel
	on := t.Colours.Raised
	switch {
	case c.rams:
		on = t.Colours.Background
	case sel:
		on = t.Colours.Selected
	case m.needOf(it) == needBlocked:
		on = t.Colours.NeedsYouSurface
	}
	edge := t.text(" ")
	if sel {
		edge = t.blue(t.Glyphs.Cursor).strong()
	}
	if m.chart.zoom == zoomLines && !c.between {
		m.drawMapLine(g, c, on, edge)
		return
	}
	for y := range c.h {
		g.put(c.x, c.y+y, on, edge, t.text(strings.Repeat(" ", c.w-1)))
	}
	if c.rams {
		m.drawHull(g, c, pad)
	}
	room := c.w - 3
	line := func(y int, left, right []seg) {
		n := room
		if r := segsWidth(right); r > 0 && n-r-1 >= 8 {
			g.put(c.x+c.w-1-r, c.y+y, on, right...)
			n -= r + 1
		}
		g.put(c.x+2, c.y+y, on, t.cutSegs(left, n)...)
	}

	if share, ok := m.footBar(it); ok && pad > 0 && !c.between && c.col != mapQueue && c.col != mapMerged {
		defer m.drawScan(g, it, share, c.x+1, c.y+c.h-1, c.w-1, on)
	}
	if c.between {
		mark, _ := m.cardMarks(it, c.col)
		line(min(pad, (c.h-1)/2), []seg{mark.strong(), t.text(" "), t.bold(shortTitle(clean(it.Title)))}, nil)
		return
	}
	if c.rows != nil {
		for i, r := range c.rows {
			line(pad+i, r.left, r.right)
		}
		return
	}

	mark, news := m.cardMarks(it, c.col)
	foot, ci := c.col != mapQueue && c.col != mapMerged, m.ciOf(it)
	also := ci.state != ciNone && !ci.alone(m, it) // CI goes on beside what the card is about

	// The title, then what goes on, each on more lines where the card has them.
	free := c.h - 2*pad - 1 // one is for the title
	if foot {
		free--
	}
	free--
	// A long title leaves a line for CI, or else for the crew. Where the card has none, CI stands
	// at the end of the line of what goes on, as its mark if there is no room for words.
	var beside []seg
	switch {
	case also && free > 0:
		free--
	case also:
		beside = []seg{ci.mark(m)}
		if s := ci.says(m, (room-2)/2, 1); s.width() <= (room-2)/2 {
			beside = []seg{s}
		}
		also = false
	case foot && c.h-2*pad >= mapCrewed:
		free--
	}
	title := cutLines(shortTitle(clean(it.Title)), room-2-news.width(), 1+free, t.Glyphs.Ellipsis)
	free -= len(title) - 1
	y := pad
	for i, s := range title {
		if i == 0 {
			line(y, []seg{mark.strong(), t.text(" "), t.bold(s)}, []seg{news})
		} else {
			line(y, []seg{t.text("  "), t.bold(s)}, nil)
		}
		y++
	}
	now := m.cardNow(it, c.col, room-2, 1+free)
	for _, s := range cutLines(now.s, room-2, 1+free, t.Glyphs.Ellipsis) {
		now.s = s
		line(y, []seg{t.text("  "), now}, beside)
		beside = nil
		y++
	}
	if also {
		line(y, []seg{t.text("  "), ci.says(m, room-2, 1)}, nil)
		y++
	}
	if foot && y < c.h-pad-1 {
		if left, right := m.crewOf(it).ends(t, room-2); left != nil || right != nil {
			line(c.h-pad-2, append([]seg{t.text("  ")}, left...), right)
		}
	}
	if foot {
		r := m.cardFoot(it, room)
		line(c.h-pad-1, r.left, r.right)
	}
}

// cardNow is what goes on for an item, or stopped it, for n lines of w cells.
func (m Model) cardNow(it view.Item, col, w, n int) seg {
	t, f := m.theme, m.facts[it.ID]
	switch col {
	case mapQueue:
		return m.doing(it, true)
	case mapMerged:
		return t.second(formatAge(m.now().Sub(it.DoneAt)) + " ago")
	}
	now := m.doing(it, false)
	need := m.needOf(it)
	if f.latest == verifyingNow && need == needNone && len(wrapText(now.s, max(1, w))) > n {
		return t.placed(localCheck, t.local(localVerify))
	}
	if p := it.PR; need == needReview && p != nil && p.PR > 0 && len(wrapText(now.s, max(1, w))) > n {
		return t.orange(fmt.Sprintf("Review PR #%d", p.PR))
	}
	if c := m.ciOf(it); need == needNone && c.alone(m, it) {
		return c.says(m, w, n)
	}
	switch {
	case need != needNone:
	case f.pathKnown && f.failed:
		now = t.red(stepNames[f.step] + " failed")
	case now.s == "" && f.pathKnown:
		now = t.second(stepNames[f.step])
	}
	return now
}

// cardFoot is a lane's number, slot, time and cost, in room cells.
func (m Model) cardFoot(it view.Item, room int) mapRow {
	t := m.theme
	spent, id := t.dim(m.mapSpent(it)), "  "+cardNumber(it)
	if lane := id + "  lane " + clean(it.Lane); it.Lane != "" && cells.StringWidth(lane)+spent.width() < room {
		id = lane
	}
	number := "  " + cardNumber(it)
	return mapRow{[]seg{t.second(number).strong(), t.dim(strings.TrimPrefix(id, number))}, []seg{spent}}
}

// titlePrefix is a conventional subject's type and scope, as "fix(ui): ".
var titlePrefix = regexp.MustCompile(`^[a-z]+(\([^()]*\))?!?: +`)

// shortTitle is a title without its type and scope, which would fill a card's line; the telemetry
// beside the map has it whole.
func shortTitle(s string) string {
	if short := titlePrefix.ReplaceAllString(s, ""); short != "" {
		return short
	}
	return s
}

// cutLines is s on at most n lines of w cells, the last cut where more is left.
func cutLines(s string, w, n int, ellipsis string) []string {
	out := wrapText(s, w)
	if len(out) <= max(1, n) {
		return out
	}
	n = max(1, n)
	rest := strings.Join(out[n-1:], " ")
	return append(out[:n-1:n-1], cells.Truncate(rest, max(1, w), ellipsis))
}

// mapSpent is how long the item's lane has run and what it has cost, as far as is known.
func (m Model) mapSpent(it view.Item) string {
	r := it.Telemetry
	if r == nil {
		return ""
	}
	var parts []string
	if !r.Claimed.IsZero() {
		parts = append(parts, formatAge(m.now().Sub(r.Claimed)))
	}
	if r.CostUSD > 0 {
		parts = append(parts, fmt.Sprintf("$%.2f", r.CostUSD))
	}
	return strings.Join(parts, "  ")
}

// drawMapEmpty says, where a part of the map has nothing on it, that it is so.
func (m Model) drawMapEmpty(g *grid, l mapLayout) {
	t := m.theme
	has := func(from, to int) bool {
		return slices.ContainsFunc(l.cards, func(c mapCard) bool { return c.col >= from && c.col <= to })
	}
	if !has(mapQueue, mapQueue) {
		g.put(l.cols[mapQueue], 1, "", t.dim("Nothing is ready"))
		if in, _ := m.v.Group(view.GroupInbox); len(in.Items) > 0 {
			g.put(l.cols[mapQueue], 2, "", t.dim(fmt.Sprintf("%d in Inbox", len(in.Items))))
		}
	}
	if !has(mapBuilding, mapYou) {
		g.put(l.cols[mapBuilding], 1, "", t.second("No lane is running"))
	}
	if !has(mapMerged, mapMerged) {
		g.put(l.cols[mapMerged], 1, "", t.dim("Nothing yet"))
	}
}

// drawProblems says at the foot of the map what of the state could not be read.
func (m Model) drawProblems(g *grid, w, h int) {
	t := m.theme
	notes := slices.Clone(m.v.Problems)
	if m.seenErr != nil {
		notes = append(notes, "cannot keep what was seen: "+m.seenErr.Error())
	}
	g.dx = 0
	for i, p := range notes {
		if y := h - len(notes) + i; y >= mapHead {
			g.put(0, y, "", t.cutSegs([]seg{t.dim(" " + t.Glyphs.Alarm + " " + clean(p) + " ")}, w)...)
		}
	}
}

// grid is cells that are drawn on in any order: the one place in the UI where things lie beside and
// over each other in both directions. What falls outside it is not drawn.
type grid struct {
	w, h   int
	dx, dy int // added to a place given to put
	top    int // the first line that put may draw on
	end    int // and the one after the last
	on     Colour
	cells  []gridCell
}

type gridCell struct {
	seg // its text is one character, "" for the second cell of a wide one
	on  Colour
}

func newGrid(w, h int, on Colour) *grid {
	g := &grid{w: w, h: h, end: h, on: on, cells: make([]gridCell, w*h)}
	for i := range g.cells {
		g.cells[i] = gridCell{seg{s: " "}, on}
	}
	return g
}

// put draws segs from x, y on a surface, "" for the grid's own.
func (g *grid) put(x, y int, on Colour, segs ...seg) {
	x, y = x+g.dx, y+g.dy
	if y < g.top || y >= g.end {
		return
	}
	if on == "" {
		on = g.on
	}
	row := g.cells[y*g.w : (y+1)*g.w]
	for _, s := range segs {
		for rest := s.s; rest != ""; {
			char, n := ansi.FirstGraphemeCluster(rest, cells)
			if char == "" {
				break
			}
			rest = rest[len(char):]
			if n == 0 { // it belongs to the character before it
				if x > 0 && x <= g.w && row[x-1].s != "" {
					row[x-1].s += char
				}
				continue
			}
			s.s = char
			switch {
			case x >= 0 && x+n <= g.w:
				g.split(row, x)
				g.split(row, x+n)
				row[x] = gridCell{s, on}
				for i := 1; i < n; i++ {
					row[x+i] = gridCell{seg{}, on}
				}
			default: // cut in two by the edge: its cells are empty
				for i := max(0, x); i < min(g.w, x+n); i++ {
					row[i] = gridCell{seg{s: " "}, on}
				}
			}
			x += n
		}
	}
}

// The ground of the map: a dot in every dotsX cells of every dotsY lines, counted from the map's own
// first cell, so that the dots move with the cards and moving is seen.
const dotsX, dotsY = 4, 2

// dots draws the ground: at each of its places on the map what at says. Without colours there is
// none: it would look like the lines on it.
func (g *grid) dots(t Theme, at func(x, y int) seg) {
	if t.Colours.Dim == "" {
		return
	}
	for y := g.top; y < g.end; y++ {
		if (y-g.dy)%dotsY != 0 {
			continue
		}
		for x := range g.w {
			if (x-g.dx)%dotsX == 0 {
				g.put(x-g.dx, y-g.dy, "", at(x-g.dx, y-g.dy))
			}
		}
	}
}

// sprinkle draws one cell on whatever surface is there, unless there is something to read.
func (g *grid) sprinkle(x, y int, s seg) {
	x, y = x+g.dx, y+g.dy
	if x < 0 || x >= g.w || y < g.top || y >= g.end {
		return
	}
	if c := &g.cells[y*g.w+x]; c.s == " " || c.s == "\u00b7" || c.s == "." {
		c.seg = s
	}
}

// split empties a wide character that would lie on both sides of x.
func (g *grid) split(row []gridCell, x int) {
	if x <= 0 || x >= g.w || row[x].s != "" {
		return
	}
	from := x
	for from > 0 && row[from].s == "" {
		from--
	}
	for i := from; i < g.w && (i == from || row[i].s == ""); i++ {
		row[i] = gridCell{seg{s: " "}, row[i].on}
	}
}

func (g *grid) lines(t Theme) []string {
	out := make([]string, g.h)
	for y := range out {
		var b strings.Builder
		row := g.cells[y*g.w : (y+1)*g.w]
		for x := 0; x < g.w; {
			run, blank := row[x], true // an empty cell has no ink: it goes with any other on its surface
			var text strings.Builder
			for ; x < g.w && row[x].on == run.on; x++ {
				if c := row[x]; c.s != "" && c.s != " " {
					if blank {
						run.fg, run.bold, blank = c.fg, c.bold, false
					} else if c.fg != run.fg || c.bold != run.bold {
						break
					}
				}
				text.WriteString(row[x].s)
			}
			run.s = text.String()
			b.WriteString(run.seg.draw(run.on))
		}
		out[y] = b.String()
	}
	return out
}
