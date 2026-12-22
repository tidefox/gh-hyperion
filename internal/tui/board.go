package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The board view draws the columns of docs/ui-design.md side by side, one card per item. A card
// is selected and opened, never dragged: an item moves only by a `hyp` act, which the palette
// shows first (promote is `hyp board apply`). `b` switches to it from the lanes and back.

// minColWidth is the narrowest a column is drawn; a terminal that cannot fit more columns than
// that shows fewer of them and scrolls across the rest.
const minColWidth = 23

// cardLines is the most lines a card takes: its number line, two of title and its live step.
const cardLines = 4

// The board's statuses, as the snapshot spells them (this package does not import the board
// client).
const (
	statusInbox    = "Inbox"
	statusReady    = "Ready"
	statusWorking  = "In progress"
	statusInReview = "In review"
	statusDone     = "Done"
)

// boardState is where the cursor and the scrolling of the board view are. It is kept whether or
// not the board is on screen, so switching back finds the same card.
type boardState struct {
	col, row int   // the selected column and the card in it
	first    int   // the first column drawn
	top      []int // per column: the first card drawn
}

// boardColumn is one column as drawn.
type boardColumn struct {
	title, status string
	items         []view.Item
}

func cardID(col, i, line int) string { return fmt.Sprintf("card-%d-%d-%d", col, i, line) }

func (m *Model) toggleBoard() {
	m.board = !m.board
	m.reveal()
}

// boardColumns is the board's columns from the View's. Done holds only what was closed today,
// and an item in Needs you heads the column it came from. Without a record of that, one with a
// pull request is In review, one in a lane Working, and any other Inbox.
func (m Model) boardColumns() []boardColumn {
	if len(m.v.Columns) == 0 {
		return nil
	}
	cols := []boardColumn{
		{title: "Inbox", status: statusInbox},
		{title: "Ready", status: statusReady},
		{title: "Working", status: statusWorking},
		{title: "In review", status: statusInReview},
		{title: "Done today", status: statusDone},
	}
	at := func(status string) int {
		return slices.IndexFunc(cols, func(c boardColumn) bool { return c.status == status })
	}
	now := m.now()
	year, month, day := now.Date()
	waiting := make([][]view.Item, len(cols))
	for _, vc := range m.v.Columns {
		for _, it := range vc.Items {
			c := at(vc.Status)
			switch {
			case vc.Status == view.GroupNeedsYou:
				if c = at(it.From); c < 0 || it.From == statusDone {
					switch {
					case it.PR != nil:
						c = at(statusInReview)
					case it.Lane != "":
						c = at(statusWorking)
					default:
						c = at(statusInbox)
					}
				}
				waiting[c] = append(waiting[c], it)
				continue
			case vc.Status == statusDone:
				y, mo, d := it.DoneAt.In(now.Location()).Date()
				if it.DoneAt.IsZero() || y != year || mo != month || d != day {
					continue
				}
			}
			if c >= 0 {
				cols[c].items = append(cols[c].items, it)
			}
		}
	}
	for c := range cols {
		cols[c].items = append(waiting[c], cols[c].items...)
	}
	return cols
}

// boardLayout is how the board is laid out in w cells: the first column drawn, how many, and
// each one's width.
func (m Model) boardLayout(w int) (first, n, cw int) {
	total := len(m.boardColumns())
	n = max(1, min(total, (w+1)/(minColWidth+1)))
	cw = max(1, (w-(n-1))/n)
	first = max(0, min(m.bd.first, total-n))
	return first, n, cw
}

// boardFit is how many of a column's cards, w cells wide, are drawn from the card top on. When
// any card is hidden, the column's last line is kept for the count of them.
func (m Model) boardFit(items []view.Item, top, w int) int {
	room := m.listHeight() - 1 // under the header
	count := func(room int) (n int) {
		used := 0
		for i := top; i < len(items); i++ {
			h := len(m.card(items[i], w, false))
			if n > 0 {
				h++ // the blank line between two cards
			}
			if used+h > room {
				break
			}
			used += h
			n++
		}
		return n
	}
	if n := count(room); top == 0 && n == len(items) {
		return n
	}
	return max(min(1, len(items)-top), count(room-1))
}

// boardLastTop is the furthest a column scrolls: the first card from which all the rest fit.
func (m Model) boardLastTop(items []view.Item, w int) int {
	for top := range items {
		if top+m.boardFit(items, top, w) >= len(items) {
			return top
		}
	}
	return 0
}

// boardTop is the first card drawn of column c.
func (m Model) boardTop(c int, items []view.Item, w int) int {
	if c >= len(m.bd.top) || m.bd.top[c] <= 0 {
		return 0
	}
	return min(m.bd.top[c], m.boardLastTop(items, w))
}

// cardsShown is how many cards of the selected column are on screen.
func (m Model) cardsShown() int {
	cols := m.boardColumns()
	if m.bd.col < 0 || m.bd.col >= len(cols) {
		return 1
	}
	_, _, cw := m.boardLayout(m.mainWidth())
	items := cols[m.bd.col].items
	return max(1, m.boardFit(items, m.boardTop(m.bd.col, items, cw), cw))
}

// boardSelected is the card under the cursor.
func (m Model) boardSelected() (view.Item, bool) {
	cols := m.boardColumns()
	if m.bd.col < 0 || m.bd.col >= len(cols) {
		return view.Item{}, false
	}
	items := cols[m.bd.col].items
	if m.bd.row < 0 || m.bd.row >= len(items) {
		return view.Item{}, false
	}
	return items[m.bd.row], true
}

// boardGroup is the selected column as a group.
func (m Model) boardGroup() (view.Group, bool) {
	cols := m.boardColumns()
	if m.bd.col < 0 || m.bd.col >= len(cols) {
		return view.Group{}, false
	}
	c := cols[m.bd.col]
	return view.Group{Name: c.title, Status: c.status, Items: c.items}, true
}

// boardCursorID is the ID of the selected card, to find it again in the next View.
func (m Model) boardCursorID() string {
	it, _ := m.boardSelected()
	return it.ID
}

// boardSettle fits the board's state to the View just taken: it keeps the cursor on the card
// with that ID if it is still there, else on its place, cut to what exists.
func (m *Model) boardSettle(id string) {
	cols := m.boardColumns()
	top := make([]int, len(cols))
	copy(top, m.bd.top)
	m.bd.top = top
	if id != "" {
		for c, col := range cols {
			for i, it := range col.items {
				if it.ID == id {
					m.bd.col, m.bd.row = c, i
					return
				}
			}
		}
	}
	m.clampBoard()
}

// clampBoard keeps the cursor on a column, and on a card of it when it has any.
func (m *Model) clampBoard() {
	m.bd.col = max(0, min(m.bd.col, len(m.boardColumns())-1))
	m.bd.row = max(0, min(m.bd.row, m.columnLen(m.bd.col)-1))
}

func (m Model) columnLen(c int) int {
	cols := m.boardColumns()
	if c < 0 || c >= len(cols) {
		return 0
	}
	return len(cols[c].items)
}

// revealBoard scrolls the board so the cursor's column and card are on screen, and keeps every
// column's scroll inside its cards.
func (m *Model) revealBoard() {
	cols := m.boardColumns()
	if len(cols) == 0 {
		return
	}
	m.clampBoard()
	_, n, cw := m.boardLayout(m.mainWidth())
	if m.bd.col < m.bd.first {
		m.bd.first = m.bd.col
	}
	if m.bd.col >= m.bd.first+n {
		m.bd.first = m.bd.col - n + 1
	}
	m.bd.first = max(0, min(m.bd.first, len(cols)-n))
	top := make([]int, len(cols))
	for c := range top {
		top[c] = m.boardTop(c, cols[c].items, cw)
	}
	items, t := cols[m.bd.col].items, &top[m.bd.col]
	*t = min(*t, m.bd.row)
	for *t < m.bd.row && m.bd.row >= *t+m.boardFit(items, *t, cw) {
		*t++
	}
	m.bd.top = top
}

// kanbanView is the board as a pane.
type kanbanView struct{}

func (kanbanView) lines(m Model, w int) []string { return m.boardLines(w) }

func (kanbanView) own(Model) []binding {
	return []binding{{actSide, []string{"left", "right", "h", "l"}, "left/right"}}
}

func (kanbanView) does(m Model, a action) string {
	switch a {
	case actMove:
		return "select"
	case actSide:
		return "column"
	case actPage:
		return "page"
	case actTop:
		return "first"
	case actBottom:
		return "last"
	case actOpen:
		if it, ok := m.Selected(); ok {
			return orElse(m.opens(it), "open")
		}
	}
	return ""
}

func (kanbanView) run(m *Model, a action, key string) tea.Cmd {
	d := 1
	if back1(key) {
		d = -1
	}
	switch a {
	case actMove:
		m.bd.row += d
	case actSide:
		m.bd.col += d
		m.clampBoard()
	case actPage:
		m.bd.row += d * m.cardsShown()
	case actTop:
		m.bd.row = 0
	case actBottom:
		m.bd.row = m.columnLen(m.bd.col) - 1
	case actOpen:
		if m.openChoice() {
			return nil
		}
		if cmd, ok := m.openStream(); ok {
			return cmd
		}
		m.showTelemetry()
	}
	m.reveal()
	return nil
}

// mouse scrolls the column under the pointer with the wheel; a click on a card selects and
// opens it.
func (kanbanView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	m.boardMouse(msg)
	if msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress && m.onBoardCursor(msg) {
		m.openChoice()
	}
	return nil
}

// boardSelect puts the board's cursor on the item's card, when it has one.
func (m *Model) boardSelect(id string) bool {
	m.boardSettle(id)
	return m.boardCursorID() == id
}

func (m *Model) boardMouse(msg tea.MouseMsg) {
	if msg.Action != tea.MouseActionPress {
		return
	}
	switch msg.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		d := 1
		if msg.Button == tea.MouseButtonWheelUp {
			d = -1
		}
		m.scrollColumn(msg.X, d)
	case tea.MouseButtonLeft:
		cols := m.boardColumns()
		first, n, cw := m.boardLayout(m.mainWidth())
		for c := first; c < first+n && c < len(cols); c++ {
			items := cols[c].items
			top := m.boardTop(c, items, cw)
			for i := top; i < top+m.boardFit(items, top, cw); i++ {
				for line := range m.card(items[i], cw, false) {
					z := m.zone.Get(cardID(c, i, line))
					if z == nil || !z.InBounds(msg) {
						continue
					}
					m.bd.col, m.bd.row = c, i
					m.showTelemetry()
					m.reveal()
					return
				}
			}
		}
	}
}

// scrollColumn scrolls the column drawn under x by d cards, leaving the cursor where it is.
func (m *Model) scrollColumn(x, d int) {
	cols := m.boardColumns()
	first, n, cw := m.boardLayout(m.mainWidth())
	c := first + x/(cw+1)
	if x < 0 || c >= first+n || c >= len(cols) || x >= m.mainWidth() {
		return
	}
	top := make([]int, len(cols))
	copy(top, m.bd.top)
	top[c] = max(0, min(m.boardTop(c, cols[c].items, cw)+d, m.boardLastTop(cols[c].items, cw)))
	m.bd.top = top
}

// boardLines draws the board in w cells: a header and the cards of each visible column.
func (m Model) boardLines(w int) []string {
	t := m.theme
	h := m.listHeight()
	all := m.boardColumns()
	first, n, cw := m.boardLayout(w)
	var cols [][]string
	for c := first; c < first+n && c < len(all); c++ {
		cols = append(cols, m.column(c, all[c], cw, c > 0 && c == first, c < len(all)-1 && c == first+n-1))
	}
	sep := t.Rule.Render(t.Glyphs.Rule)
	lines := make([]string, 0, h)
	for r := 0; r < h; r++ {
		cells := make([]string, len(cols))
		for i, col := range cols {
			cells[i] = strings.Repeat(" ", cw)
			if r < len(col) {
				cells[i] = col[r]
			}
		}
		lines = append(lines, strings.Join(cells, sep))
	}
	return lines
}

// column draws one column in lines of cw cells: its header, the cards from its scroll position
// and, when some are hidden, how many. moreL and moreR say there are columns off screen on that
// side.
func (m Model) column(c int, col boardColumn, cw int, moreL, moreR bool) []string {
	t := m.theme
	head := col.title + "  " + fmt.Sprint(len(col.items))
	if moreL {
		head = "<" + head
	}
	if moreR {
		head = padTo(head, cw-1, t.Glyphs.Ellipsis) + ">"
	}
	out := []string{t.Group.Render(padTo(head, cw, t.Glyphs.Ellipsis))}
	top := m.boardTop(c, col.items, cw)
	end := top + m.boardFit(col.items, top, cw)
	for i := top; i < end; i++ {
		if i > top {
			out = append(out, strings.Repeat(" ", cw))
		}
		sel := c == m.bd.col && i == m.bd.row
		for line, s := range m.card(col.items[i], cw, sel) {
			out = append(out, m.zone.Mark(cardID(c, i, line), s))
		}
	}
	var hidden []string
	if top > 0 {
		hidden = append(hidden, fmt.Sprintf("%d above", top))
	}
	if below := len(col.items) - end; below > 0 {
		hidden = append(hidden, fmt.Sprintf("%d more", below))
	}
	if len(hidden) > 0 {
		out = append(out, t.Muted.Render(padTo(" "+strings.Join(hidden, ", "), cw, t.Glyphs.Ellipsis)))
	}
	return out
}

// card is one item as lines of w cells: its number, priority and size with its cost and age,
// its title on up to two lines, and its live step or what it waits on. What is not known is
// left out, except that a card with no issue number says draft. The selected card is drawn in
// the selection's style.
func (m Model) card(it view.Item, w int, sel bool) []string {
	t := m.theme
	cur := " "
	if sel {
		cur = t.Glyphs.Cursor
	}
	var id, facts []string
	add := func(to *[]string, s string) {
		if s = clean(s); s != "" {
			*to = append(*to, s)
		}
	}
	if i := strings.LastIndex(it.Ref, "#"); i >= 0 {
		add(&id, it.Ref[i:])
	} else {
		add(&id, "draft") // no issue number yet
	}
	add(&id, it.Priority)
	add(&id, it.Size)
	if it.Telemetry != nil && it.Telemetry.CostUSD > 0 {
		add(&facts, fmt.Sprintf("$%.2f", it.Telemetry.CostUSD))
	}
	if it.AgeSeconds != nil {
		add(&facts, formatAge(time.Duration(*it.AgeSeconds)*time.Second))
	}
	var lines []string
	left, right := cur+strings.Join(id, " "), strings.Join(facts, " ")
	gap := max(1, w-ansi.StringWidth(left)-ansi.StringWidth(right))
	lines = append(lines, left+strings.Repeat(" ", gap)+right)
	cur = " "
	room := max(1, w-1)
	title := strings.Split(ansi.Wrap(clean(it.Title), room, ""), "\n")
	if len(title) > 2 {
		title = []string{title[0], ansi.Truncate(strings.Join(title[1:], " "), room, t.Glyphs.Ellipsis)}
	}
	for _, l := range title {
		lines = append(lines, cur+strings.TrimRight(l, " "))
		cur = " "
	}
	for i := range lines {
		lines[i] = padTo(lines[i], w, t.Glyphs.Ellipsis)
	}
	if mark, step, style := m.liveStep(it); mark != "" {
		step = padTo(" "+mark+" "+clean(step), w, t.Glyphs.Ellipsis)
		if !sel {
			step = style.Render(step)
		}
		lines = append(lines, step)
	}
	if sel {
		for i := range lines {
			lines[i] = t.Selected.Render(lines[i])
		}
	}
	return lines
}

// liveStep is what an item is doing or waits on, with the mark and style that say which; no
// mark when nothing is known.
func (m Model) liveStep(it view.Item) (mark, step string, style lipgloss.Style) {
	t, g := m.theme, m.theme.Glyphs
	switch it.Status {
	case view.GroupNeedsYou:
		return g.NeedsYou, orElse(it.Waits, "needs you"), t.NeedsYou
	case statusDone:
		return "", "", style
	}
	var l view.Lane
	if i := slices.IndexFunc(m.v.Lanes, func(l view.Lane) bool { return l.Item == it.ID }); i >= 0 {
		l = m.v.Lanes[i]
	}
	ago := func(at time.Time) string { return " " + formatAge(m.now().Sub(at)) + " ago" }
	switch p := it.PR; {
	case l.Parked != nil:
		return g.Stale, "parked: usage limit", t.Warn
	case p != nil && (it.Status == statusInReview || l.Heartbeat == nil):
		step = orElse(p.Reason, orElse(p.Verdict, fmt.Sprintf("pull request #%d", p.PR)))
		switch {
		case len(p.Checks.Failing) > 0:
			return g.Fail, step, t.Alarm
		case p.Checks.Counted > 0 && p.Checks.Passed >= p.Checks.Counted:
			return g.Pass, step, t.Good
		}
		return g.Pending, step, t.Muted
	case l.Heartbeat != nil:
		return g.Pending, orElse(l.Heartbeat.Tool, l.Heartbeat.Event) + ago(l.Heartbeat.Time), t.Title
	case l.Last != nil:
		return g.Pending, l.Last.Kind + ago(l.Last.Time), t.Title
	}
	return "", "", style
}

// shortRef is an item's number without its repository, as `#12`; an item with no reference is
// known by its ID.
func shortRef(it view.Item) string {
	if i := strings.LastIndex(it.Ref, "#"); i >= 0 {
		return it.Ref[i:]
	}
	return orElse(it.Ref, it.ID)
}
