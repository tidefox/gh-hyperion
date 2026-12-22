package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The lane list: the items grouped by stage, the left column of the Lanes view.

// shortRefBelow is the width under which a row names its item as `#12`, leaving the title room.
const shortRefBelow = 60

// listState is the list's part of the Model.
type listState struct {
	collapsed map[string]bool // group name -> folded
	rows      []row
	cursor    int
	top       int // the first row drawn
}

// row is one line of the list: a group header (item < 0) or one of its items.
type row struct {
	group, item int
}

type laneListView struct{}

func (laneListView) lines(m Model, w int) []string { return m.list(w) }

func (laneListView) own(Model) []binding { return nil }

func (laneListView) does(m Model, a action) string {
	switch a {
	case actMove:
		return "select"
	case actSide:
		return "fold"
	case actPage:
		return "page"
	case actTop:
		return "first"
	case actBottom:
		return "last"
	case actOpen:
		if it, ok := m.Selected(); ok {
			return m.opens(it)
		}
		if g, ok := m.SelectedGroup(); ok && len(g.Items) > 0 {
			return "fold"
		}
	}
	return ""
}

// opens is what enter on the item does, "" when nothing.
func (m Model) opens(it view.Item) string {
	switch {
	case m.lanes != nil && it.Status == view.GroupNeedsYou:
		return "card"
	case m.streamable(it):
		return "stream"
	}
	return ""
}

func (laneListView) run(m *Model, a action, key string) tea.Cmd {
	d := 1
	if back1(key) {
		d = -1
	}
	switch a {
	case actMove:
		m.move(d)
	case actSide:
		m.fold(d < 0)
	case actPage:
		m.move(d * m.listHeight())
	case actTop:
		m.moveTo(0)
	case actBottom:
		m.moveTo(len(m.rows) - 1)
	case actOpen:
		return m.openSelected()
	}
	return nil
}

// openSelected opens the card of the selected item, else its lane's conversation, else folds
// the selected group.
func (m *Model) openSelected() tea.Cmd {
	if m.openChoice() {
		return nil
	}
	if cmd, ok := m.openStream(); ok {
		return cmd
	}
	m.toggleAtCursor()
	return nil
}

func (laneListView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	if msg.Action != tea.MouseActionPress {
		return nil
	}
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		m.move(-1)
	case tea.MouseButtonWheelDown:
		m.move(1)
	case tea.MouseButtonLeft:
		for i := range m.rows {
			z := m.zone.Get(rowID(i))
			if z == nil || !z.InBounds(msg) {
				continue
			}
			again := m.cursor == i
			m.cursor, m.pane.focus = i, false
			m.reveal()
			if m.rows[i].item < 0 {
				m.toggleAtCursor()
			} else if again { // a click on the selected item opens it, as enter does
				return m.openSelected()
			}
			return nil
		}
	}
	return nil
}

func rowID(i int) string { return fmt.Sprintf("row-%d", i) }

func (m Model) cursorKey() string {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return ""
	}
	return m.keyOf(m.rows[m.cursor])
}

func (m Model) keyOf(r row) string {
	g := m.v.Groups[r.group]
	if r.item < 0 {
		return "g:" + g.Name
	}
	return "i:" + g.Items[r.item].ID
}

// buildRows lists the groups, each followed by its items unless the group is folded.
func (m *Model) buildRows() {
	m.rows = nil
	for gi, g := range m.v.Groups {
		m.rows = append(m.rows, row{group: gi, item: -1})
		if m.collapsed[g.Name] {
			continue
		}
		for ii := range g.Items {
			m.rows = append(m.rows, row{group: gi, item: ii})
		}
	}
}

// listSelect puts the cursor on the item that needs the operator, unfolding its group.
func (m *Model) listSelect(id string) {
	delete(m.collapsed, view.GroupNeedsYou)
	m.buildRows()
	for i := range m.rows {
		if m.keyOf(m.rows[i]) == "i:"+id {
			m.cursor = i
			return
		}
	}
}

func (m *Model) move(d int) { m.moveTo(m.cursor + d) }

func (m *Model) moveTo(i int) {
	if len(m.rows) == 0 {
		m.cursor = 0
		return
	}
	m.cursor = max(0, min(i, len(m.rows)-1))
	m.reveal()
}

// toggleAtCursor folds or unfolds the group under the cursor; on an item it does nothing but
// keep the item selected.
func (m *Model) toggleAtCursor() {
	if m.cursor >= len(m.rows) {
		return
	}
	r := m.rows[m.cursor]
	if r.item >= 0 {
		return
	}
	m.setCollapsed(m.v.Groups[r.group], !m.collapsed[m.v.Groups[r.group].Name])
}

// fold folds (or unfolds) the group the cursor is in; from an item, folding moves the cursor to
// the group's header.
func (m *Model) fold(f bool) {
	if m.cursor >= len(m.rows) {
		return
	}
	g := m.v.Groups[m.rows[m.cursor].group]
	if f && m.rows[m.cursor].item >= 0 {
		for i := m.cursor; i >= 0; i-- {
			if m.rows[i].item < 0 {
				m.cursor = i
				break
			}
		}
	}
	m.setCollapsed(g, f)
}

func (m *Model) setCollapsed(g view.Group, f bool) {
	if len(g.Items) == 0 {
		return // nothing to hide or show
	}
	key := m.cursorKey()
	if f {
		m.collapsed[g.Name] = true
	} else {
		delete(m.collapsed, g.Name)
	}
	m.buildRows()
	for i := range m.rows {
		if m.keyOf(m.rows[i]) == key {
			m.cursor = i
			break
		}
	}
	m.reveal()
}

// list draws the visible rows, each marked as a mouse zone.
func (m Model) list(w int) []string {
	var lines []string
	h := m.listHeight()
	for i := m.top; i < len(m.rows) && len(lines) < h; i++ {
		lines = append(lines, m.zone.Mark(rowID(i), m.row(i, w)))
	}
	if len(lines) < h {
		for _, p := range m.v.Problems {
			if len(lines) >= h {
				break
			}
			lines = append(lines, m.theme.Muted.Render(ansi.Truncate(" "+m.theme.Glyphs.Alarm+" "+p, w, m.theme.Glyphs.Ellipsis)))
		}
	}
	return lines
}

func (m Model) row(i, w int) string {
	t, r := m.theme, m.rows[i]
	g := m.v.Groups[r.group]
	sel := i == m.cursor
	cur := " "
	if sel {
		cur = t.Glyphs.Cursor
	}
	if r.item < 0 {
		chev := t.Glyphs.Expanded
		if m.collapsed[g.Name] {
			chev = t.Glyphs.Collapsed
		}
		if len(g.Items) == 0 {
			chev = " "
		}
		count := fmt.Sprintf("%d", len(g.Items))
		mark := t.groupMark(g.Name)
		if sel {
			return t.Selected.Render(padTo(cur+chev+" "+mark+" "+g.Name+"  "+count, w, t.Glyphs.Ellipsis))
		}
		markStyled := mark
		if g.Name == view.GroupNeedsYou && len(g.Items) > 0 {
			markStyled = t.NeedsYou.Render(mark)
		}
		return padTo(cur+t.Group.Render(chev+" ")+markStyled+" "+t.Group.Render(g.Name)+"  "+t.Muted.Render(count), w, t.Glyphs.Ellipsis)
	}
	it := g.Items[r.item]
	name, indent := it.Ref, "    "
	if name == "" {
		name = it.ID
	}
	if w < shortRefBelow {
		name, indent = shortRef(it), "   "
	}
	left := cur + indent + name + " " + it.Title
	right := itemMeta(it)
	if lw := ansi.StringWidth(left); right != "" && lw+ansi.StringWidth(right)+2 > w {
		left = ansi.Truncate(left, max(0, w-ansi.StringWidth(right)-2), t.Glyphs.Ellipsis)
		if w < ansi.StringWidth(right)+10 {
			right = "" // no room for both: the title matters more
			left = ansi.Truncate(cur+indent+name+" "+it.Title, w, t.Glyphs.Ellipsis)
		}
	}
	gap := max(1, w-ansi.StringWidth(left)-ansi.StringWidth(right))
	if sel {
		return t.Selected.Render(padTo(left+strings.Repeat(" ", gap)+right, w, t.Glyphs.Ellipsis))
	}
	return padTo(left+strings.Repeat(" ", gap)+t.Muted.Render(right), w, t.Glyphs.Ellipsis)
}

// itemMeta is the right-hand part of an item row: its lane, tier and age.
func itemMeta(it view.Item) string {
	var p []string
	if it.Lane != "" {
		p = append(p, it.Lane)
	}
	if it.Tier != "" {
		p = append(p, it.Tier)
	}
	if it.AgeSeconds != nil {
		p = append(p, formatAge(time.Duration(*it.AgeSeconds)*time.Second))
	}
	return strings.Join(p, " ")
}
