// Package tui is the terminal UI over the state directory (docs/adr/0027-terminal-ui.md): a
// Bubbletea model that draws internal/view's read model and changes nothing itself: the
// operator's acts are `hyp` commands it runs (palette.go). Its first screen is the grouped
// activity list with a context sidebar and a key-hint line.
//
// The model is a plain value that takes messages (keys, mouse, a new View) and draws a
// string, so a test drives it without a terminal. Only Run starts a program. Nothing outside
// cmd/gh-hyperion imports this package, so a build of the rest of the binary carries none of
// its dependencies (ADR 0027, "The first UI dependency").
package tui

import (
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	zone "github.com/lrstanley/bubblezone"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The layout folds the context sidebar when the terminal is narrower than this.
const foldBelow = 80

// DefaultInterval is how often the model looks for new state when Options.Interval is zero.
const DefaultInterval = time.Second

// Source gives the model its View. *view.Loader is one.
type Source interface {
	// Reload returns the current View; changed is false when it is the one last returned.
	Reload() (v view.View, changed bool, err error)
}

// Options is what a Model is made from.
type Options struct {
	Source   Source
	Theme    Theme
	Interval time.Duration    // DefaultInterval when zero
	Now      func() time.Time // time.Now when nil
	// Lanes opens a lane's output (LaneLogs); with none, no lane's stream can be opened.
	Lanes func(item string) (*LaneLog, error)
	Dir   string // the project directory the acts run in; "." when empty
	Exec  Exec   // runs an act's hyp command; this binary when nil
	// Pace reads the pools for the pacing panel (PaceReader).
	Pace func(now time.Time) ([]PacePool, error)
	// Rex and Getenv are how the conductor is reached (conductor.go); the rex CLI and
	// os.Getenv when nil.
	Rex    Rex
	Getenv func(string) string
}

// Model is the UI's state. It is a value: Update returns the next one.
type Model struct {
	src      Source
	theme    Theme
	interval time.Duration
	now      func() time.Time
	zone     *zone.Manager
	lanes    func(item string) (*LaneLog, error)
	pane     streamPane // a lane's output in place of the main view (stream.go)

	w, h    int
	v       view.View
	haveV   bool
	loading bool
	err     error

	collapsed map[string]bool // group name -> folded
	rows      []row
	cursor    int
	top       int  // the first row drawn
	detail    bool // on a folded layout: the sidebar in place of the list
	sideOff   bool // on a wide layout: the sidebar hidden by the operator (sidebar.go)

	board bool       // the board of columns in place of the grouped list (board.go)
	bd    boardState // where the board's cursor and scrolling are

	dir     string
	exec    Exec
	palette palette    // the command palette, when open (palette.go)
	choice  choiceCard // the card of an item in Needs you, when open (cards.go)
	stale   bool       // an act finished during a read: read again after it
	pools   func(now time.Time) ([]PacePool, error)
	pace    pacePanel // the pacing panel, when open (pace.go)

	conductor conductorState // the pane beside the UI (conductor.go)
}

// row is one line of the activity list: a group header (item < 0) or one of its items.
type row struct {
	group, item int
}

type (
	viewMsg struct {
		v       view.View
		changed bool
		err     error
	}
	tickMsg time.Time
)

// New returns a Model with the cursor on the first group.
func New(o Options) Model {
	if o.Interval <= 0 {
		o.Interval = DefaultInterval
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Theme.Glyphs.Name == "" {
		o.Theme = NewTheme(PlainGlyphs())
	}
	if o.Dir == "" {
		o.Dir = "."
	}
	if o.Exec == nil {
		o.Exec = execHyp
	}
	if o.Rex == nil {
		o.Rex = execRexCLI
	}
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	return Model{
		conductor: conductorState{rex: o.Rex, getenv: o.Getenv},
		dir:       o.Dir, exec: o.Exec, pools: o.Pace,
		src: o.Source, lanes: o.Lanes, theme: o.Theme, interval: o.Interval, now: o.Now,
		zone: zone.New(), w: 80, h: 24, collapsed: map[string]bool{},
	}
}

// Close releases the mouse-zone worker. Run calls it; a test may.
func (m Model) Close() { m.zone.Close() }

// Init loads the first View and starts the clock.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.reload(), m.tick())
}

func (m Model) tick() tea.Cmd {
	return tea.Tick(m.interval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) reload() tea.Cmd {
	src := m.src
	if src == nil {
		return nil
	}
	return func() tea.Msg {
		v, changed, err := src.Reload()
		return viewMsg{v: v, changed: changed, err: err}
	}
}

// Update takes one message.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.reveal()
	case viewMsg:
		m.loading = false
		m.err = msg.err
		if msg.err == nil && (msg.changed || !m.haveV) {
			m.setView(msg.v)
		}
		m.refreshChoice()
		if m.stale {
			m.stale = false
			cmd := m.reload()
			m.loading = cmd != nil
			return m, cmd
		}
	case actMsg:
		m.pace.touched = m.pace.touched && msg.err != nil // a refused act keeps what was set
		act := m.takeAct(msg)
		return m, tea.Batch(act, m.readPace())
	case conductorMsg:
		m.conductor.busy, m.conductor.note = false, msg.note
	case paceMsg:
		m.takePace(msg)
	case paceSimMsg:
		m.takeSim(msg)
	case laneMsg:
		m.takeStream(msg)
	case tickMsg:
		lane := tea.Batch(m.pollStream(), m.pollPace())
		if m.loading {
			return m, tea.Batch(lane, m.tick())
		}
		cmd := m.reload()
		m.loading = cmd != nil
		return m, tea.Batch(cmd, lane, m.tick())
	case tea.KeyMsg:
		return m.key(msg)
	case tea.MouseMsg:
		return m, m.mouse(msg)
	}
	return m, nil
}

func (m Model) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.conductor.note = ""
	if m.palette.step != paletteClosed {
		return m.paletteKey(msg)
	}
	if m.choice.item != "" {
		return m.choiceKey(msg)
	}
	if m.pace.open {
		return m.paceKey(msg)
	}
	switch msg.String() {
	case "c", "a":
		cmd := m.openConductor(msg.String() == "a")
		return m, cmd
	case "p":
		cmd := m.openPace()
		return m, cmd
	case "ctrl+p":
		m.openPalette()
		return m, nil
	case "b":
		m.pane = streamPane{}
		m.toggleBoard()
		return m, nil
	case "s":
		m.toggleSidebar()
		return m, nil
	}
	if m.pane.log != nil {
		return m.streamKey(msg)
	}
	if msg.String() == "enter" {
		if m.openChoice() {
			return m, nil
		}
		if cmd, ok := m.openStream(); ok {
			return m, cmd
		}
	}
	if m.board {
		return m.boardKey(msg)
	}
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "up", "k":
		m.move(-1)
	case "down", "j", "ctrl+n":
		m.move(1)
	case "pgup", "ctrl+u":
		m.move(-m.listHeight())
	case "pgdown", "ctrl+d":
		m.move(m.listHeight())
	case "home", "g":
		m.moveTo(0)
	case "end", "G":
		m.moveTo(len(m.rows) - 1)
	case "enter", " ":
		m.toggleAtCursor()
	case "left", "h":
		m.fold(true)
	case "right", "l":
		m.fold(false)
	case "tab":
		m.detail = !m.detail
	case "esc":
		m.detail = false
	}
	return m, nil
}

func (m *Model) mouse(msg tea.MouseMsg) tea.Cmd {
	if m.palette.step != paletteClosed {
		return nil // nothing under the palette is on screen to hit
	}
	if m.choice.item != "" {
		m.choiceMouse(msg)
		return nil
	}
	if m.pace.open {
		return m.paceMouse(msg)
	}
	if m.pane.log != nil {
		switch {
		case msg.Button == tea.MouseButtonWheelUp && msg.Action == tea.MouseActionPress:
			m.scrollStream(1)
		case msg.Button == tea.MouseButtonWheelDown && msg.Action == tea.MouseActionPress:
			m.scrollStream(-1)
		}
		return nil
	}
	if m.board {
		hidden := m.folded() && m.detail // the sidebar covers the cards
		m.boardMouse(msg)
		if !hidden && msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress && m.onBoardCursor(msg) {
			m.openChoice()
		}
		return nil
	}
	switch {
	case msg.Button == tea.MouseButtonWheelUp && msg.Action == tea.MouseActionPress:
		m.move(-1)
	case msg.Button == tea.MouseButtonWheelDown && msg.Action == tea.MouseActionPress:
		m.move(1)
	case msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress:
		if m.folded() && m.detail {
			return nil // the sidebar fills the screen: no row to hit
		}
		for i := range m.rows {
			z := m.zone.Get(rowID(i))
			if z == nil || !z.InBounds(msg) {
				continue
			}
			again := m.cursor == i
			m.cursor = i
			m.reveal()
			if m.rows[i].item < 0 {
				m.toggleAtCursor()
			} else if again { // a click on the selected item opens it, as enter does
				if m.openChoice() {
					return nil
				}
				cmd, _ := m.openStream()
				return cmd
			}
			return nil
		}
	}
	return nil
}

func rowID(i int) string { return fmt.Sprintf("row-%d", i) }

// setView takes a new View, keeping the cursor on the same group or item when it is still
// there.
func (m *Model) setView(v view.View) {
	key, bid := m.cursorKey(), m.boardCursorID()
	m.v, m.haveV = v, true
	m.boardSettle(bid)
	m.buildRows()
	m.cursor = 0
	for i := range m.rows {
		if m.keyOf(m.rows[i]) == key {
			m.cursor = i
			break
		}
	}
	m.reveal()
}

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

// reveal scrolls the list so the cursor is on screen.
func (m *Model) reveal() {
	if m.board {
		m.revealBoard()
		return
	}
	h := m.listHeight()
	if m.cursor < m.top {
		m.top = m.cursor
	}
	if m.cursor >= m.top+h {
		m.top = m.cursor - h + 1
	}
	m.top = max(0, min(m.top, max(0, len(m.rows)-h)))
}

// listHeight is the lines the list has: all but the header and the hint line.
func (m Model) listHeight() int { return max(1, m.h-2) }

// folded says whether the layout has folded the sidebar away.
func (m Model) folded() bool { return m.w < foldBelow }

// Collapsed says whether the named group is folded.
func (m Model) Collapsed(group string) bool { return m.collapsed[group] }

// Selected is the item under the cursor, and false when the cursor is on a group header (or
// there is nothing).
func (m Model) Selected() (view.Item, bool) {
	if m.board {
		return m.boardSelected()
	}
	if m.cursor >= len(m.rows) || m.rows[m.cursor].item < 0 {
		return view.Item{}, false
	}
	r := m.rows[m.cursor]
	return m.v.Groups[r.group].Items[r.item], true
}

// SelectedGroup is the group the cursor is in.
func (m Model) SelectedGroup() (view.Group, bool) {
	if m.board {
		return m.boardGroup()
	}
	if m.cursor >= len(m.rows) {
		return view.Group{}, false
	}
	return m.v.Groups[m.rows[m.cursor].group], true
}

// View draws the screen.
func (m Model) View() string {
	if m.palette.step != paletteClosed {
		return m.zone.Scan(m.frame(m.header(), fit(m.paletteLines(), m.w, m.listHeight()), m.footer()))
	}
	if m.choice.item != "" {
		return m.zone.Scan(m.frame(m.header(), fit(m.choiceLines(), m.w, m.listHeight()), m.footer()))
	}
	if m.pace.open {
		return m.zone.Scan(m.frame(m.header(), fit(m.paceLines(), m.w, m.listHeight()), m.footer()))
	}
	if !m.haveV {
		msg := "reading the state directory" + m.theme.Glyphs.Ellipsis
		if m.err != nil {
			msg = "cannot read the state directory: " + m.err.Error()
		}
		return m.zone.Scan(m.frame(m.header(), fit([]string{msg}, m.w, m.listHeight()), m.footer()))
	}
	var body string
	switch {
	case m.folded() && m.detail:
		body = fit(m.sidebar(m.w-1), m.w, m.listHeight())
	case !m.sidebarOn():
		body = fit(m.main(m.w), m.w, m.listHeight())
	default:
		sw := m.sidebarWidth()
		lw := m.w - sw - 1
		rule := m.theme.Rule.Render(strings.TrimSuffix(strings.Repeat(m.theme.Glyphs.Rule+"\n", m.listHeight()), "\n"))
		body = lipgloss.JoinHorizontal(lipgloss.Top,
			fit(m.main(lw), lw, m.listHeight()), rule, fit(m.sidebar(sw-1), sw, m.listHeight()))
	}
	return m.zone.Scan(m.frame(m.header(), body, m.footer()))
}

func (m Model) frame(header, body, footer string) string {
	return header + "\n" + body + "\n" + footer
}

func (m Model) header() string {
	t := m.theme
	parts := []string{t.Title.Render("hyp ui")}
	if m.haveV {
		parts = append(parts, m.v.Project)
		parts = append(parts, m.snapshotNote())
		switch {
		case m.v.Foreman.Halted != nil:
			parts = append(parts, t.Alarm.Render(t.Glyphs.Alarm+" foreman halted"))
		case m.v.Foreman.Paused != nil:
			parts = append(parts, t.Warn.Render("foreman paused"))
		}
	}
	if m.err != nil {
		parts = append(parts, t.Alarm.Render("reload: "+m.err.Error()))
	}
	return padTo(strings.Join(parts, t.Muted.Render("  ")), m.w, t.Glyphs.Ellipsis)
}

// snapshotNote says how old the GitHub facts on screen are (ADR 0027, rule 2). A snapshot older
// than the stale limit is drawn as stale, and none at all says the foreman has not run.
func (m Model) snapshotNote() string {
	t, s := m.theme, m.v.Snapshot
	if !s.Present {
		return t.Warn.Render(t.Glyphs.Stale + " no snapshot: the foreman has not run")
	}
	age := s.Age
	if !s.Taken.IsZero() {
		age = m.now().Sub(s.Taken)
	}
	if s.Stale || age > view.DefaultStaleAfter {
		return t.Warn.Render(t.Glyphs.Stale + " stale: snapshot " + formatAge(age) + " old")
	}
	return t.Muted.Render("snapshot " + formatAge(age) + " old")
}

func (m Model) footer() string {
	t := m.theme
	type hint struct{ key, what string }
	hints := []hint{{t.Glyphs.Move, "select"}, {"enter", "fold"}, {"b", "board"}}
	if m.board {
		hints = []hint{{t.Glyphs.Move, "select"}, {"enter", "open"}, {"b", "list"}}
	}
	if it, ok := m.Selected(); ok && m.streamable(it) {
		hints[1].what = "stream"
	}
	if it, ok := m.Selected(); ok && m.lanes != nil && it.Status == view.GroupNeedsYou {
		hints[1].what = "card"
	}
	if m.pane.log != nil {
		hints = []hint{{t.Glyphs.Move, "scroll"}, {"G", "follow"}, {"esc", "back"}}
	}
	if m.folded() {
		hints = append(hints, hint{"tab", "details"}) // s does the same; the line has room for one
	} else {
		hints = append(hints, hint{"s", "sidebar"})
	}
	hints = append(hints, hint{"q", "quit"}, hint{"ctrl+p", "acts"}, hint{"p", "pacing"},
		hint{"c", "conductor"}, hint{"a", "ask the conductor"})
	if m.pace.open && m.palette.step == paletteClosed {
		hints = nil
		for _, h := range m.paceHints() {
			hints = append(hints, hint{h[0], h[1]})
		}
	}
	if m.choice.item != "" && m.palette.step == paletteClosed {
		hints = nil
		for _, h := range m.choiceHints() {
			hints = append(hints, hint{h[0], h[1]})
		}
	}
	if m.palette.step != paletteClosed {
		hints = nil
		for _, h := range m.paletteHints() {
			hints = append(hints, hint{h[0], h[1]})
		}
	}
	if m.conductor.note != "" {
		return padTo(t.Warn.Render(m.conductor.note), m.w, t.Glyphs.Ellipsis)
	}
	var b []string
	for _, h := range hints {
		b = append(b, t.Key.Render(h.key)+" "+t.Muted.Render(h.what))
	}
	return padTo(strings.Join(b, "  "), m.w, t.Glyphs.Ellipsis)
}

// list draws the visible rows of the activity list, each marked as a mouse zone.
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
	name := it.Ref
	if name == "" {
		name = it.ID
	}
	left := cur + "    " + name + " " + it.Title
	right := itemMeta(it)
	if lw := ansi.StringWidth(left); right != "" && lw+ansi.StringWidth(right)+2 > w {
		left = ansi.Truncate(left, max(0, w-ansi.StringWidth(right)-2), t.Glyphs.Ellipsis)
		if w < ansi.StringWidth(right)+10 {
			right = "" // no room for both: the title matters more
			left = ansi.Truncate(cur+"    "+name+" "+it.Title, w, t.Glyphs.Ellipsis)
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

func orElse(s, d string) string {
	if s != "" {
		return s
	}
	return d
}

// fit makes lines exactly h lines of exactly w cells, as a block that can sit beside another.
func fit(lines []string, w, h int) string {
	out := make([]string, h)
	for i := range out {
		if i < len(lines) {
			out[i] = padTo(lines[i], w, "")
		} else {
			out[i] = strings.Repeat(" ", w)
		}
	}
	return strings.Join(out, "\n")
}

// padTo cuts s to w cells and fills it with spaces to w.
func padTo(s string, w int, tail string) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, tail)
	if n := w - ansi.StringWidth(s); n > 0 {
		s += strings.Repeat(" ", n)
	}
	return s
}

// formatAge is a duration as one short unit: 42s, 7m, 3h, 2d.
func formatAge(d time.Duration) string {
	d = max(d, 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}
