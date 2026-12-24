package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The board view (docs/ui-design.md, "Board and Telemetry"): the columns side by side, one card
// (boardcard.go) per item. A card is selected and opened, never dragged: an item moves only by a
// `hyp` act, whose diff is shown first (promote and edit are `hyp board apply`). `b` switches to
// it from the lanes and back.

// minColWidth is the narrowest a column is drawn; a terminal that cannot fit more columns than
// that shows fewer of them and scrolls across the rest.
const minColWidth = 21

// colGap is the cells between two columns: the line that parts them and an empty one on each side.
const colGap = 3

// roomyFrom is the body height from which cards and panels have empty lines around them.
const roomyFrom = 30

// The most cards an Inbox and a Done column show while the cursor is elsewhere: neither is work
// under way, so they give their latest and a count. With the cursor in one, it fills its height.
const (
	inboxFew = 2
	doneFew  = 4
)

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

	side   bool   // the telemetry beside the board, on a wide terminal
	left   string // the list's item when the board was last left
	filter string // only the cards that hold each of its words are drawn
	typing bool   // the keys go to the filter
}

// boardColumn is one column as drawn.
type boardColumn struct {
	title, status string
	items         []view.Item
}

func cardID(col, i, line int) string { return fmt.Sprintf("card-%d-%d-%d", col, i, line) }

// toggleBoard switches between the lanes and the board. The selection goes along where the other
// view has the item; coming back to the board with the list as it was finds the same card.
func (m *Model) toggleBoard() {
	it, ok := m.Selected()
	m.board = !m.board
	m.bd.typing = false
	switch {
	case m.board && ok && it.ID != m.bd.left:
		m.boardSelect(it.ID)
	case !m.board:
		if i := slices.IndexFunc(m.rows, func(r row) bool { return m.keyOf(r) == "i:"+it.ID }); ok && i >= 0 {
			m.cursor = i
		}
		it, _ = m.Selected()
		m.bd.left = it.ID
	}
	m.reveal()
}

// boardColumns is the board's columns from the View's. Done holds only what was closed today,
// and an item in Needs you heads the column it came from. Without a record of that, one with a
// pull request is In review, one in a lane Working, and any other Inbox. The filter leaves out
// the cards it does not match.
func (m Model) boardColumns() []boardColumn {
	cols := m.allColumns()
	words := strings.Fields(strings.ToLower(m.bd.filter))
	if len(words) == 0 {
		return cols
	}
	for c := range cols {
		cols[c].items = slices.DeleteFunc(cols[c].items, func(it view.Item) bool {
			text := strings.ToLower(cardNumber(it) + " " + it.Priority + " " + it.Title)
			return slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) })
		})
	}
	return cols
}

// allColumns is boardColumns without the filter.
func (m Model) allColumns() []boardColumn {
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

// boardLayout is how the board is laid out in w cells, with an empty cell at either side: the first
// column drawn, how many, and each one's width.
func (m Model) boardLayout(w int) (first, n, cw int) {
	total := len(m.boardColumns())
	n = max(1, min(total, (w-2+colGap)/(minColWidth+colGap)))
	cw = max(1, (w-2-(n-1)*colGap)/n)
	first = max(0, min(m.bd.first, total-n))
	return first, n, cw
}

func (m Model) roomy() bool { return m.listHeight() >= roomyFrom }

// boardHead is the lines above the cards: the columns' names and, when it is on, the filter.
func (m Model) boardHead() int {
	switch {
	case m.roomy():
		return 3
	case m.filterShown():
		return 2
	}
	return 1
}

// boardFit is how many of column c's cards are drawn from the card top on. When any card is
// hidden, there is room under them for the count of those.
func (m Model) boardFit(c int, items []view.Item, top int) int {
	room := m.listHeight() - m.boardHead()
	few := len(items)
	if c != m.bd.col {
		switch m.boardStatus(c) {
		case statusInbox:
			few = inboxFew
		case statusDone:
			few = doneFew
		}
	}
	count := func(room int) (n int) {
		used := 0
		for i := top; i < len(items) && n < few; i++ {
			h := m.cardHeight(items[i])
			if n > 0 {
				h++ // the empty line between two cards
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
	return max(min(1, len(items)-top), count(room-m.countHeight()))
}

// countHeight is the lines the count of hidden cards takes.
func (m Model) countHeight() int {
	if m.roomy() {
		return 2
	}
	return 1
}

func (m Model) boardStatus(c int) string {
	return []string{statusInbox, statusReady, statusWorking, statusInReview, statusDone}[c]
}

// boardLastTop is the furthest a column scrolls: the first card from which all the rest fit.
func (m Model) boardLastTop(c int, items []view.Item) int {
	for top := range items {
		if top+m.boardFit(c, items, top) >= len(items) {
			return top
		}
	}
	return 0
}

// boardTop is the first card drawn of column c.
func (m Model) boardTop(c int, items []view.Item) int {
	if c >= len(m.bd.top) || m.bd.top[c] <= 0 {
		return 0
	}
	return min(m.bd.top[c], m.boardLastTop(c, items))
}

// cardsShown is how many cards of the selected column are on screen.
func (m Model) cardsShown() int {
	cols := m.boardColumns()
	if m.bd.col < 0 || m.bd.col >= len(cols) {
		return 1
	}
	items := cols[m.bd.col].items
	return max(1, m.boardFit(m.bd.col, items, m.boardTop(m.bd.col, items)))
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
	_, n, _ := m.boardLayout(m.mainWidth())
	if m.bd.col < m.bd.first {
		m.bd.first = m.bd.col
	}
	if m.bd.col >= m.bd.first+n {
		m.bd.first = m.bd.col - n + 1
	}
	m.bd.first = max(0, min(m.bd.first, len(cols)-n))
	top := make([]int, len(cols))
	for c := range top {
		top[c] = m.boardTop(c, cols[c].items)
	}
	items, t := cols[m.bd.col].items, &top[m.bd.col]
	*t = min(*t, m.bd.row)
	for *t < m.bd.row && m.bd.row >= *t+m.boardFit(m.bd.col, items, *t) {
		*t++
	}
	m.bd.top = top
}

// kanbanView is the board as a pane.
type kanbanView struct{}

func (kanbanView) lines(m Model, w int) []string { return m.boardLines(w) }

func (kanbanView) own(Model) []binding {
	return []binding{
		{actSide, []string{"left", "right", "h", "l"}, "left/right"},
		{actPromote, []string{"p"}, "p"},
		{actEdit, []string{"e"}, "e"},
		{actFilter, []string{"/"}, "/"},
	}
}

func (kanbanView) does(m Model, a action) string {
	it, ok := m.Selected()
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
	case actPromote: // with no card it says so: p is not the pacing panel's here
		return "promote"
	case actEdit:
		return "edit"
	case actFilter:
		return "filter"
	case actBack:
		switch {
		case m.swapped():
		case m.bd.filter != "":
			return "clear the filter"
		case m.teleBeside():
			return "close the telemetry"
		}
	case actOpen:
		if ok {
			return orElse(m.opens(it), "open")
		}
	}
	return ""
}

// hinted names the keys of a card only while one is selected.
func (kanbanView) hinted(m Model) []named {
	if m.bd.typing {
		return []named{{act: actFilter, key: "enter", what: "keep"}, {act: actFilter, key: "esc", what: "clear"}}
	}
	out := []named{{act: actMove, key: m.theme.Glyphs.MoveAll, what: "move"}}
	if _, ok := m.Selected(); ok {
		out = append(out, named{act: actOpen, what: "open"}, named{act: actPromote}, named{act: actEdit})
	}
	out = append(out, named{act: actFilter})
	if m.bd.filter != "" {
		out = append(out, named{act: actBack, what: "clear it"})
	}
	return append(out, named{act: actBoard, what: "back to lanes"}, named{act: actCommands})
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
	case actPromote:
		m.cardAct("promote", "")
	case actEdit:
		it, _ := m.Selected()
		m.cardAct("edit", clean(it.Priority+" "+it.Size))
	case actFilter:
		m.bd.typing = true
	case actBack:
		if m.bd.filter != "" {
			m.setFilter("")
		} else {
			m.bd.side = false
		}
	case actOpen:
		return m.openCard()
	}
	m.reveal()
	return nil
}

// openCard opens the selected card: what it asks, else its lane's conversation, else its
// telemetry.
func (m *Model) openCard() tea.Cmd {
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

// cardAct opens the palette at the question of an act on the selected card, with the answer
// begun as text. What the card may do is for the command to say.
func (m *Model) cardAct(name, text string) {
	if _, ok := m.Selected(); !ok {
		m.conductor.note = name + " acts on a card: select one first"
		return
	}
	m.openPalette()
	m.palette.act, m.palette.text, m.palette.step = actNamed(name), text, paletteAsk
}

// setFilter narrows the cards, keeping the cursor on its card, else on the first one left.
func (m *Model) setFilter(s string) {
	id := m.boardCursorID()
	m.bd.filter = s
	m.boardSettle(id)
	if _, ok := m.boardSelected(); !ok {
		if c := slices.IndexFunc(m.boardColumns(), func(c boardColumn) bool { return len(c.items) > 0 }); c >= 0 {
			m.bd.col, m.bd.row = c, 0
		}
	}
	m.reveal()
}

func (m Model) filterShown() bool { return m.bd.typing || m.bd.filter != "" }

// filtering says whether the keys go to the board's filter.
func (m Model) filtering() bool { return m.bd.typing && m.board && m.focused() == pane(kanbanView{}) }

// filterKey takes a key while the filter is typed. An arrow goes back to the cards.
func (m Model) filterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "up", "down", "left", "right":
		m.bd.typing = false
		return m.key(msg)
	case "enter":
		m.bd.typing = false
		m.reveal()
	case "esc":
		m.bd.typing = false
		m.setFilter("")
	default:
		if s := typed(m.bd.filter, msg); s != m.bd.filter {
			m.setFilter(s)
		}
	}
	return m, nil
}

// filterLine is the filter as typed and how many cards it leaves.
func (m Model) filterLine(w int) string {
	t := m.theme
	if !m.filterShown() {
		return t.fill(w, t.Colours.Background)
	}
	count := func(cols []boardColumn) (n int) {
		for _, c := range cols {
			n += len(c.items)
		}
		return n
	}
	line := []seg{t.dim("  / "), t.bold(m.bd.filter)}
	if m.bd.typing {
		line = append(line, t.blue(t.Glyphs.Cursor))
	}
	line = append(line, t.dim(fmt.Sprintf("   %d of %d cards", count(m.boardColumns()), count(m.allColumns()))))
	return t.line(w, t.Colours.Background, line, nil)
}

// mouse scrolls the column under the pointer with the wheel; a click on a card selects and
// opens it.
func (kanbanView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	switch mouse := msg.Mouse(); mouse.Button {
	case tea.MouseWheelUp:
		m.scrollColumn(mouse.X, -1)
	case tea.MouseWheelDown:
		m.scrollColumn(mouse.X, 1)
	case tea.MouseLeft:
		if c, i, ok := m.cardAt(msg); ok {
			m.bd.col, m.bd.row, m.bd.typing = c, i, false
			m.reveal()
			return m.openCard()
		}
	}
	return nil
}

// boardSelect puts the board's cursor on the item's card, when it has one. A filter that hides
// the card is dropped.
func (m *Model) boardSelect(id string) bool {
	m.boardSettle(id)
	if m.bd.filter != "" && m.boardCursorID() != id {
		m.bd.filter = ""
		m.boardSettle(id)
	}
	return id != "" && m.boardCursorID() == id
}

// cardAt is the card under the pointer: its column and its place there.
func (m Model) cardAt(msg tea.MouseMsg) (c, i int, ok bool) {
	cols := m.boardColumns()
	first, n, _ := m.boardLayout(m.mainWidth())
	for c := first; c < first+n && c < len(cols); c++ {
		items := cols[c].items
		top := m.boardTop(c, items)
		for i := top; i < top+m.boardFit(c, items, top); i++ {
			for line := range m.cardHeight(items[i]) {
				if m.over(msg, cardID(c, i, line)) {
					return c, i, true
				}
			}
		}
	}
	return 0, 0, false
}

// scrollColumn scrolls the column drawn under x by d cards, leaving the cursor where it is.
func (m *Model) scrollColumn(x, d int) {
	cols := m.boardColumns()
	first, n, cw := m.boardLayout(m.mainWidth())
	c := first + max(0, x-1+colGap/2)/(cw+colGap)
	if x < 0 || c >= first+n || c >= len(cols) || x >= m.mainWidth() {
		return
	}
	top := make([]int, len(cols))
	copy(top, m.bd.top)
	top[c] = max(0, min(m.boardTop(c, cols[c].items)+d, m.boardLastTop(c, cols[c].items)))
	m.bd.top = top
}

// boardLines draws the board in w cells: the filter, then a header and the cards of each
// visible column.
func (m Model) boardLines(w int) []string {
	t, on := m.theme, m.theme.Colours.Background
	all := m.boardColumns()
	if len(all) == 0 {
		return []string{t.line(w, on, []seg{t.dim("  no board yet: no snapshot has been read")}, nil)}
	}
	first, n, cw := m.boardLayout(w)
	var cols [][]string
	for c := first; c < first+n && c < len(all); c++ {
		cols = append(cols, m.column(c, all[c], cw, c > 0 && c == first, c < len(all)-1 && c == first+n-1))
	}
	var lines []string
	if m.roomy() || m.filterShown() {
		lines = append(lines, m.filterLine(w))
	}
	bar, line, cross := t.border(t.Glyphs.Rule), t.Glyphs.Line, "\u253c" // ┼
	if t.Glyphs.Name == "plain" {
		cross = "+"
	}
	for r := 0; len(lines) < m.listHeight(); r++ {
		if m.roomy() && r == 1 { // under the columns' names
			s := strings.Repeat(line, 1+cw)
			for range cols[1:] {
				s += line + cross + line + strings.Repeat(line, cw)
			}
			lines = append(lines, t.border(s+strings.Repeat(line, max(0, w-cells.StringWidth(s)))).draw(on))
			continue
		}
		s := t.fill(1, on)
		for i, col := range cols {
			if i > 0 {
				s += t.fill(1, on) + bar.draw(on) + t.fill(1, on)
			}
			if r < len(col) {
				s += col[r]
			} else {
				s += t.fill(cw, on)
			}
		}
		lines = append(lines, t.pad(s, w, on))
	}
	return lines
}

// column draws one column in lines of cw cells: its name, the cards from its scroll position
// and, when some are hidden, how many. moreL and moreR say there are columns off screen on that
// side.
func (m Model) column(c int, col boardColumn, cw int, moreL, moreR bool) []string {
	t, on := m.theme, m.theme.Colours.Background
	empty := func(out []string) []string {
		if m.roomy() {
			out = append(out, t.fill(cw, on))
		}
		return out
	}
	lead, right := " ", []seg(nil)
	if moreL {
		lead = "<"
	}
	if moreR {
		right = []seg{t.dim(">")}
	}
	// What of it waits for the operator stands at the other end of the name.
	head := []seg{t.dim(lead), t.head(col.title), t.dim(" " + fmt.Sprint(len(col.items)))}
	if blocked, review := m.needs(col.items); blocked+review > 0 {
		right = append(t.needCounts(blocked, review, cw-segsWidth(head)-segsWidth(right)-2), append([]seg{t.text(" ")}, right...)...)
	}
	out := empty([]string{t.line(cw, on, head, right)})
	top := m.boardTop(c, col.items)
	end := top + m.boardFit(c, col.items, top)
	for i := top; i < end; i++ {
		if i > top {
			out = append(out, t.fill(cw, on))
		}
		for line, s := range m.card(col.items[i], cw, c == m.bd.col && i == m.bd.row) {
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
		out = append(empty(out), t.line(cw, on, []seg{t.dim("  " + strings.Join(hidden, ", "))}, nil))
	}
	return out
}

// shortRef is an item's number without its repository, as `#12`; an item with no reference is
// known by its ID.
func shortRef(it view.Item) string {
	if i := strings.LastIndex(it.Ref, "#"); i >= 0 {
		return it.Ref[i:]
	}
	return orElse(it.Ref, it.ID)
}
