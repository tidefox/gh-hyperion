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
	out := []string{" " + m.theme.Group.Render("keys here"), ""}
	if note, old := m.snapshotNote(); m.haveV && !old { // an old one is on the top line
		out[0] += m.theme.Muted.Render("   the board as read: " + note)
	}
	for _, b := range under.bindings() {
		out = append(out, " "+m.theme.Key.Render(padTo(strings.Join(b.keys, " "), 28, m.theme.Glyphs.Ellipsis))+" "+b.what)
	}
	return out
}

func (helpView) lines(m Model, _ int) []string {
	body := m.helpBody()
	return body[max(0, min(m.help.top, len(body)-m.listHeight())):]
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
