package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// The box under a lane's conversation (docs/ui-design.md, "Lanes"): a note for the lane, sent
// with `hyp lane say`. It is there only with [lab] conversation on (ADR 0031, point 5). The
// exact command is shown and runs on a yes (ADR 0027, rule 3); its checks and its refusal are
// the whole of the act. The notes of the lane's run stand in the conversation where they were
// said, as sent and then as seen, by the journal (stream.go).

type noteStep int

const (
	noteEdit noteStep = iota
	noteConfirm
	noteRunning
)

// noteDraft is what the operator has written for one item. It outlives the pane, so that
// looking at another lane loses nothing.
type noteDraft struct {
	box     textBox
	step    noteStep
	args    []string
	refused string // what hyp lane say answered, when it refused the text now in the box
}

type noteState struct {
	on     string // the item whose box has the keys, "" for none
	drafts map[string]*noteDraft
}

type noteMsg struct {
	d   *noteDraft
	out string
	err error
}

const noteHint = "Say something to this lane"

// noteable says whether the conversation on screen has a box.
func (m Model) noteable() bool {
	if m.talk.api == nil || m.pane.log == nil {
		return false
	}
	for _, g := range m.v.Groups {
		for _, it := range g.Items {
			if it.ID == m.pane.log.item {
				return it.Lane != ""
			}
		}
	}
	return false
}

// noting says whether the keys go to the box. They do until the operator leaves it, also once
// the lane has ended: what is being typed must not turn into commands.
func (m Model) noting() bool {
	return m.reading() && m.note.on == m.pane.log.item && m.overlay() == nil
}

// draft is the pane's, made when there is none.
func (m *Model) draft() *noteDraft {
	if m.note.drafts == nil {
		m.note.drafts = map[string]*noteDraft{}
	}
	d := m.note.drafts[m.pane.log.item]
	if d == nil {
		d = &noteDraft{}
		m.note.drafts[m.pane.log.item] = d
	}
	return d
}

// enterNote gives the box the keys.
func (m *Model) enterNote() {
	if !m.noteable() {
		return
	}
	m.draft()
	m.pane.focus, m.note.on = true, m.pane.log.item
	m.choice.focus = false
}

// leaveNote takes the keys from the box. A yes that was waiting is dropped, so that it is
// never given to a command read a while ago.
func (m *Model) leaveNote() {
	if d := m.note.drafts[m.note.on]; d != nil && d.step == noteConfirm {
		d.step = noteEdit
	}
	m.note.on = ""
}

// syncNote drops the box's keys when its conversation is no longer the one being read, and a yes
// that was waiting when the lane has ended.
func (m *Model) syncNote() {
	switch {
	case m.note.on == "":
	case !m.reading() || m.pane.log.item != m.note.on:
		m.leaveNote()
	case !m.noteable():
		if d := m.draft(); d.step == noteConfirm {
			d.step = noteEdit
		}
	}
}

// noteKey takes a key while the box has the keys.
func (m Model) noteKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	d := m.draft()
	key := msg.String()
	switch key {
	case "ctrl+c":
		return m, tea.Quit
	case "pgup", "pgdown":
		dir := 1
		if key == "pgdown" {
			dir = -1
		}
		m.scrollStream(dir * (m.bodyHeight() - 1))
		return m, nil
	}
	switch d.step {
	case noteConfirm:
		// Only y runs: an enter typed twice must not.
		switch key {
		case "y":
			if !m.takeYes(noteAsk) {
				return m, nil
			}
			d.step = noteRunning
			run, args := m.exec, d.args
			return m, func() tea.Msg {
				out, err := run(args)
				return noteMsg{d: d, out: out, err: err}
			}
		case "n", "esc":
			d.step = noteEdit
		}
	case noteRunning:
		if key == "esc" {
			m.note.on = ""
		}
	default:
		switch key {
		case "esc":
			m.note.on = ""
		case "ctrl+p":
			m.openPalette()
		case "enter":
			// As hyp lane say journals it, so what is shown is what the lane reads.
			note := strings.Join(strings.Fields(d.box.String()), " ")
			if note == "" || !m.noteable() {
				return m, nil
			}
			d.args = actNamed("say").args(m.dir, m.pane.log.item, note)
			d.step, d.refused = noteConfirm, ""
		default:
			before := d.box.String()
			if !d.box.key(msg) && (key == "up" || key == "down") {
				dir := 1
				if key == "down" {
					dir = -1
				}
				m.scrollStream(dir)
			}
			if d.box.String() != before {
				d.refused = ""
			}
		}
	}
	return m, nil
}

// takeNote takes the answer of hyp lane say. A refusal keeps the text.
func (m *Model) takeNote(msg noteMsg) tea.Cmd {
	d := msg.d
	d.step = noteEdit
	if msg.err != nil {
		d.refused = orElse(strings.TrimRight(msg.out, "\n"), msg.err.Error())
		return nil
	}
	d.box, d.refused = textBox{}, ""
	m.pane.held, m.pane.sel = false, "" // to the note, at the end
	return m.pollStream()
}

// noteRows is the box and what is said above it, at w cells. It is nil when the conversation has
// no box; one that has the keys stays when its lane ends.
func (m Model) noteRows(w int) (rows []string) {
	ended := !m.noteable()
	if m.pane.log == nil || ended && m.note.on != m.pane.log.item || m.asking() {
		return nil
	}
	t, bg := m.theme, m.theme.Colours.Background
	d := m.note.drafts[m.pane.log.item]
	if d == nil {
		d = &noteDraft{}
	}
	on := m.note.on == m.pane.log.item && m.pane.focus
	add := func(style func(string) seg, s string) {
		for _, l := range wrapText(s, w) {
			rows = append(rows, t.line(w, bg, []seg{style(l)}, nil))
		}
	}
	rows = append(rows, "") // an empty line between it and the conversation
	if d.refused != "" {
		add(t.red, "refused by hyp lane say:")
		for _, l := range strings.Split(d.refused, "\n") {
			add(t.text, cleanOutput(l))
		}
	}
	if ended {
		add(t.bold, "The lane has ended: a note reaches nobody now. The text is kept until esc.")
	}
	rows = append(rows, t.composer(&d.box, w, on && d.step == noteEdit, noteHint, m.sendHint())...)
	switch d.step {
	case noteConfirm:
		from := len(rows)
		add(t.text, commandLine(d.args))
		add(t.bold, "run it? y/n")
		markAsk(noteAsk, rows[from:])
	case noteRunning:
		add(t.text, commandLine(d.args))
		add(t.dim, "running"+t.Glyphs.Ellipsis)
	}
	// One line of the conversation stays above the box.
	room := max(1, m.listHeight()-len(m.headLines(w))-1)
	if len(rows) > room {
		rows = rows[1:]
	}
	if len(rows) > room {
		more := t.line(w, bg, []seg{t.bold(t.Glyphs.Ellipsis + " enlarge the terminal to read the rest")}, nil)
		return append(rows[:room-1:room-1], more)
	}
	return rows
}

// noteHints is the footer while the box has the keys.
func (m Model) noteHints() [][2]string {
	switch d := m.note.drafts[m.note.on]; {
	case !m.noteable():
		return [][2]string{{"esc", "leave the box"}}
	case d != nil && d.step == noteConfirm:
		return [][2]string{{"y", "run"}, {"n", "back to the box"}}
	case d != nil && d.step == noteRunning:
		return [][2]string{{"esc", "leave the box"}}
	}
	return [][2]string{{"enter", "send"}, {"ctrl+j", "new line"}, {"esc", "leave the box"}, {"ctrl+p", "acts"}}
}

// clickNote takes a click at row y of the screen, and says whether it was on the box.
func (m *Model) clickNote(y int) bool {
	rows := m.noteRows(m.mainWidth())
	top := bodyTop + m.headRows() + m.bodyHeight()
	if len(rows) == 0 || y < top || y >= top+len(rows) || y == top && rows[0] == "" {
		m.leaveNote()
		return false
	}
	m.enterNote()
	return true
}

// withNotes puts the lane's notes among the entries, each before the first block said after
// it. A folded run it falls in is split. With no stream the journal's own line of the note
// gives way to it.
func withNotes(entries []entry, o LaneOutput) []entry {
	for k, n := range o.Notes {
		i := slices.IndexFunc(entries, func(e entry) bool { return e.note == 0 && e.to > n.Block })
		if i < 0 {
			i = len(entries)
		}
		at := entry{from: n.Block, to: n.Block, note: k + 1}
		switch {
		case i == len(entries):
			entries = append(entries, at)
		case entries[i].from < 0: // "no output yet", or that there is no stream
			if !o.Headless && n.Block == 0 {
				entries = slices.Insert(entries, i+1, at)
				if i+2 < len(entries) && entries[i+2].from == n.Block && entries[i+2].note == 0 {
					entries = slices.Delete(entries, i+2, i+3)
				}
			} else {
				entries = append(entries, at)
			}
		case !o.Headless:
			at.to = entries[i].to
			entries[i] = at
		case entries[i].from < n.Block: // inside a fold
			rest := entries[i]
			rest.from, entries[i].to = n.Block, n.Block
			entries = slices.Insert(entries, i+1, at, rest)
		default:
			entries = slices.Insert(entries, i, at)
		}
	}
	return entries
}

// noteLines is a note as the conversation draws it: raised, as what the operator says to the
// conductor is, with how far it has come at its end.
func (m Model) noteLines(n LaneNote, w int) []string {
	t, on := m.theme, m.theme.Colours.Raised
	state := t.dim("sent")
	if n.Seen {
		state = t.green("seen")
	}
	lead := "  "
	if on == "" { // no surface tells it from the lane's own words
		lead = "> "
	}
	out := []string{"", t.fill(w, on)}
	for i, l := range wrapText(n.Text, min(proseCells, w-10)) {
		if i == 0 {
			out = append(out, t.line(w, on, []seg{t.text(lead + l)}, []seg{state, t.text("  ")}))
			continue
		}
		out = append(out, t.line(w, on, []seg{t.text("  " + l)}, nil))
	}
	return append(out, t.fill(w, on))
}
