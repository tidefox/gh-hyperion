package tui

import (
	"regexp"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The conversation: a lane's output, as stream.go reads it. Beside the lane list it follows
// the selection; enter moves the keys to it, and where there is room for one column only it is
// on screen only then.

// streamPane is the model's state for it. There is one when log is not nil.
type streamPane struct {
	log     *LaneLog
	name    string // the item's reference
	out     LaneOutput
	err     error
	read    bool // out has been read at least once
	loading bool // a Poll is running: the log takes one at a time
	focus   bool // the operator entered it: the keys scroll it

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

// openStream enters the lane of the selected item, when it has one.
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
	return m.pollStream(), true
}

// follow keeps the conversation beside the list on the selected item. One the operator has
// entered stays where it is.
func (m *Model) follow() tea.Cmd {
	if m.pane.focus {
		return nil
	}
	it, ok := m.Selected()
	if !ok || !m.sideBySide() || !m.streamable(it) {
		m.pane = streamPane{}
		return nil
	}
	if m.pane.log != nil && m.pane.log.item == it.ID {
		return nil
	}
	log, err := m.lanes(it.ID)
	if err != nil {
		m.pane, m.err = streamPane{}, err
		return nil
	}
	m.pane = newStreamPane(log, it)
	return m.pollStream()
}

// leaveStream gives the keys back to the view the conversation was entered from.
func (m *Model) leaveStream() {
	m.pane.focus, m.pane.held, m.pane.sel, m.detail = false, false, "", false
	if !m.sideBySide() {
		m.pane = streamPane{}
	}
	m.reveal()
}

// pollStream reads the open lane, unless a read is still running.
func (m *Model) pollStream() tea.Cmd {
	log := m.pane.log
	if log == nil || m.pane.loading {
		return nil
	}
	m.pane.loading = true
	return func() tea.Msg {
		out, err := log.Poll()
		return laneMsg{log: log, out: out, err: err}
	}
}

// takeStream takes a read's result. Scrolled up, the same lines stay on screen as more arrive.
func (m *Model) takeStream(msg laneMsg) {
	if msg.log != m.pane.log {
		return // a pane since closed
	}
	m.pane.loading, m.pane.err = false, msg.err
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
	why := "select an item in a lane to read its work"
	if it, ok := m.Selected(); ok && m.opens(it) == "card" {
		why = "waits for you: enter opens its card"
	}
	return []string{m.theme.Muted.Render(" " + why)}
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
	if msg.Action != tea.MouseActionPress || m.pane.log == nil {
		return nil
	}
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		m.scrollStream(1)
	case tea.MouseButtonWheelDown:
		m.scrollStream(-1)
	case tea.MouseButtonLeft:
		if !m.clickNote(msg.Y) {
			m.clickStream(msg.Y)
		}
	}
	return nil
}

// streamView is the pane at width w: a title line, then the end of the output, or the part
// the operator scrolled to.
func (m Model) streamView(w int) []string {
	t := m.theme
	head := t.Group.Render(clean(m.pane.name)) + t.Muted.Render("  "+m.level.String()+"  ")
	title := head + t.Muted.Render(BeatLine(m.pane.out.Beat, m.now()))
	if m.pane.held {
		title = head + t.Warn.Render("scrolled up, G follows")
	}
	if m.pane.focus {
		title = t.Title.Render(t.Glyphs.Cursor) + title
	}
	if m.pane.err != nil {
		title = t.Alarm.Render("cannot read the lane: " + clean(m.pane.err.Error()))
	}
	out := []string{title}
	if p := m.pathLine(w); p != "" {
		out = append(out, p)
	}
	for _, r := range m.visible(w) {
		out = append(out, r.text)
	}
	if box, _ := m.noteRows(w); box != nil {
		// The box stays at the foot of the pane.
		for len(out) < m.listHeight()-len(box) {
			out = append(out, "")
		}
		out = append(out, box...)
	}
	return out
}

var (
	mdHeading = regexp.MustCompile(`^#{1,6}\s+(.*)$`)
	mdBullet  = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	mdSpan    = regexp.MustCompile("`([^`]+)`|\\*\\*([^*]+)\\*\\*")
)

// markdown styles the markdown a model writes most: headings, bullets, fenced and inline code
// and bold. The rest is shown as written.
func markdown(t Theme, text string) []string {
	var out []string
	code := false
	spans := func(s string) string {
		return mdSpan.ReplaceAllStringFunc(s, func(m string) string {
			if m[0] == '`' {
				return t.Key.Render(strings.Trim(m, "`"))
			}
			return t.Group.Render(strings.Trim(m, "*"))
		})
	}
	for _, l := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(strings.TrimSpace(l), "```"):
			code = !code
		case code:
			out = append(out, "    "+t.Muted.Render(l))
		case mdHeading.MatchString(l):
			out = append(out, t.Title.Render(mdHeading.FindStringSubmatch(l)[1]))
		case mdBullet.MatchString(l):
			g := mdBullet.FindStringSubmatch(l)
			out = append(out, g[1]+"- "+spans(g[2]))
		default:
			out = append(out, spans(l))
		}
	}
	return out
}
