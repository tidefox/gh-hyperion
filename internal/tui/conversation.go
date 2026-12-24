package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The conversation: a lane's output, as stream.go reads it. Beside the lane list it follows
// the selection; enter moves the keys to it, and where there is room for one column only it is
// on screen only then.

// streamPane is the model's state for it. There is one when log is not nil.
type streamPane struct {
	log   *LaneLog
	name  string // the item's reference
	out   LaneOutput
	err   error
	read  bool // out has been read at least once
	focus bool // the operator entered it: the keys scroll it

	entries []entry         // out's blocks as they are drawn at the detail level (blocks.go)
	held    bool            // scrolled up: top stays on screen; else the end is followed
	top     spot            // the first line on screen, while held
	sel     string          // the key of the selected line that opens, "" for none
	toggled map[string]bool // the lines the operator opened or closed, against the level's own
	cache   *lineCache
}

type laneMsg struct {
	log *LaneLog
	out LaneOutput
	err error
}

// streamable says whether the item has a conversation: it holds a lane, or waits on the
// operator and so has a card to show.
func (m Model) streamable(it view.Item) bool {
	return m.lanes != nil && (it.Lane != "" || it.Status == view.GroupNeedsYou)
}

// openStream enters the lane of the selected item, when it has one. Update reads what is new.
func (m *Model) openStream() (tea.Cmd, bool) {
	it, ok := m.Selected()
	if !ok || !m.streamable(it) {
		return nil, false
	}
	m.detail = false
	if m.pane.log != nil && m.pane.log.item == it.ID && m.pane.read { // already beside the list
		m.pane.focus = true
		return nil, true
	}
	log, err := m.lanes(it.ID)
	if err != nil {
		m.err = err
		return nil, true
	}
	m.pane = newStreamPane(log, it)
	m.pane.focus = true
	return nil, true
}

// follow keeps the conversation beside the list on the selected item. One the operator has
// entered stays where it is, and the cursor on its item.
func (m *Model) follow() {
	if m.entered() {
		at := slices.IndexFunc(m.rows, func(r row) bool { return m.keyOf(r) == "i:"+m.pane.log.item })
		if !m.board && at >= 0 && at != m.cursor {
			m.cursor = at
			m.reveal()
		}
		return
	}
	it, ok := m.Selected()
	if !ok || !m.sideBySide() || !m.streamable(it) {
		m.pane = streamPane{}
		return
	}
	if m.pane.log != nil && m.pane.log.item == it.ID {
		return
	}
	log, err := m.lanes(it.ID)
	if err != nil {
		m.pane, m.err = streamPane{}, err
		return
	}
	m.pane = newStreamPane(log, it)
}

// leaveStream gives the keys back to the view the conversation was entered from.
func (m *Model) leaveStream() {
	m.pane.focus, m.pane.held, m.pane.sel, m.detail = false, false, "", false
	if !m.sideBySide() {
		m.pane = streamPane{}
	}
	m.reveal()
}

// pollStream reads the open lane. While a read runs another does nothing: the log takes one at a
// time, and the clock asks again.
func (m *Model) pollStream() tea.Cmd {
	log := m.pane.log
	if log == nil {
		return nil
	}
	return func() tea.Msg {
		if !log.busy.CompareAndSwap(false, true) {
			return nil
		}
		defer log.busy.Store(false)
		out, err := log.Poll()
		return laneMsg{log: log, out: out, err: err}
	}
}

// takeStream takes a read's result. Scrolled up, the same lines stay on screen as more arrive.
func (m *Model) takeStream(msg laneMsg) {
	if msg.log != m.pane.log {
		return // a pane since closed
	}
	m.pane.err = msg.err
	if msg.err != nil {
		return
	}
	if msg.out.Gen != m.pane.out.Gen { // another stream: what was held is gone
		m.pane.held, m.pane.sel = false, ""
		m.pane.toggled, m.pane.cache = map[string]bool{}, &lineCache{}
	}
	m.pane.out, m.pane.read = msg.out, true
	m.regroup()
}

type conversationView struct{}

func (conversationView) lines(m Model, w int) []string {
	if m.pane.log != nil {
		return m.streamView(w)
	}
	why := "Select an item in a lane to read its work."
	if it, ok := m.Selected(); ok && m.opens(it) == "card" {
		why = "This waits for you: enter opens its card."
	}
	t := m.theme
	return []string{"", t.line(w, t.Colours.Background, []seg{t.second(why)}, nil)}
}

func (conversationView) own(Model) []binding {
	return []binding{
		{actNote, []string{"m"}, "m"},
		{actDetail, []string{"v"}, "v"},
		{actBottom, []string{"end", "G"}, "G"},
		{actBack, []string{"esc"}, "esc"},
		{actBack, []string{"left", "h"}, ""},
	}
}

// hinted is the line of keys: alone on a narrow screen, the ways to the other views.
func (conversationView) hinted(m Model) []named {
	if m.w < twoFrom {
		return []named{{act: actBack, what: strings.ToLower(m.from())}, {act: actTelemetry}, {act: actDiff}, {act: actNext}, {act: actCommands}}
	}
	return []named{{act: actMove}, {act: actOpen}, {act: actDetail}, {act: actDiff}, {act: actNote}, {act: actBack}, {act: actNext}, {act: actCommands}}
}

func (conversationView) does(m Model, a action) string {
	switch a {
	case actMove:
		return "scroll"
	case actPage:
		return "page"
	case actTop:
		return "start"
	case actBottom:
		return "follow"
	case actBack:
		return "back"
	case actDetail:
		return "detail"
	case actNote:
		if m.noteable() {
			return "note"
		}
	case actOpen:
		it, ok := m.Selected()
		card := ok && m.opens(it) == "card"
		switch {
		case m.selected() != "":
			return "open"
		case card:
			return "card"
		case m.lastOpenable() != "":
			return "open"
		}
	}
	return ""
}

func (conversationView) run(m *Model, a action, key string) tea.Cmd {
	d := -1
	if back1(key) {
		d = 1
	}
	switch a {
	case actMove:
		m.moveStream(d)
	case actPage:
		m.scrollStream(d * (m.listHeight() - 1))
	case actTop:
		m.scrollStart()
	case actBottom:
		m.pane.held, m.pane.sel = false, ""
	case actDetail:
		m.level = (m.level + 1) % detailLevels
		m.regroup()
	case actBack:
		m.leaveStream()
	case actNote:
		m.enterNote()
	case actOpen:
		it, ok := m.Selected()
		switch sel := m.selected(); {
		case sel != "":
			m.toggle(sel)
		case ok && m.opens(it) == "card":
			m.openChoice()
		default:
			m.toggle(m.lastOpenable())
		}
	}
	return nil
}

func (conversationView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	if m.pane.log == nil {
		return nil
	}
	switch mouse := msg.Mouse(); mouse.Button {
	case tea.MouseWheelUp:
		m.scrollStream(1)
	case tea.MouseWheelDown:
		m.scrollStream(-1)
	case tea.MouseLeft:
		switch {
		case m.over(msg, zoneDetail) && m.sideBySide():
			return conversationView{}.run(m, actDetail, "")
		case m.over(msg, zoneBack) && !m.sideBySide():
			m.leaveStream()
			return nil
		}
		if !m.clickNote(mouse.Y) {
			m.clickStream(mouse.Y)
		}
	}
	return nil
}

// The mouse zones of the head: the detail level, and the way back.
const (
	zoneDetail = "conversation-detail"
	zoneBack   = "conversation-back"
)

// shortBody is the body's height under which the head gives up its empty lines.
const shortBody = 16

// headLines is what stands above the conversation at w cells: an empty line, the title, a line
// for what is wrong or unusual, empty when nothing is, the path when it is known, and a rule.
func (m Model) headLines(w int) []string {
	title, path := m.titleLine(w), m.pathLine(w)
	t, on := m.theme, m.theme.Colours.Background
	var note []seg
	for _, s := range m.headNotes() {
		if note != nil {
			note = append(note, t.text("   "))
		}
		note = append(note, s)
	}
	if m.listHeight() < shortBody {
		if note != nil || path == "" {
			path = t.line(w, on, note, nil)
		}
		return []string{title, path}
	}
	out := []string{"", title, t.line(w, on, note, nil)}
	if path != "" {
		out = append(out, path)
	}
	return append(out, t.line(w, on, []seg{t.border(strings.Repeat(t.Glyphs.Line, w))}, nil))
}

// titleLine is the item's title and number. Beside the list it ends in the detail level; where
// the conversation has the screen to itself it begins with the way back, and ends in what the
// item has cost and taken.
func (m Model) titleLine(w int) string {
	t, on := m.theme, m.theme.Colours.Background
	it := m.viewItem(m.pane.log.item)
	name, number := clean(it.Title), clean(shortRef(it))
	switch {
	case name == "":
		name, number = clean(m.pane.name), ""
	case it.Ref == "": // a draft has no number
		number = ""
	}
	zone, back := zoneDetail, ""
	var end string
	if m.sideBySide() {
		name += " "
		end = m.level.String() + " " + t.Glyphs.Expanded
	} else {
		zone, back = "", t.Glyphs.Back+" "+m.from()
		end = m.spentLine(it)
	}
	// The title gives way to the rest of the line, down to its first words.
	if ansi.StringWidth(back)+3+20+ansi.StringWidth(number+end)+2 > w {
		end = ""
	}
	room := w - ansi.StringWidth(number) - 1
	if back != "" {
		room -= ansi.StringWidth(back) + 3
	}
	if end != "" {
		room -= ansi.StringWidth(end) + 1
	}
	out := ""
	used := 0
	if back != "" {
		out = m.zone.Mark(zoneBack, t.second(back).draw(on)) + t.fill(3, on)
		used = ansi.StringWidth(back) + 3
	}
	left := append(t.cutSegs([]seg{t.bold(name)}, max(1, room)), t.text(" "), t.second(number).strong())
	out += t.line(max(0, w-used-ansi.StringWidth(end)), on, left, nil)
	if zone != "" && end != "" {
		return out + m.zone.Mark(zone, t.second(end).draw(on))
	}
	return out + t.second(end).draw(on)
}

// from is the view the conversation was entered from.
func (m Model) from() string {
	if m.board {
		return "Board"
	}
	if m.onMap() {
		return "Map"
	}
	return "Lanes"
}

// spentLine is what the item's run has cost and how long it has taken, as far as is known. A
// cost measured a while ago says so.
func (m Model) spentLine(it view.Item) string {
	r := it.Telemetry
	if r == nil {
		return ""
	}
	var parts []string
	if r.CostUSD > 0 {
		cost := fmt.Sprintf("$%.2f", r.CostUSD)
		if age := m.now().Sub(r.MeasuredAt); !r.MeasuredAt.IsZero() && age > view.DefaultStaleAfter {
			cost += ", " + formatAge(age) + " old"
		}
		parts = append(parts, cost)
	}
	if !r.Claimed.IsZero() {
		end := m.now()
		if !r.Closed.IsZero() {
			end = r.Closed
		}
		parts = append(parts, formatAge(end.Sub(r.Claimed)))
	}
	return strings.Join(parts, "   ")
}

// headNotes is what the operator must know of the conversation itself: that it cannot be read,
// that its end is not on screen, that the lane has stopped giving signs, and, where the title has
// no room for it, a detail level that is not the usual one.
func (m Model) headNotes() (out []seg) {
	t := m.theme
	if m.pane.err != nil {
		out = append(out, t.red("cannot read the lane: "+clean(m.pane.err.Error())))
	}
	if m.pane.held {
		out = append(out, t.bold("scrolled up, G follows"))
	}
	if s := m.silence(); s != "" {
		out = append(out, t.bold(s))
	}
	if !m.sideBySide() && m.level != detailNormal {
		out = append(out, t.second(m.level.String()))
	}
	return out
}

// silence says that a lane that should be at work has given no sign of it for a while, or none at
// all: no heartbeat, and nothing new in its stream.
func (m Model) silence() string {
	o := m.pane.out
	if !m.pane.read || m.viewItem(m.pane.log.item).Status != statusWorking || foreman.Operator(o.Journal) {
		return ""
	}
	if _, words := m.closing(); words != "" {
		return "" // it waits, and the end of the conversation says for what
	}
	var last time.Time
	if o.Beat != nil {
		last = o.Beat.Time
	}
	if n := len(o.Blocks); n > 0 && o.Headless {
		b := o.Blocks[n-1]
		for _, at := range []time.Time{b.at, b.Ended} {
			if at.After(last) {
				last = at
			}
		}
	}
	switch age := m.now().Sub(last); {
	case last.IsZero() && !o.Headless:
		return "no heartbeat yet"
	case !last.IsZero() && age >= foreman.DefaultFrozen:
		return "no sign of life for " + formatAge(age)
	}
	return ""
}

// streamView is the pane at width w: its head, then the end of the output, or the part the
// operator scrolled to, and the note's box at the foot.
func (m Model) streamView(w int) []string {
	out := m.headLines(w)
	for _, r := range m.visible(w) {
		out = append(out, r.text)
	}
	if box := m.noteRows(w); box != nil {
		for len(out) < m.listHeight()-len(box) {
			out = append(out, "")
		}
		out = append(out, box...)
	}
	return out
}
