package tui

import (
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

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

	bodyTop = 2 // the screen's line at which the body starts: the top line and an empty one
)

// column is one pane's place: w cells from x, the empty ones at its sides counted in, all on one
// surface. The pane draws only what is between them.
type column struct {
	p           pane
	x, w        int
	left, right int
	on          Colour
	rule        bool // a line at its left edge, in the first of its empty cells
}

func (c column) inner() int { return max(1, c.w-c.left-c.right) }

// margins are the empty cells beside the conversation: fewer where it is alone on the screen.
func (m Model) margins() (left, right int) {
	if m.sideBySide() {
		return 3, 3
	}
	return 1, 2
}

// teleBeside says whether the telemetry has its own column; swapped, whether it was swapped
// in where there is no room for one.
func (m Model) teleBeside() bool {
	if m.board && !m.entered() { // the board has the whole width until asked
		return m.w >= threeFrom && m.bd.side && !m.trends.open && !m.set.open
	}
	return m.w >= threeFrom && !m.sideOff && !m.trends.open && !m.set.open
}
func (m Model) swapped() bool { return m.w < threeFrom && m.detail }

// entered says whether the operator is in a lane's conversation, on screen or under the
// telemetry. Until they leave it, it is what is selected.
func (m Model) entered() bool { return m.pane.focus && m.pane.log != nil }

// reading says whether the keys go to that conversation: no telemetry covers it.
func (m Model) reading() bool { return m.entered() && !m.swapped() }

// sideBySide says whether the lane list and the conversation are both on screen.
func (m Model) sideBySide() bool {
	return !m.board && !m.trends.open && !m.set.open && !m.onMap() && m.w >= twoFrom
}

// mainWidth is the width the conversation is drawn at, or the board or the map where that is on
// screen.
func (m Model) mainWidth() int {
	w := m.w
	if m.sideBySide() {
		w -= listCols
	}
	if m.teleBeside() {
		w -= teleCols
	}
	if (m.board || m.onMap()) && !m.entered() {
		return w
	}
	left, right := m.margins()
	return max(1, w-left-right)
}

// columns is what the body holds, left to right. The lists beside the conversation are on
// panels; it and the views that fill the screen are on the background.
func (m Model) columns() []column {
	c := m.theme.Colours
	left, right := m.margins()
	main := column{p: laneListView{}, left: 1, right: 1, on: c.Panel}
	switch {
	case m.trends.open:
		main = column{p: trendsView{}, on: c.Background}
	case m.set.open:
		main = column{p: settingsView{}, on: c.Background}
	case m.swapped():
		main = column{p: telemetryView{}, left: 2, right: 2, on: c.Panel}
		if m.talkChosen() {
			main.p = talkSide{}
		}
	case m.entered():
		main = column{p: conversationView{}, left: left, right: right, on: c.Background}
	case m.board:
		main = column{p: kanbanView{}, on: c.Background}
	case m.onMap():
		main = column{p: mapView{}, on: c.Background}
	}
	var side pane = telemetryView{}
	if m.onTalk() {
		main, side = column{p: talkView{}, left: left, right: right, on: c.Background}, talkSide{}
	}
	var out []column
	x := 0
	add := func(c column, w int) {
		c.x, c.w = x, w
		out = append(out, c)
		x += w
	}
	if m.sideBySide() {
		add(column{p: laneListView{}, left: 1, right: 1, on: c.Panel}, listCols)
		if !m.swapped() && !m.onTalk() {
			main = column{p: conversationView{}, left: left, right: right, on: c.Background}
		}
		main.rule = true
	}
	w := m.w - x
	if m.teleBeside() {
		w -= teleCols
	}
	add(main, w)
	if m.teleBeside() {
		add(column{p: side, left: 2, right: 2, on: c.Panel, rule: true}, teleCols)
	}
	return out
}

// draw is a column's lines, h high.
func (m Model) draw(c column, h int) []string {
	t := m.theme
	out := t.panel(c.p.lines(m, c.inner()), c.inner(), h, c.on)
	edge := t.fill(c.left, c.on)
	if c.rule {
		edge = t.border(t.Glyphs.Edge).draw(c.on) + t.fill(c.left-1, c.on)
	}
	for i := range out {
		out[i] = edge + out[i] + t.fill(c.right, c.on)
	}
	return out
}

func (m Model) View() tea.View {
	screen, cursor := m.screen()
	v := tea.NewView(screen)
	v.AltScreen, v.MouseMode, v.Cursor = true, tea.MouseModeCellMotion, cursor
	v.ReportFocus = m.chart.motion.on // a merge is shown again to one who was away (mapnews.go)
	return v
}

// body is the lines between the top line and the bottom one.
func (m Model) body() []string {
	h := m.listHeight()
	on := m.theme.Colours.Background
	var cols []column
	switch p := m.overlay(); {
	case p != nil:
		if _, ok := p.(foremanView); ok {
			on = m.theme.Colours.Panel
		}
		cols = []column{{p: p, w: m.w, left: 1, right: 1, on: on}}
	case !m.haveV:
		cols = []column{{p: loadingView{}, w: m.w, left: 1, right: 1, on: on}}
	default:
		cols = m.columns()
	}
	body := make([]string, h)
	for _, c := range cols {
		for i, l := range m.draw(c, h) {
			body[i] += l
		}
	}
	return body
}

// screen draws it, and finds the cursor when a text box has the keys.
func (m Model) screen() (string, *tea.Cursor) {
	top := m.topLine() + "\n" + m.theme.fill(m.w, m.theme.Colours.Background)
	// The marks go before the zones are read: bubblezone would count them as text.
	screen, cursor := takeCursor(dropAsks(top + "\n" + strings.Join(m.body(), "\n") + "\n" + m.footer()))
	return m.zone.Scan(screen), cursor
}

// coveredView is the telemetry swapped in over a conversation the operator is in: the keys go
// back to it, and choose nothing under it.
type coveredView struct{ telemetryView }

func (coveredView) does(_ Model, a action) string {
	if a == actOpen {
		return "back"
	}
	return ""
}

func (coveredView) run(m *Model, _ action, _ string) tea.Cmd {
	m.detail = false
	return nil
}

func (coveredView) hinted(Model) []named {
	return []named{{act: actBack, what: "back to the conversation"}, {act: actCommands}}
}

// mouse gives the message to the view under the pointer. A click on the top or the bottom line is
// that line's own (topline.go, footClick): no view under it sees one.
func (m *Model) mouse(msg tea.MouseMsg) tea.Cmd {
	if _, click := msg.(tea.MouseClickMsg); click {
		switch msg.Mouse().Y {
		case 0:
			return m.topClick(msg.Mouse())
		case bodyTop + m.listHeight():
			return m.footClick(msg.Mouse())
		}
	}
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

// loadingView is the body before the first View.
type loadingView struct{ laneListView }

func (loadingView) mouse(*Model, tea.MouseMsg) tea.Cmd { return nil }

func (loadingView) lines(m Model, w int) []string {
	msg := "Reading the state directory" + m.theme.Glyphs.Ellipsis
	if m.err != nil {
		msg = "Cannot read the state directory: " + m.err.Error()
	}
	return []string{m.theme.line(w, m.theme.Colours.Background, []seg{m.theme.text(msg)}, nil)}
}

// hinter is a pane that says which of its actions the bottom line names, the most useful first;
// ? lists them all. A pane that does not has every one with a label named, in the key table's
// order.
type hinter interface{ hinted(m Model) []named }

// named is an action the bottom line names, if it does something here. key and what replace the
// words of the key table and of the pane's does.
type named struct {
	act       action
	key, what string
}

// hint is a key and what it does here.
type hint struct{ key, what string }

// hints is what the bottom line names.
func (m Model) hints() []hint {
	var out []hint
	own := func(pairs [][2]string) []hint {
		for _, p := range pairs {
			out = append(out, hint{p[0], p[1]})
		}
		return out
	}
	switch {
	case m.palette.step != paletteClosed:
		return own(m.paletteHints())
	case m.typing():
		return own(m.talkHints())
	case m.noting():
		return own(m.noteHints())
	case m.overlay() == pane(settingEditView{}):
		return own(m.settingEditHints())
	case m.searching():
		return own(m.searchHints())
	}
	all := m.bindings()
	add := func(b bound, n named) {
		what := b.what
		switch narrow := m.w < twoFrom; {
		case b.act == actNext && narrow:
			what = "next"
		case b.act == actNext:
			what = "next that needs you"
		case b.act == actCommands && narrow:
			what = "commands"
		case b.act == actCommands:
			what = "all commands"
		}
		out = append(out, hint{orElse(n.key, b.label), orElse(n.what, what)})
	}
	p, ok := m.focused().(hinter)
	if !ok {
		for _, b := range all {
			if b.label != "" {
				add(b, named{})
			}
		}
		return out
	}
	for _, n := range p.hinted(m) {
		// A row with no label is a second key of its action: the row that names one is hinted.
		if i := slices.IndexFunc(all, func(b bound) bool { return b.act == n.act && (n.key != "" || b.label != "") }); i >= 0 {
			add(all[i], n)
		}
	}
	return out
}

// footHint is a hint as the bottom line draws it: in the cells from x up to end.
type footHint struct {
	hint
	x, end int
}

// versionPart is the build's version at the end of the bottom line, nil on a terminal that needs the
// room for the keys: ? has it there.
func (m Model) versionPart() []seg {
	if m.version == "" || m.w < twoFrom {
		return nil
	}
	return []seg{m.theme.dim(m.version + " ")}
}

// footHints is the hints the bottom line has room for, the first always, and where each is.
func (m Model) footHints() []footHint {
	var out []footHint
	room := m.w
	if v := segsWidth(m.versionPart()); v > 0 {
		room -= v + 3
	}
	x := 1 // after the empty cell
	for i, h := range m.hints() {
		w := segsWidth(m.hintSegs(h))
		if i > 0 {
			x += 3 // the gap
			if x+w > room {
				break
			}
		}
		out = append(out, footHint{h, x, x + w})
		x += w
	}
	return out
}

func (m Model) hintSegs(h hint) []seg {
	return []seg{m.theme.bold(h.key), m.theme.dim(" " + h.what)}
}

// footer is the bottom line: the keys that work here, the most useful first, as many as fit
// whole.
func (m Model) footer() string {
	t, on := m.theme, m.theme.Colours.Panel
	if m.conductor.note != "" {
		return t.line(m.w, on, []seg{t.bold(" " + m.conductor.note)}, m.versionPart())
	}
	line := []seg{t.dim(" ")}
	for i, h := range m.footHints() {
		if i > 0 {
			line = append(line, t.dim("   "))
		}
		line = append(line, m.hintSegs(h.hint)...)
	}
	return t.line(m.w, on, line, m.versionPart())
}

// footClick presses the key of the hint clicked, so that it does what the key does there. A hint
// of several keys takes no click, and nor does the rest of the line.
func (m *Model) footClick(at tea.Mouse) tea.Cmd {
	if at.Button != tea.MouseLeft || m.conductor.note != "" {
		return nil
	}
	hints := m.footHints()
	i := slices.IndexFunc(hints, func(h footHint) bool { return at.X >= h.x && at.X < h.end })
	if i < 0 {
		return nil
	}
	press, ok := hintPress(hints[i].key)
	// A yes changes the line under the pointer: the second click of a double one must not press
	// what has just come there.
	if !ok || m.now().Sub(m.footYes) < m.settle {
		return nil
	}
	armed := m.talk.arm
	if strings.EqualFold(hints[i].key, "y") || strings.EqualFold(armed.key, "y") && press.Code == tea.KeyEnter {
		m.footYes = m.now()
	}
	next, cmd := m.key(press)
	*m = next.(Model)
	if m.talk.arm != armed && m.talk.arm.key != "" {
		m.talk.arm.clicked = true // a click types nothing
	}
	return cmd
}

// hintPress is the press of the key a hint names, false when it names none or several.
func hintPress(name string) (tea.KeyPressMsg, bool) {
	switch name {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}, true
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}, true
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}, true
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, true
	}
	key, ctrl := strings.CutPrefix(name, "ctrl+")
	r, n := utf8.DecodeRuneInString(key)
	switch {
	case n == 0 || n != len(key):
		return tea.KeyPressMsg{}, false
	case ctrl:
		return tea.KeyPressMsg{Code: r, Mod: tea.ModCtrl}, true
	}
	return tea.KeyPressMsg{Code: r, Text: key}, true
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

// nextNeedsYou selects the item after the one on screen among those that are blocked or to review,
// from any view; with a card open it opens that item's.
func (m *Model) nextNeedsYou() {
	items := m.needing()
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
	m.fm = foremanPanel{}
	m.pane, m.detail, m.trends.open, m.set.open = streamPane{}, false, false, false
	m.leaveTalk()
	if !m.board || !m.boardSelect(id) {
		m.board = false
		m.listSelect(id)
		m.chart.sel = id
	}
	m.reveal()
	if carded {
		m.openChoice()
	}
}
