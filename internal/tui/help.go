package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// The ? overlay: all the keys that work in the view under it, drawn from the table that
// routes them (keys.go).

type helpState struct {
	open bool
	top  int
}

type helpView struct{}

var keyNames = map[string]string{" ": "space"}

func (m Model) helpBody() []string {
	under := m
	under.help = helpState{}
	out := []string{" " + m.theme.Group.Render("keys here"), ""}
	for _, b := range under.bindings() {
		names := make([]string, len(b.keys))
		for i, k := range b.keys {
			names[i] = orElse(keyNames[k], k)
		}
		out = append(out, " "+m.theme.Key.Render(padTo(strings.Join(names, " "), 28, m.theme.Glyphs.Ellipsis))+" "+b.what)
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
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		m.scrollHelp(-1)
	case tea.MouseButtonWheelDown:
		m.scrollHelp(1)
	}
	return nil
}
