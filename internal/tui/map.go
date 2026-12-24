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
	mapHead    = 3  // the lines above the cards: an empty one, the columns' names, an empty one
	mapMinCard = 22 // the narrowest a card is drawn
	mapMaxCard = 36
	mapDone    = 17 // the width of a merged item's card, at least
)

// mapState is the map's part of the Model. on says it is the home view, in front when neither the
// board nor the Telemetry view is; the lane list is home otherwise.
type mapState struct {
	on   bool
	zoom mapZoom // how near the cards are drawn (mapzoom.go)
	sel  string  // the selected item
	x, y int     // the first cell of the map on screen
	hold mapHeld // it was moved by hand (mapmove.go)
	drag mapDrag
}

// onMap says whether the map is the view in front, or under a conversation entered on it. The
// conductor's conversation has the lane list beside it, not the map.
func (m Model) onMap() bool {
	return m.chart.on && !m.board && !m.trends.open && !m.talk.focus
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
}

// mapLayout is where everything on the map is.
type mapLayout struct {
	cols  [mapMerged + 1]int // each column's first cell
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
	case it.Status == view.GroupNeedsYou, f.pathKnown && f.step >= stepApproval:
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
	card := max(mapMinCard, min((w-mapDone-13)/4, mapMaxCard))
	least := mapDone
	switch m.chart.zoom {
	case zoomLines:
		card = mapLineWidth(w)
		least = card
	case zoomClose:
		card = min(mapCloseCard, max(mapMinCard, w-2))
	}
	var l mapLayout
	l.cols[mapQueue] = 1
	l.cols[mapBuilding] = l.cols[mapQueue] + card + 4 // room for the lines of what waits on what
	l.cols[mapChecks] = l.cols[mapBuilding] + card + 2
	l.cols[mapYou] = l.cols[mapChecks] + card + 2
	l.trunk = l.cols[mapYou] + card + 1
	l.cols[mapMerged] = l.trunk + 2
	done := max(least, min(w-l.cols[mapMerged]-1, mapMaxCard))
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
	if m.listHeight() < roomyFrom {
		pitch, more, l.pad = 4, 0, 0
	}
	// Close up, a card is as high as its text, and stands under the one before it in its stack:
	// the tracks', the queue's or the merged items'.
	var below [3]int
	add := func(it view.Item, col, stack, row, h int) {
		c := mapCard{it: it, col: col, x: l.cols[col], y: row * pitch, w: card, h: h}
		if col == mapMerged {
			c.w = done
		}
		switch m.chart.zoom {
		case zoomLines: // no empty line between one item and the next
			c.y, c.h = row, 1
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
		add(it, m.mapColumn(it), 0, i, 3+more+2*l.pad)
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

// revealMap scrolls the map so that the selected card is on screen, and no further than it goes.
func (m *Model) revealMap() {
	w, h := m.mainWidth(), max(1, m.listHeight()-mapHead)
	l := m.mapLaid(w)
	if c, ok := l.find(m.chart.sel); ok && !m.chart.held() {
		x, cw := c.focus()
		m.chart.x = min(max(m.chart.x, x+cw+1-w), max(0, x-1))
		m.chart.y = min(max(m.chart.y, c.y+c.h-h), c.y)
	}
	m.chart.x = max(0, min(m.chart.x, l.w-w))
	m.chart.y = max(0, min(m.chart.y, l.h-h))
}

// openMap puts the map in front, on the item that was selected.
func (m *Model) openMap() {
	it, ok := m.Selected()
	m.pane, m.detail, m.trends.open, m.board = streamPane{}, false, false, false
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
	m.pane, m.detail, m.trends.open, m.board = streamPane{}, false, false, false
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
		if m.overflows() {
			return "move the map"
		}
	case actFit:
		if m.overflows() {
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
	if m.chart.zoom == zoomCards {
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
// the map is dragged (dragMap). The wheel goes along the tracks'
// column, as up and down do; with ctrl it zooms.
func (mapView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	at := msg.Mouse()
	if at.Mod&tea.ModCtrl != 0 && (at.Button == tea.MouseWheelUp || at.Button == tea.MouseWheelDown) {
		m.zoomMap(at.Button == tea.MouseWheelUp)
		return nil
	}
	switch at.Button {
	case tea.MouseWheelUp:
		m.moveMap(0, -1)
	case tea.MouseWheelDown:
		m.moveMap(0, 1)
	case tea.MouseLeft:
		line := at.Y - bodyTop - mapHead
		if line < 0 {
			return nil
		}
		x, y := at.X+m.chart.x, line+m.chart.y
		m.chart.drag = mapDrag{on: true, x: at.X, y: at.Y, mapX: m.chart.x, mapY: m.chart.y}
		for _, c := range m.mapLaid(m.mainWidth()).cards {
			if x < c.x || x >= c.x+c.w || y < c.y || y >= c.y+c.h {
				continue
			}
			if m.chart.sel == c.it.ID {
				m.chart.drag.open = true
				return nil
			}
			m.chart.sel = c.it.ID
			m.reveal()
			m.chart.drag.mapX, m.chart.drag.mapY = m.chart.x, m.chart.y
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
	t, h := m.theme, m.listHeight()
	l, g := m.mapLaid(w), newGrid(w, h, m.theme.Colours.Background)
	marks := t.Glyphs.mapLines()
	g.dx, g.dy, g.top = -m.chart.x, mapHead-m.chart.y, mapHead

	g.dots(t)
	for y := m.chart.y; y < max(l.h+1, m.chart.y+h); y++ {
		g.put(l.trunk, y, "", t.green(marks.trunk))
	}
	for _, c := range l.cards {
		if c.col == mapQueue || c.col == mapMerged {
			continue
		}
		from, y := l.cols[mapBuilding]-2, c.line(l.pad)
		g.put(from, y, "", t.green(strings.Repeat(marks.passed, c.x-from)))
		g.put(c.x+c.w, y, "", t.border(strings.Repeat(marks.ahead, max(0, l.trunk-c.x-c.w))), t.green(marks.join))
	}
	m.drawWaits(g, l, marks)
	for _, c := range l.cards {
		if c.steps != nil {
			m.drawTrack(g, c, l.pad)
			continue
		}
		m.drawMapCard(g, c, l.pad)
	}
	m.drawMapEmpty(g, l)

	// The columns' names stay as the cards scroll under them.
	g.dy, g.top = 0, 0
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
		head := t.second(name).strong()
		if i == mapYou && len(m.needsYou()) > 0 {
			head = t.orange(name).strong()
		}
		x := l.cols[i]
		if steps { // it stays as the steps scroll under it
			x = max(x, min(m.chart.x+1, l.trunk-mapStep))
		}
		g.put(x, 1, "", head, t.dim("  "+strconv.Itoa(n)))
	}
	g.dx = 0
	m.drawOverview(g, l)
	m.drawProblems(g, w, h)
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
	t, it, f := m.theme, c.it, m.facts[c.it.ID]
	sel := it.ID == m.chart.sel
	on := t.Colours.Raised
	switch {
	case sel:
		on = t.Colours.Selected
	case it.Status == view.GroupNeedsYou:
		on = t.Colours.NeedsYouSurface
	}
	edge := t.text(" ")
	if sel {
		edge = t.blue(t.Glyphs.Cursor).strong()
	}
	if m.chart.zoom == zoomLines {
		m.drawMapLine(g, c, on, edge)
		return
	}
	for y := range c.h {
		g.put(c.x, c.y+y, on, edge, t.text(strings.Repeat(" ", c.w-1)))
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

	if c.rows != nil {
		for i, r := range c.rows {
			line(pad+i, r.left, r.right)
		}
		return
	}

	mark, news := m.cardMarks(it, c.col)
	var now seg
	foot := false
	switch c.col {
	case mapQueue:
		now = m.doing(it, true)
	case mapMerged:
		now = t.second(formatAge(m.now().Sub(it.DoneAt)) + " ago")
	default:
		foot = true
		now = m.doing(it, false)
		switch {
		case it.Status == view.GroupNeedsYou:
			now = t.orange(now.s)
		case f.pathKnown && f.failed:
			now = t.red(stepNames[f.step] + " failed")
		case now.s == "" && f.pathKnown:
			now = t.second(stepNames[f.step])
		}
	}

	// The title, then what goes on, each on more lines where the card has them.
	free := c.h - 2*pad - 1 // one is for the title
	if foot {
		free--
	}
	free--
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
	for _, s := range cutLines(now.s, room-2, 1+free, t.Glyphs.Ellipsis) {
		now.s = s
		line(y, []seg{t.text("  "), now}, nil)
		y++
	}
	if foot {
		spent, id := t.dim(m.mapSpent(it)), "  "+cardNumber(it)
		if lane := id + "  lane " + clean(it.Lane); it.Lane != "" && cells.StringWidth(lane)+spent.width() < room {
			id = lane
		}
		line(y, []seg{t.dim(id)}, []seg{spent})
	}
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
	on     Colour
	cells  []gridCell
}

type gridCell struct {
	seg // its text is one character, "" for the second cell of a wide one
	on  Colour
}

func newGrid(w, h int, on Colour) *grid {
	g := &grid{w: w, h: h, on: on, cells: make([]gridCell, w*h)}
	for i := range g.cells {
		g.cells[i] = gridCell{seg{s: " "}, on}
	}
	return g
}

// put draws segs from x, y on a surface, "" for the grid's own.
func (g *grid) put(x, y int, on Colour, segs ...seg) {
	x, y = x+g.dx, y+g.dy
	if y < g.top || y >= g.h {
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

// dots draws the ground. Without colours there is none: it would look like the lines on it.
func (g *grid) dots(t Theme) {
	if t.Colours.Dim == "" {
		return
	}
	dot := t.dim("\u00b7") // ·
	if t.Glyphs.Name == "plain" {
		dot.s = "."
	}
	for y := g.top; y < g.h; y++ {
		if (y-g.dy)%dotsY != 0 {
			continue
		}
		for x := range g.w {
			if (x-g.dx)%dotsX == 0 {
				g.cells[y*g.w+x] = gridCell{dot, g.on}
			}
		}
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
			run := row[x]
			var text strings.Builder
			for ; x < g.w && row[x].on == run.on && (row[x].s == "" || row[x].fg == run.fg && row[x].bold == run.bold); x++ {
				text.WriteString(row[x].s)
			}
			run.s = text.String()
			b.WriteString(run.seg.draw(run.on))
		}
		out[y] = b.String()
	}
	return out
}
