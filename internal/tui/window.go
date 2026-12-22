package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The window (docs/ui-design.md, "The window"): a top line (topline.go), a body of one to
// three columns by the terminal's width, and a bottom line of the keys that work here. Each
// column is a pane drawn by its own file.

const (
	threeFrom = 160 // the list, the conversation and the telemetry side by side
	twoFrom   = 120 // the list and the conversation; telemetry swaps in
	listCols  = 40
	teleCols  = 38
)

type column struct {
	p    pane
	x, w int
}

// teleBeside says whether the telemetry has its own column; swapped, whether it was swapped
// in where there is no room for one.
func (m Model) teleBeside() bool { return m.w >= threeFrom && !m.sideOff && !m.trends.open }
func (m Model) swapped() bool    { return m.w < threeFrom && m.detail }

// reading says whether the keys go to the conversation: the operator entered it, and no
// telemetry covers it.
func (m Model) reading() bool { return m.pane.focus && m.pane.log != nil && !m.swapped() }

// sideBySide says whether the lane list and the conversation are both on screen.
func (m Model) sideBySide() bool { return !m.board && !m.trends.open && m.w >= twoFrom }

// mainWidth is the width of the conversation's column, or the board's on the board view.
func (m Model) mainWidth() int {
	w := m.w
	if m.sideBySide() {
		w -= listCols + 1
	}
	if m.teleBeside() {
		w -= teleCols + 1
	}
	return w
}

// columns is what the body holds, left to right, with a rule between two.
func (m Model) columns() []column {
	var main pane = laneListView{}
	switch {
	case m.trends.open:
		main = trendsView{}
	case m.swapped():
		main = telemetryView{}
	case m.pane.focus && m.pane.log != nil:
		main = conversationView{}
	case m.board:
		main = kanbanView{}
	}
	var side pane = telemetryView{}
	if m.onTalk() {
		main, side = talkView{}, talkSide{}
	}
	var out []column
	x := 0
	add := func(p pane, w int) {
		out = append(out, column{p, x, w})
		x += w + 1
	}
	if m.sideBySide() {
		add(laneListView{}, listCols)
		if !m.swapped() && !m.onTalk() {
			main = conversationView{}
		}
	}
	w := m.w - x
	if m.teleBeside() {
		w -= teleCols + 1
	}
	add(main, w)
	if m.teleBeside() {
		add(side, teleCols)
	}
	return out
}

// View is the screen: the alternate one, with clicks and the wheel reported.
func (m Model) View() tea.View {
	screen, cursor := m.screen()
	v := tea.NewView(screen)
	v.AltScreen, v.MouseMode, v.Cursor = true, tea.MouseModeCellMotion, cursor
	return v
}

// screen draws it, and finds the cursor when a text box has the keys.
func (m Model) screen() (string, *tea.Cursor) {
	h := m.listHeight()
	var body string
	switch p := m.overlay(); {
	case p != nil:
		body = fit(p.lines(m, m.w), m.w, h)
	case !m.haveV:
		msg := "reading the state directory" + m.theme.Glyphs.Ellipsis
		if m.err != nil {
			msg = "cannot read the state directory: " + m.err.Error()
		}
		body = fit([]string{msg}, m.w, h)
	default:
		rule := m.theme.Rule.Render(strings.TrimSuffix(strings.Repeat(m.theme.Glyphs.Rule+"\n", h), "\n"))
		var parts []string
		for i, c := range m.columns() {
			if i > 0 {
				parts = append(parts, rule)
			}
			parts = append(parts, fit(c.p.lines(m, c.w), c.w, h))
		}
		body = lipgloss.JoinHorizontal(lipgloss.Top, parts...)
	}
	// The mark goes before the zones are read: bubblezone would count it as text.
	screen, cursor := takeCursor(m.topLine() + "\n" + body + "\n" + m.footer())
	return m.zone.Scan(screen), cursor
}

// mouse gives the message to the view under the pointer.
func (m *Model) mouse(msg tea.MouseMsg) tea.Cmd {
	if p := m.overlay(); p != nil {
		return p.mouse(m, msg)
	}
	cols := m.columns()
	// A position off every column, as a wheel without one may report, goes to the last.
	i := slices.IndexFunc(cols, func(c column) bool { return msg.Mouse().X < c.x+c.w })
	if i < 0 {
		i = len(cols) - 1
	}
	return cols[i].p.mouse(m, msg)
}

// footer is the bottom line: the keys that work here, the most useful first, as many as fit
// whole.
func (m Model) footer() string {
	t := m.theme
	if m.conductor.note != "" {
		return padTo(t.Warn.Render(m.conductor.note), m.w, t.Glyphs.Ellipsis)
	}
	type hint struct{ key, what string }
	var hints []hint
	if m.palette.step != paletteClosed {
		for _, h := range m.paletteHints() {
			hints = append(hints, hint{h[0], h[1]})
		}
	} else if m.typing() {
		for _, h := range m.talkHints() {
			hints = append(hints, hint{h[0], h[1]})
		}
	} else if m.noting() {
		for _, h := range m.noteHints() {
			hints = append(hints, hint{h[0], h[1]})
		}
	} else {
		for _, b := range m.bindings() {
			if b.label != "" {
				what := b.what
				if b.act == actNext {
					what = "next"
				}
				hints = append(hints, hint{b.label, what})
			}
		}
	}
	line := ""
	for _, h := range hints {
		s := t.Key.Render(h.key) + " " + t.Muted.Render(h.what)
		if line != "" {
			s = line + "  " + s
			if ansi.StringWidth(s) > m.w {
				break
			}
		}
		line = s
	}
	return padTo(line, m.w, t.Glyphs.Ellipsis)
}

// needsYou is the items that wait on the operator.
func (m Model) needsYou() []view.Item {
	for _, g := range m.v.Groups {
		if g.Name == view.GroupNeedsYou {
			return g.Items
		}
	}
	return nil
}

// nextNeedsYou selects the item after the one on screen among those that need the operator,
// from any view; with a card open it opens that item's.
func (m *Model) nextNeedsYou() {
	items := m.needsYou()
	if len(items) == 0 {
		return
	}
	cur, carded := "", m.reading() && m.choice.focus
	switch {
	case m.reading():
		cur = m.pane.log.item
	default:
		if it, ok := m.Selected(); ok {
			cur = it.ID
		}
	}
	at := slices.IndexFunc(items, func(it view.Item) bool { return it.ID == cur })
	id := items[(at+1)%len(items)].ID
	m.help, m.choice, m.pace.open, m.whole = helpState{}, choiceCard{}, false, wholeDiff{}
	m.pane, m.detail, m.trends.open = streamPane{}, false, false
	m.leaveTalk()
	if !m.board || !m.boardSelect(id) {
		m.board = false
		m.listSelect(id)
	}
	m.reveal()
	if carded {
		m.openChoice()
	}
}
