package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// The ? overlay: all the keys that work in the view under it, drawn from the table that
// routes them (keys.go).

type helpState struct {
	open bool
	top  int
}

type helpView struct{}

func (m Model) helpBody() []string {
	under := m
	under.help = helpState{}
	var out []string
	if m.boxPadded() {
		out = append(out, "")
	}
	head := " " + m.theme.Group.Render("Keys here")
	if note, old := m.snapshotNote(); m.haveV && !old { // an old one is on the top line
		head += m.theme.Muted.Render("   the board as read: " + note)
	}
	if m.version != "" {
		head += m.theme.Muted.Render("   hyperion " + m.version)
	}
	out = append(out, head, "")
	for _, b := range under.bindings() {
		out = append(out, " "+m.theme.Key.Render(padTo(strings.Join(b.keys, " "), 28, m.theme.Glyphs.Ellipsis))+" "+b.what)
	}
	if m.boxPadded() {
		out = append(out, "")
	}
	return out
}

// boxPadded says whether a box has an empty line above and below its text.
func (m Model) boxPadded() bool { return m.roomy() && m.theme.Colours.Panel != "" }

func (helpView) lines(m Model, w int) []string {
	body := m.helpBody()
	body = body[max(0, min(m.help.top, len(body)-m.listHeight())):]
	return m.theme.boxed(body, min(w, boxWidth), -1)
}

func (helpView) own(Model) []binding { return nil }

func (helpView) does(_ Model, a action) string {
	switch a {
	case actBack, actHelp:
		return "close"
	case actMove:
		return "scroll"
	}
	return ""
}

func (helpView) run(m *Model, a action, key string) tea.Cmd {
	switch a {
	case actBack, actHelp:
		m.help = helpState{}
	case actMove:
		d := 1
		if back1(key) {
			d = -1
		}
		m.scrollHelp(d)
	}
	return nil
}

func (m *Model) scrollHelp(d int) {
	m.help.top = max(0, min(m.help.top+d, len(m.helpBody())-m.listHeight()))
}

func (helpView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	switch msg.Mouse().Button {
	case tea.MouseWheelUp:
		m.scrollHelp(-1)
	case tea.MouseWheelDown:
		m.scrollHelp(1)
	}
	return nil
}
