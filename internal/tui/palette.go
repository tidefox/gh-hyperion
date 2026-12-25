package tui

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

// The command palette (ADR 0027, "Command palette"): ctrl+p lists the operator's acts
// (acts.go), filtered as the operator types. The one chosen asks for its text if it takes any,
// shows the exact command line, runs it on a yes and shows the command's answer. What the
// palette holds is what is on screen; it is dropped when it closes.

type paletteStep int

const (
	paletteClosed paletteStep = iota
	paletteList
	paletteAsk
	paletteConfirm
	paletteRunning
	paletteDone
)

type palette struct {
	step paletteStep
	// item and name are the item selected when the palette opened, so a refresh under it
	// cannot change what an act is aimed at; both are empty when nothing was selected.
	item, name string
	filter     string
	cursor     int // in the filtered list
	act        act
	text       string // the answer to the act's question
	args       []string
	file       string   // the change set of an act with one, removed when the act is over
	diff       string   // what that set would change, once read
	about      []string // what the command does, shown above it at the yes
	note       string   // why the last key did nothing
	out        string
	err        error
}

// paletteView is the palette as a pane. It is typed into, so it takes its keys itself
// (paletteKey), not from the table.
type paletteView struct{}

func (paletteView) lines(m Model, _ int) []string            { return m.paletteLines() }
func (paletteView) own(Model) []binding                      { return nil }
func (paletteView) does(Model, action) string                { return "" }
func (paletteView) run(*Model, action, string) tea.Cmd       { return nil }
func (paletteView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd { return m.paletteMouse(msg) }

// paletteHit is what a click on the drawn palette takes: the cells from x up to end of one of
// its lines, which press key. On an act's line the cursor goes to that act first.
type paletteHit struct {
	line, x, end int
	key          tea.KeyPressMsg
	act          int // in the filtered list, -1 for none
}

// paletteMouse presses the key of what is under the pointer, so that a click does what the key
// does, a yes included (yes.go). The wheel moves the list's selection. While an act runs
// nothing is drawn to click.
func (m *Model) paletteMouse(msg tea.MouseMsg) tea.Cmd {
	at := msg.Mouse()
	var key tea.KeyPressMsg
	switch _, click := msg.(tea.MouseClickMsg); {
	case click && at.Button == tea.MouseLeft:
		_, hits := m.paletteDraw()
		// The palette's column starts at the screen's second cell (body).
		x, y := at.X-1, at.Y-bodyTop
		i := slices.IndexFunc(hits, func(h paletteHit) bool {
			return h.line == y && y < m.listHeight() && x >= h.x && x < h.end
		})
		if i < 0 {
			return nil
		}
		if key = hits[i].key; hits[i].act >= 0 {
			m.palette.cursor = hits[i].act
		}
	case m.palette.step == paletteList && at.Button == tea.MouseWheelUp:
		key.Code = tea.KeyUp
	case m.palette.step == paletteList && at.Button == tea.MouseWheelDown:
		key.Code = tea.KeyDown
	default:
		return nil
	}
	next, cmd := m.key(key)
	*m = next.(Model)
	return cmd
}

// actMsg is a finished act's answer, or a change set's diff, which was read and wrote nothing.
type actMsg struct {
	out  string
	diff bool
	err  error
}

func (m *Model) openPalette() {
	p := palette{step: paletteList}
	if m.entered() { // the item whose output is being read
		p.item, p.name = m.pane.log.item, m.pane.name
	} else if it, ok := m.Selected(); ok {
		p.item, p.name = it.ID, orElse(it.Ref, it.ID)
	}
	m.palette = p
}

// matches is the acts whose name has the filter's letters in order.
func (p palette) matches() []act {
	var out []act
	for _, a := range acts {
		rest := []rune(strings.ToLower(p.filter))
		for _, r := range a.name {
			if len(rest) > 0 && r == rest[0] {
				rest = rest[1:]
			}
		}
		if len(rest) == 0 {
			out = append(out, a)
		}
	}
	return out
}

// printable is s with each control character as a space, so what is shown is what is sent.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, s)
}

// typed applies an editing key to s.
func typed(s string, msg tea.KeyPressMsg) string {
	if t := keyText(msg); t != "" {
		return s + printable(t)
	}
	switch msg.String() {
	case "backspace", "shift+backspace", "alt+backspace":
		if r := []rune(s); len(r) > 0 {
			return string(r[:len(r)-1])
		}
	case "ctrl+u":
		return ""
	}
	return s
}

// pastePalette adds pasted text to the filter or the answer being typed.
func (m *Model) pastePalette(s string) {
	p := &m.palette
	switch p.step {
	case paletteList:
		if s != "" {
			p.filter, p.cursor = p.filter+printable(s), 0
		}
	case paletteAsk:
		p.text += printable(s)
	default:
		m.conductor.note = notPasted
		return
	}
	p.note = ""
}

// paletteKey takes a key while the palette is open.
func (m Model) paletteKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		m.palette.dropFile()
		return m, tea.Quit
	}
	p := &m.palette
	if p.step == paletteRunning {
		return m, nil // one act at a time, and its answer is not thrown away
	}
	if key == "esc" || p.step == paletteDone && (key == "enter" || key == "q") {
		p.dropFile()
		m.palette = palette{}
		return m, nil
	}
	if p.step != paletteConfirm { // there it is part of what is being asked
		p.note = ""
	}
	switch p.step {
	case paletteList:
		list := p.matches()
		switch key {
		case "up", "ctrl+p":
			p.cursor = max(0, p.cursor-1)
		case "down", "ctrl+n":
			p.cursor = max(0, min(p.cursor+1, len(list)-1))
		case "enter":
			if p.cursor >= len(list) {
				return m, nil
			}
			p.act = list[p.cursor]
			switch {
			case p.act.view != nil:
				open := p.act.view
				m.palette = palette{}
				cmd := open(&m)
				return m, cmd
			case p.act.item && p.item == "":
				p.note = p.act.name + " acts on an item: close this and select one first"
			case p.act.ask != "":
				p.step = paletteAsk
			default:
				cmd := m.confirm()
				return m, cmd
			}
		default:
			if f := typed(p.filter, msg); f != p.filter {
				p.filter, p.cursor = f, 0
			}
		}
	case paletteAsk:
		if key != "enter" {
			p.text = typed(p.text, msg)
			return m, nil
		}
		p.text = strings.TrimSpace(p.text)
		if p.text == "" && p.act.needed {
			p.note = p.act.name + " needs an answer"
			return m, nil
		}
		cmd := m.confirm()
		return m, cmd
	case paletteConfirm:
		// Only y runs: an enter typed twice must not.
		switch key {
		case "y":
			if !m.takeYes(actAsk) {
				return m, nil
			}
			p.step = paletteRunning
			return m, m.runPalette()
		case "n":
			p.dropFile()
			m.palette = palette{}
		}
	}
	return m, nil
}

// confirm shows the act's command for a yes. An act with a change set first reads its diff,
// and the command returned does that.
func (m *Model) confirm() tea.Cmd {
	p := &m.palette
	if p.act.change == nil {
		p.args = p.act.args(m.dir, p.item, p.text)
		p.step = paletteConfirm
		return nil
	}
	file, err := writeChange(p.act.change(p.item, p.text))
	if err != nil {
		p.step, p.err = paletteDone, err
		return nil
	}
	p.file, p.diff = file, ""
	p.args = p.readDiff(m.dir)
	p.step = paletteRunning
	run, args := m.exec, p.args
	return func() tea.Msg {
		out, err := run(args)
		return actMsg{out: orElse(out, noDiff), diff: true, err: err}
	}
}

// noDiff stands for the diff of a set that `hyp board apply` said nothing about.
const noDiff = "(no diff)"

// readDiff is the command that says what the change set would do, and writes nothing.
func (p palette) readDiff(dir string) []string {
	return []string{"board", "apply", "-C", dir, p.file}
}

// runPalette runs the act that was said yes to. The board may have moved since a change set's
// diff was read, so that is read again first; another diff needs a yes of its own.
func (m Model) runPalette() tea.Cmd {
	run, p, read := m.exec, m.palette, m.palette.readDiff(m.dir)
	return func() tea.Msg {
		if p.file != "" {
			out, err := run(read)
			if out = orElse(out, noDiff); err != nil || out != p.diff {
				return actMsg{out: out, diff: true, err: err}
			}
		}
		out, err := run(p.args)
		return actMsg{out: out, err: err}
	}
}

// writeChange puts a change set in a private temporary file, which `hyp board apply` reads.
func writeChange(set any) (string, error) {
	f, err := os.CreateTemp("", "hyp-change-*.json")
	if err != nil {
		return "", err
	}
	err = errors.Join(json.NewEncoder(f).Encode(set), f.Close())
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func (p *palette) dropFile() {
	if p.file != "" {
		os.Remove(p.file) // a leftover in the temporary directory does no harm
		p.file = ""
	}
}

// takeAct shows an act's answer and reads the state again, since the act may have changed it.
// The diff of a change set, read without a refusal, goes to the yes instead.
func (m *Model) takeAct(msg actMsg) tea.Cmd {
	if p := &m.palette; msg.diff && msg.err == nil {
		if p.diff != "" {
			p.note = "The board changed since you read this: nothing was written. This is what it would do now."
		}
		p.diff = msg.out
		p.args = []string{"board", "apply", "--yes", "-C", m.dir, p.file}
		p.step = paletteConfirm
		return nil
	}
	m.palette.dropFile()
	m.tookForeman(msg)
	m.palette.step, m.palette.out, m.palette.err = paletteDone, msg.out, msg.err
	if m.loading { // that read may have begun before the act: read once more after it
		m.stale = true
		return nil
	}
	cmd := m.reload()
	m.loading = cmd != nil
	return cmd
}

// paletteLines is the palette at the screen's width, in place of the main view.
func (m Model) paletteLines() []string {
	lines, hits := m.paletteDraw()
	w := max(1, m.w-2)
	at := -1
	if m.palette.step == paletteList {
		w = min(w, boxWidth)
		if i := slices.IndexFunc(hits, func(h paletteHit) bool { return h.act == m.palette.cursor }); i >= 0 {
			at = hits[i].line
		}
	}
	return m.theme.boxed(lines, w, at)
}

// paletteDraw is the palette's lines and where on them a click is taken.
func (m Model) paletteDraw() ([]string, []paletteHit) {
	t, p := m.theme, m.palette
	var out []string
	var hits []paletteHit
	room := max(1, m.w-3)
	if p.step == paletteList && t.Colours.Panel != "" {
		room = min(room, boxWidth-2)
	}
	if m.boxPadded() {
		out = append(out, "")
	}
	add := func(s string) {
		// The column is two cells narrower than the screen, and a space leads each line.
		for _, l := range strings.Split(cells.Wrap(s, room, ""), "\n") {
			out = append(out, " "+l)
		}
	}
	label := func(a act) string {
		if a.item && p.name != "" {
			return a.name + " " + p.name
		}
		return a.name
	}
	switch p.step {
	case paletteList:
		add(t.Group.Render("Acts") + "  " + p.filter + t.Glyphs.Cursor)
		if p.note != "" {
			add(t.Warn.Render(p.note))
		}
		list := p.matches()
		if len(list) == 0 {
			add(t.Muted.Render("no act matches"))
		}
		// On a short screen, scroll so the cursor stays on it.
		first := max(0, p.cursor-max(1, m.listHeight()-len(out))+1)
		for i := first; i < len(list); i++ {
			from := len(out)
			if i == p.cursor {
				add(t.Selected.Render(t.Glyphs.Cursor + " " + label(list[i])))
			} else {
				add("  " + label(list[i]))
			}
			for l := from; l < len(out); l++ {
				hits = append(hits, paletteHit{line: l, end: m.w, key: tea.KeyPressMsg{Code: tea.KeyEnter}, act: i})
			}
		}
	case paletteAsk:
		add(t.Group.Render(label(p.act)))
		add(t.Muted.Render(p.act.ask))
		if p.note != "" {
			add(t.Warn.Render(p.note))
		}
		add("> " + p.text + t.Glyphs.Cursor)
	case paletteConfirm, paletteRunning:
		add(t.Group.Render(label(p.act)))
		if p.diff != "" {
			// The diff's indent is kept; the titles in it are other people's text.
			for _, l := range strings.Split(strings.TrimRight(p.diff, "\n"), "\n") {
				add(cleanOutput(l))
			}
		}
		if p.note != "" {
			add(t.Alarm.Render(p.note))
		}
		for _, l := range p.about {
			add(t.Muted.Render(l))
		}
		add(commandLine(p.args))
		if p.step == paletteRunning {
			add(t.Muted.Render("running" + t.Glyphs.Ellipsis))
			break
		}
		ask := " " + t.Warn.Render("run it? y/n")
		for _, a := range [][2]string{{"y", "yes"}, {"n", "no"}} {
			chip := t.chip(a[1], false)
			x := cells.StringWidth(ask) + 2
			ask += "  " + chip.draw(t.Colours.Panel)
			key := tea.KeyPressMsg{Code: rune(a[0][0]), Text: a[0]}
			hits = append(hits, paletteHit{line: len(out), x: x, end: x + chip.width(), key: key, act: -1})
		}
		out = append(out, ask)
		markAsk(actAsk, out)
	case paletteDone:
		add(t.Group.Render(label(p.act)))
		add(t.Muted.Render(commandLine(p.args)))
		if p.err != nil {
			add(t.Alarm.Render("refused or failed: " + p.err.Error()))
		} else {
			add(t.Good.Render("done"))
		}
		for _, l := range strings.Split(strings.TrimRight(p.out, "\n"), "\n") {
			add(clean(l))
		}
	}
	if m.boxPadded() && len(out) < m.listHeight() {
		out = append(out, "")
	}
	return out, hits
}

// paletteHints is the footer while the palette is open.
func (m Model) paletteHints() [][2]string {
	switch m.palette.step {
	case paletteList:
		return [][2]string{{m.theme.Glyphs.Move, "select"}, {"enter", "choose"}, {"esc", "close"}}
	case paletteAsk:
		return [][2]string{{"enter", "next"}, {"esc", "close"}}
	case paletteConfirm:
		return [][2]string{{"y", "run"}, {"n", "cancel"}}
	case paletteRunning:
		return [][2]string{{"ctrl+c", "quit"}}
	}
	return [][2]string{{"esc", "close"}}
}
