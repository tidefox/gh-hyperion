package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The board view draws the View's columns side by side, one card per item (ADR 0027, "Board
// view"). It is read-only: a card is selected and opened, never dragged, because a move is a
// `hyp` act with its checks. `b` switches to it from the grouped list and back.

// minColWidth is the narrowest a column is drawn; a terminal that cannot fit more columns than
// that shows fewer of them and scrolls across the rest.
const minColWidth = 24

// cardLines is how many lines a card takes: its title line and its facts line.
const cardLines = 2

// boardState is where the cursor and the scrolling of the board view are. It is kept whether or
// not the board is on screen, so switching back finds the same card.
type boardState struct {
	col, row int   // the selected column and the card in it
	first    int   // the first column drawn
	top      []int // per column: the first card drawn
}

func cardID(col, i, line int) string { return fmt.Sprintf("card-%d-%d-%d", col, i, line) }

// sidebarWidth is the width of the context sidebar beside the main view, rule included.
func (m Model) sidebarWidth() int { return max(26, min(40, m.w/3)) }

// mainWidth is the width of the main view (the list or the board): the whole screen when the
// sidebar is folded or hidden, else what the sidebar leaves.
func (m Model) mainWidth() int {
	if !m.sidebarOn() {
		return m.w
	}
	return m.w - m.sidebarWidth() - 1
}

// main draws the main view's lines at width w: the board or the grouped list.
func (m Model) main(w int) []string {
	if m.pane.log != nil {
		return m.streamView(w)
	}
	if m.board {
		return m.boardLines(w)
	}
	return m.list(w)
}

func (m *Model) toggleBoard() {
	m.board = !m.board
	m.reveal()
}

// boardLayout is how the board is laid out in w cells: the first column drawn, how many, and
// each one's width.
func (m Model) boardLayout(w int) (first, n, cw int) {
	n = max(1, min(len(m.v.Columns), (w+1)/(minColWidth+1)))
	cw = max(1, (w-(n-1))/n)
	first = max(0, min(m.bd.first, len(m.v.Columns)-n))
	return first, n, cw
}

// cardsShown is how many cards a column has room for under its header.
func (m Model) cardsShown() int { return max(1, (m.listHeight()-1)/cardLines) }

// boardSelected is the card under the cursor.
func (m Model) boardSelected() (view.Item, bool) {
	cols := m.v.Columns
	if m.bd.col < 0 || m.bd.col >= len(cols) {
		return view.Item{}, false
	}
	items := cols[m.bd.col].Items
	if m.bd.row < 0 || m.bd.row >= len(items) {
		return view.Item{}, false
	}
	return items[m.bd.row], true
}

// boardGroup is the activity group of the selected column; Done has none.
func (m Model) boardGroup() (view.Group, bool) {
	if m.bd.col < 0 || m.bd.col >= len(m.v.Columns) {
		return view.Group{}, false
	}
	for _, g := range m.v.Groups {
		if g.Status == m.v.Columns[m.bd.col].Status {
			return g, true
		}
	}
	return view.Group{}, false
}

// boardCursorID is the ID of the selected card, to find it again in the next View.
func (m Model) boardCursorID() string {
	it, _ := m.boardSelected()
	return it.ID
}

// boardSettle fits the board's state to the View just taken: it keeps the cursor on the card
// with that ID if it is still there, else on its place, cut to what exists.
func (m *Model) boardSettle(id string) {
	cols := m.v.Columns
	top := make([]int, len(cols))
	copy(top, m.bd.top)
	m.bd.top = top
	if id != "" {
		for c, col := range cols {
			for i, it := range col.Items {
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
	m.bd.col = max(0, min(m.bd.col, len(m.v.Columns)-1))
	m.bd.row = max(0, min(m.bd.row, m.columnLen(m.bd.col)-1))
}

func (m Model) columnLen(c int) int {
	if c < 0 || c >= len(m.v.Columns) {
		return 0
	}
	return len(m.v.Columns[c].Items)
}

// revealBoard scrolls the board so the cursor's column and card are on screen, and keeps every
// column's scroll inside its cards.
func (m *Model) revealBoard() {
	if len(m.v.Columns) == 0 {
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
	m.bd.first = max(0, min(m.bd.first, len(m.v.Columns)-n))
	vis := m.cardsShown()
	top := slices.Clone(m.bd.top)
	for len(top) < len(m.v.Columns) {
		top = append(top, 0)
	}
	if m.bd.row < top[m.bd.col] {
		top[m.bd.col] = m.bd.row
	}
	if m.bd.row >= top[m.bd.col]+vis {
		top[m.bd.col] = m.bd.row - vis + 1
	}
	for c := range top {
		top[c] = max(0, min(top[c], m.columnLen(c)-vis))
	}
	m.bd.top = top
}

// boardKey takes a key while the board is on screen.
func (m Model) boardKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "left", "h":
		m.bd.col--
		m.clampBoard()
	case "right", "l":
		m.bd.col++
		m.clampBoard()
	case "up", "k", "ctrl+p":
		m.bd.row--
	case "down", "j", "ctrl+n":
		m.bd.row++
	case "pgup", "ctrl+u":
		m.bd.row -= m.cardsShown()
	case "pgdown", "ctrl+d":
		m.bd.row += m.cardsShown()
	case "home", "g":
		m.bd.row = 0
	case "end", "G":
		m.bd.row = m.columnLen(m.bd.col) - 1
	case "enter", " ":
		if _, ok := m.boardSelected(); ok {
			m.detail = true
		}
	case "tab":
		m.detail = !m.detail
	case "esc":
		m.detail = false
	}
	m.reveal()
	return m, nil
}

// boardMouse takes the mouse while the board is on screen: the wheel scrolls the column under
// the pointer, and a click on a card selects and opens it.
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
		if m.folded() && m.detail {
			return // the sidebar fills the screen: no card to hit
		}
		first, n, _ := m.boardLayout(m.mainWidth())
		for c := first; c < first+n && c < len(m.v.Columns); c++ {
			top := m.bd.top[c]
			for i := top; i < len(m.v.Columns[c].Items) && i < top+m.cardsShown(); i++ {
				for line := 0; line < cardLines; line++ {
					z := m.zone.Get(cardID(c, i, line))
					if z == nil || !z.InBounds(msg) {
						continue
					}
					m.bd.col, m.bd.row = c, i
					m.detail = true
					m.reveal()
					return
				}
			}
		}
	}
}

// scrollColumn scrolls the column drawn under x by d cards, leaving the cursor where it is.
func (m *Model) scrollColumn(x, d int) {
	first, n, cw := m.boardLayout(m.mainWidth())
	c := first + x/(cw+1)
	if x < 0 || c >= first+n || c >= len(m.v.Columns) || x >= m.mainWidth() {
		return
	}
	top := slices.Clone(m.bd.top)
	top[c] = max(0, min(top[c]+d, m.columnLen(c)-m.cardsShown()))
	m.bd.top = top
}

// boardLines draws the board in w cells: a header and the cards of each visible column.
func (m Model) boardLines(w int) []string {
	t := m.theme
	h := m.listHeight()
	first, n, cw := m.boardLayout(w)
	var cols [][]string
	for c := first; c < first+n && c < len(m.v.Columns); c++ {
		cols = append(cols, m.column(c, cw, c > 0 && c == first, c < len(m.v.Columns)-1 && c == first+n-1))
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

// column draws one column to h lines of cw cells: its header, then the cards from its scroll
// position. moreL and moreR say there are columns off screen on that side.
func (m Model) column(c, cw int, moreL, moreR bool) []string {
	t := m.theme
	col := m.v.Columns[c]
	head := col.Status + "  " + fmt.Sprint(len(col.Items))
	if moreL {
		head = "<" + head
	}
	if moreR {
		head = padTo(head, cw-1, t.Glyphs.Ellipsis) + ">"
	}
	style := t.Group
	if col.Status == view.GroupNeedsYou && len(col.Items) > 0 {
		style = t.Alarm
	}
	out := []string{style.Render(padTo(head, cw, t.Glyphs.Ellipsis))}
	top := 0
	if c < len(m.bd.top) {
		top = m.bd.top[c]
	}
	for i := top; i < len(col.Items) && len(out)+cardLines <= m.listHeight(); i++ {
		sel := c == m.bd.col && i == m.bd.row
		for line, s := range m.card(col.Items[i], cw, sel) {
			out = append(out, m.zone.Mark(cardID(c, i, line), s))
		}
	}
	return out
}

// card is one item as cardLines lines of w cells: its short ID and title, then its lane, tier
// and age. The selected card is drawn in the selection's style.
func (m Model) card(it view.Item, w int, sel bool) []string {
	t := m.theme
	cur := " "
	if sel {
		cur = t.Glyphs.Cursor
	}
	title := padTo(cur+shortRef(it)+" "+it.Title, w, t.Glyphs.Ellipsis)
	facts := padTo("  "+cardFacts(it), w, t.Glyphs.Ellipsis)
	if sel {
		return []string{t.Selected.Render(title), t.Selected.Render(facts)}
	}
	return []string{title, t.Muted.Render(facts)}
}

// shortRef is an item's number without its repository, as `#12`; an item with no reference is
// known by its ID.
func shortRef(it view.Item) string {
	if i := strings.LastIndex(it.Ref, "#"); i >= 0 {
		return it.Ref[i:]
	}
	return orElse(it.Ref, it.ID)
}

// cardFacts is the second line of a card: its lane, tier and age.
func cardFacts(it view.Item) string {
	var p []string
	if it.Lane != "" {
		p = append(p, "lane "+it.Lane)
	}
	if it.Tier != "" {
		p = append(p, it.Tier)
	}
	if it.AgeSeconds != nil {
		p = append(p, formatAge(time.Duration(*it.AgeSeconds)*time.Second))
	}
	return strings.Join(p, "  ")
}
