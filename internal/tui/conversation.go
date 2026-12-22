package tui

import (
	"regexp"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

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
	back    int  // lines scrolled up from the end; 0 follows the stream
	focus   bool // the operator entered it: the keys scroll it
}

type laneMsg struct {
	log *LaneLog
	out LaneOutput
	err error
}

// streamable says whether enter on the item opens its lane.
func (m Model) streamable(it view.Item) bool { return m.lanes != nil && it.Lane != "" }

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
	m.pane = streamPane{log: log, name: orElse(it.Ref, it.ID), focus: true}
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
	m.pane = streamPane{log: log, name: orElse(it.Ref, it.ID)}
	return m.pollStream()
}

// leaveStream gives the keys back to the view the conversation was entered from.
func (m *Model) leaveStream() {
	m.pane.focus, m.pane.back, m.detail = false, 0, false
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
	before := 0
	if m.pane.back > 0 {
		before = len(m.streamLines(m.mainWidth()))
	}
	m.pane.loading, m.pane.err = false, msg.err
	if msg.err == nil {
		m.pane.out, m.pane.read = msg.out, true
	}
	if m.pane.back > 0 {
		m.scrollStream(len(m.streamLines(m.mainWidth())) - before)
	}
}

// scrollStream moves d lines up from where the pane is (down when d is negative).
func (m *Model) scrollStream(d int) {
	top := max(0, len(m.streamLines(m.mainWidth()))-(m.listHeight()-1))
	m.pane.back = max(0, min(m.pane.back+d, top))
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
	case actOpen:
		if it, ok := m.Selected(); ok && m.opens(it) == "card" {
			return "card"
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
		m.scrollStream(d)
	case actPage:
		m.scrollStream(d * (m.listHeight() - 1))
	case actTop:
		m.scrollStream(1 << 30)
	case actBottom:
		m.pane.back = 0
	case actBack:
		m.leaveStream()
	case actOpen:
		m.openChoice()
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
	}
	return nil
}

// streamView is the pane at width w: a title line, then the end of the output, or the part
// the operator scrolled to.
func (m Model) streamView(w int) []string {
	t := m.theme
	title := t.Group.Render(m.pane.name) + t.Muted.Render("  "+BeatLine(m.pane.out.Beat, m.now()))
	if m.pane.focus {
		title = t.Title.Render(t.Glyphs.Cursor) + title
	}
	if m.pane.err != nil {
		title = t.Alarm.Render("cannot read the lane: " + m.pane.err.Error())
	}
	all := m.streamLines(w)
	h := m.listHeight() - 1
	end := max(min(h, len(all)), len(all)-m.pane.back)
	return append([]string{title}, all[max(0, end-h):end]...)
}

// streamLines is the whole output, wrapped to w cells.
func (m Model) streamLines(w int) []string {
	t := m.theme
	w = max(1, w-1)
	var out []string
	add := func(s string) {
		for _, l := range strings.Split(ansi.Wrap(s, w, ""), "\n") {
			out = append(out, " "+l)
		}
	}
	switch {
	case !m.pane.read:
		add(t.Muted.Render("reading" + t.Glyphs.Ellipsis))
		return out
	case !m.pane.out.Headless:
		add(t.Warn.Render(NoStream))
	case len(m.pane.out.Blocks) == 0:
		add(t.Muted.Render("no output yet"))
	}
	for _, b := range m.pane.out.Blocks {
		switch b.Kind {
		case BlockText:
			out = append(out, "")
			for _, l := range markdown(t, b.Text) {
				add(l)
			}
		case BlockTool:
			status := "[" + b.Status + "]"
			switch b.Status {
			case ToolOK:
				status = t.Good.Render(status)
			case ToolError, ToolDenied:
				status = t.Alarm.Render(status)
			default:
				status = t.Muted.Render(status)
			}
			// Folded: one line, and the status is never what is cut.
			left := ansi.Truncate("> "+b.Tool+" "+b.Text, max(0, w-ansi.StringWidth(status)-1), t.Glyphs.Ellipsis)
			out = append(out, " "+ansi.Truncate(left+" "+status, w, ""))
		case BlockTurn, BlockCard:
			out = append(out, "")
			for _, l := range b.Plain() {
				add(t.Group.Render(l))
			}
		default:
			for _, l := range b.Plain() {
				add(l)
			}
		}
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
