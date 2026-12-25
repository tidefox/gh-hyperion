package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
)

// Every key is routed here (docs/ui-design.md, "Keys"): keyTable says which key asks for which
// action, and each view says in its own file which actions it does. The same answers draw the
// bottom line and the ? overlay, so a key that does nothing is never hinted. A view that
// comes to do an action (detail, diff, peek, the harness) says so in its pane and needs no
// change here.

type action int

const (
	actMove action = iota // up and down
	actSide               // left and right
	actOpen
	actBack
	actNext // the next item that needs the operator
	actHelp
	actQuit
	actBoard // the board, and back
	actTelemetry
	actOverview // the Telemetry view
	actCommands
	actPace
	actConductor
	actPage
	actTop
	actBottom
	actPeek
	actDetail
	actDiff
	actHarness
	actPick // a lettered choice of a card
	actMode // the pacing panel's own controls
	actFor
	actClear
	actReload
	actPromote // the board's acts on a card, and its filter
	actEdit
	actFilter
	actDays     // the days the Telemetry view's trends cover
	actNote     // a note to the lane whose conversation is read
	actStop     // the conductor's running turn
	actForeman  // the foreman panel
	actPower    // start or stop the foreman
	actResume   // end the foreman's pause or halt
	actMap      // the map of the lanes, and back to their list
	actZoomIn   // the map a level nearer
	actZoomOut  // and a level further out
	actPan      // move the map under the screen
	actFit      // the whole map on the screen
	actSettings // the Settings view
)

// binding is one row of a key table. label is how the bottom line names the key; a row with
// none is listed by ? only.
type binding struct {
	act   action
	keys  []string
	label string
}

// pane is one view: everything the window asks of it. does is the word that says what a does
// here, "" when it does nothing; run is called only for an action does names. own lists keys
// only this view has, which come before the table's.
type pane interface {
	lines(m Model, w int) []string
	own(m Model) []binding
	does(m Model, a action) string
	run(m *Model, a action, key string) tea.Cmd
	mouse(m *Model, msg tea.MouseMsg) tea.Cmd
}

// keyTable is the keys every view shares, the most useful first.
func keyTable(g Glyphs) []binding {
	return []binding{
		{actMove, []string{"up", "down", "k", "j", "ctrl+n"}, g.Move},
		{actOpen, []string{"enter"}, "enter"},
		{actBack, []string{"esc"}, "esc"},
		{actNext, []string{"n"}, "n"},
		{actHelp, []string{"?"}, "?"},
		{actQuit, []string{"q", "ctrl+c"}, "q"},
		{actBoard, []string{"b"}, "b"},
		{actTelemetry, []string{"t", "tab", "s"}, "t"},
		{actOverview, []string{"T"}, "T"},
		{actSettings, []string{","}, ","},
		{actCommands, []string{"ctrl+p"}, "ctrl+p"},
		{actPace, []string{"p"}, "p"},
		{actConductor, []string{"c"}, "c"},
		{actSide, []string{"left", "right", "h", "l"}, ""},
		{actPage, []string{"pgup", "pgdown", "ctrl+u", "ctrl+d"}, ""},
		{actTop, []string{"home", "g"}, ""},
		{actBottom, []string{"end", "G"}, ""},
		{actPeek, []string{"space"}, "space"},
		{actDetail, []string{"v"}, "v"},
		{actDiff, []string{"d"}, "d"},
		{actHarness, []string{"o"}, "o"},
		{actForeman, []string{"f"}, "f"},
		{actMap, []string{"M"}, "M"},
		{actZoomIn, []string{"+", "="}, "+"},
		{actZoomOut, []string{"-"}, "-"},
		{actFit, []string{"0"}, "0"},
		{actPan, []string{"shift+left", "shift+right", "shift+up", "shift+down", "H", "L", "K", "J"}, ""},
	}
}

// back1 says whether key, of a two-way action, goes up or left.
func back1(key string) bool {
	switch key {
	case "up", "k", "pgup", "ctrl+u", "left", "h":
		return true
	}
	return false
}

// overlay is the pane drawn over the whole body, nil when none is open.
func (m Model) overlay() pane {
	switch {
	case m.palette.step != paletteClosed:
		return paletteView{}
	case m.help.open:
		return helpView{}
	case m.pace.open:
		return paceView{}
	case m.fm.open:
		return foremanView{}
	case m.whole.open:
		return diffView{}
	case m.set.edit.key != "":
		return settingEditView{}
	}
	return nil
}

// focused is the pane the keys go to.
func (m Model) focused() pane {
	if p := m.overlay(); p != nil {
		return p
	}
	switch {
	case m.trends.open:
		return trendsView{}
	case m.set.open:
		return settingsView{}
	case m.swapped() && (m.talk.focus || m.entered()):
		return coveredView{}
	case m.talk.focus:
		return talkView{}
	case m.reading() && m.choice.focus:
		return cardView{}
	case m.reading():
		return conversationView{}
	case m.board:
		return kanbanView{}
	case m.onMap():
		return mapView{}
	}
	return laneListView{}
}

// bound is a row of the tables that does something here, and the word for what.
type bound struct {
	binding
	what string
}

// bindings is what works here: the focused view's own keys, then the table's. A key an
// earlier row took is not offered again.
func (m Model) bindings() []bound {
	p := m.focused()
	var out []bound
	taken := map[string]bool{}
	for _, b := range append(p.own(m), keyTable(m.theme.Glyphs)...) {
		if !slices.ContainsFunc(b.keys, func(k string) bool { return !taken[k] }) {
			continue
		}
		what := p.does(m, b.act)
		if what == "" {
			what = window{}.does(m, b.act)
		}
		if what == "" {
			continue
		}
		for _, k := range b.keys {
			taken[k] = true
		}
		out = append(out, bound{b, what})
	}
	return out
}

func (m Model) key(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.conductor.note = ""
	// The palette is typed into: it takes every key itself.
	if m.palette.step != paletteClosed {
		return m.paletteKey(msg)
	}
	if m.set.edit.key != "" && m.overlay() == pane(settingEditView{}) {
		return m.settingEditKey(msg)
	}
	if m.typing() {
		return m.talkKey(msg)
	}
	if m.noting() {
		return m.noteKey(msg)
	}
	if m.filtering() {
		return m.filterKey(msg)
	}
	if m.searching() {
		return m.searchKey(msg)
	}
	key := msg.String()
	for _, b := range m.bindings() {
		if !slices.Contains(b.keys, key) {
			continue
		}
		if p := m.focused(); p.does(m, b.act) != "" {
			cmd := p.run(&m, b.act, key)
			return m, cmd
		}
		cmd := window{}.run(&m, b.act, key)
		return m, cmd
	}
	return m, nil
}

// window is what works whichever view is on screen. A view that does the same action itself
// comes first.
type window struct{}

func (window) does(m Model, a action) string {
	over := m.overlay() != nil
	switch a {
	case actQuit:
		return "quit"
	case actHelp:
		if !m.help.open {
			return "keys"
		}
	case actNext:
		if len(m.needsYou()) > 0 {
			return "next needing you"
		}
	case actCommands:
		if !m.help.open {
			return "acts"
		}
	case actBack:
		switch {
		case over:
		case m.swapped():
			return "back"
		case m.board:
			return m.homeName()
		}
	case actBoard:
		switch {
		case over:
		case m.board:
			return m.homeName()
		default:
			return "board"
		}
	case actTelemetry:
		// The sidebar is of a selection: the Telemetry view has none.
		if !over && !m.trends.open && !m.set.open {
			return "telemetry"
		}
	case actOverview:
		switch {
		case over:
		case m.trends.open:
			return m.homeName()
		default:
			return "overview"
		}
	case actSettings:
		switch {
		case over:
		case m.set.open:
			return m.homeName()
		default:
			return "settings"
		}
	case actMap:
		switch {
		case over:
		case m.onMap() && !m.entered():
			return "lanes"
		default:
			return "map"
		}
	case actPace:
		if !over {
			return "pacing"
		}
	case actForeman:
		if !over {
			return "foreman"
		}
	case actDiff:
		if _, _, _, ok := m.diffLane(); ok && !over {
			return "diff"
		}
	case actConductor:
		if !over && m.talk.api != nil {
			return "conductor"
		}
	}
	return ""
}

func (window) run(m *Model, a action, _ string) tea.Cmd {
	switch a {
	case actQuit:
		if m.talk.api != nil {
			m.talk.api.Stop()
		}
		return tea.Quit
	case actHelp:
		m.help = helpState{open: true}
	case actNext:
		m.nextNeedsYou()
	case actCommands:
		m.openPalette()
	case actBack:
		if m.swapped() {
			m.detail = false
		} else {
			m.toggleBoard()
		}
	case actBoard:
		m.pane, m.detail, m.trends.open, m.set.open = streamPane{}, false, false, false
		m.leaveTalk()
		m.toggleBoard()
	case actTelemetry:
		m.toggleSidebar()
	case actOverview:
		if m.trends.open {
			m.closeTrends()
		} else {
			m.openTrends()
		}
	case actSettings:
		if m.set.open {
			m.closeSettings()
		} else {
			return m.openSettings()
		}
	case actMap:
		if m.onMap() && !m.entered() {
			m.closeMap()
		} else {
			m.openMap()
		}
	case actPace:
		return m.openPace()
	case actForeman:
		m.fm = foremanPanel{open: true}
	case actDiff:
		return m.openDiff()
	case actConductor:
		return m.openConductor()
	}
	return nil
}
