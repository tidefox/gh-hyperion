package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

// The Settings view (docs/ui-design.md, "Settings"): the host's foreman, harness and pool
// settings, which can be changed, and the project's policy, which cannot. A change is one `hyp
// settings set` command, shown at the palette's confirm step and run on a yes (ADR 0027, rule
// 3); the command checks the value, not the view. What is shown comes from Options.Settings, the
// reader `hyp settings` lists with, and is read beside the drawing.

const (
	settingsEvery = 5 * time.Second // how often the open view reads again
	settingsWide  = 150             // from here a row is one line
)

// Setting is one row of the view.
type Setting struct {
	Key, Value string // Value "" is not set
	Source     string // where the value came from, in a few words
	Path       string // the file it came from, "" when it came from none
	About      string // what it does
	Note       string // what keeps a change from taking effect, "" when nothing does
	Choices    []string
}

// SettingsData is what the view shows: what a host may change, and the project's policy.
type SettingsData struct {
	Host, Policy []Setting
}

type settingsState struct {
	open bool
	read func() (SettingsData, error)

	data SettingsData
	got  bool // data has been read
	err  error
	at   time.Time // when the last read was asked for
	seq  int       // the latest read asked for: an older answer is dropped
	busy bool

	query  string
	typing bool   // the keys go to the search box
	sel    string // the chosen row's key
	top    int    // the first line of the rows drawn

	edit settingEdit
}

// settingEdit is the box that changes a setting, open while key is not empty.
type settingEdit struct {
	key, text string
	cursor    int // in the choices
}

type settingsMsg struct {
	seq  int
	data SettingsData
	err  error
}

// sections are the view's parts, in order: a key is in the first whose prefix it has.
var sections = []struct{ name, prefix string }{
	{"Foreman", "foreman."}, {"Harness", "harness."}, {"Pools", "pools."},
}

const policySection = "Project policy"

func (m *Model) openSettings() tea.Cmd {
	m.pane, m.detail, m.board, m.trends.open = streamPane{}, false, false, false
	m.leaveTalk()
	s := &m.set
	s.open, s.query, s.typing, s.sel, s.top, s.edit = true, "", false, "", 0, settingEdit{}
	s.busy = false // a read asked for before the view was left may be long gone
	return m.readSettings()
}

func (m *Model) closeSettings() {
	m.set.open, m.set.typing = false, false
	m.reveal()
}

// readSettings asks for the settings again, while the view is open.
func (m *Model) readSettings() tea.Cmd {
	s := &m.set
	if !s.open || s.read == nil {
		return nil
	}
	s.seq++
	s.busy, s.at = true, m.now()
	seq, read := s.seq, s.read
	return func() tea.Msg {
		data, err := read()
		return settingsMsg{seq: seq, data: data, err: err}
	}
}

// pollSettings is readSettings on the clock's tick.
func (m *Model) pollSettings() tea.Cmd {
	if m.set.busy || m.now().Sub(m.set.at) < settingsEvery {
		return nil
	}
	return m.readSettings()
}

func (m *Model) takeSettings(msg settingsMsg) {
	s := &m.set
	if msg.seq != s.seq {
		return
	}
	s.busy, s.err = false, msg.err
	s.data, s.got = msg.data, msg.err == nil
	m.revealSettings()
}

// settingRow is a row as listed: whether it is the project's policy, which nothing changes.
type settingRow struct {
	Setting
	policy  bool
	section string
}

// settingRows is the rows the search leaves, in the order drawn.
func (m Model) settingRows() []settingRow {
	q := strings.ToLower(strings.TrimSpace(m.set.query))
	match := func(s Setting) bool {
		return q == "" || strings.Contains(strings.ToLower(s.Key), q) || strings.Contains(strings.ToLower(s.About), q)
	}
	var out []settingRow
	for _, sec := range sections {
		for _, s := range m.set.data.Host {
			if strings.HasPrefix(s.Key, sec.prefix) && match(s) {
				out = append(out, settingRow{Setting: s, section: sec.name})
			}
		}
	}
	for _, s := range m.set.data.Policy {
		if match(s) {
			out = append(out, settingRow{Setting: s, policy: true, section: policySection})
		}
	}
	return out
}

// chosenSetting is the row under the cursor: the one last chosen while it is listed, else the
// first.
func (m Model) chosenSetting() (int, []settingRow) {
	rows := m.settingRows()
	i := slices.IndexFunc(rows, func(r settingRow) bool { return r.Key == m.set.sel })
	return max(0, i), rows
}

func (m *Model) stepSetting(d int) {
	i, rows := m.chosenSetting()
	if len(rows) == 0 {
		return
	}
	m.set.sel = rows[max(0, min(i+d, len(rows)-1))].Key
	m.revealSettings()
}

// searching says whether the keys go to the search box.
func (m Model) searching() bool { return m.set.open && m.set.typing && m.overlay() == nil }

func (m *Model) setQuery(q string) {
	m.set.query, m.set.top = q, 0
	m.revealSettings()
}

// searchKey takes a key while the search box has them. An arrow goes back to the rows.
func (m Model) searchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "ctrl+p", "up", "down":
		m.set.typing = false
		return m.key(msg)
	case "enter":
		m.set.typing = false
	case "esc":
		if m.set.query != "" {
			m.setQuery("")
		} else {
			m.set.typing = false
		}
	default:
		if q := typed(m.set.query, msg); q != m.set.query {
			m.setQuery(q)
		}
	}
	return m, nil
}

func (m Model) searchHints() [][2]string {
	esc := "leave the box"
	if m.set.query != "" {
		esc = "clear"
	}
	return [][2]string{{"enter", "to the settings"}, {"esc", esc}}
}

// settingsView is the view as a pane.
type settingsView struct{}

func (settingsView) own(Model) []binding { return []binding{{actFilter, []string{"/"}, "/"}} }

func (settingsView) does(m Model, a action) string {
	i, rows := m.chosenSetting()
	switch a {
	case actMove:
		return "choose"
	case actPage:
		return "page"
	case actTop:
		return "first"
	case actBottom:
		return "last"
	case actFilter:
		return "search"
	case actOpen:
		switch {
		case len(rows) == 0:
		case rows[i].policy:
			return "where it is set"
		default:
			return "change"
		}
	case actBack:
		if m.set.query != "" {
			return "clear the search"
		}
		return m.homeName()
	}
	return ""
}

func (settingsView) hinted(m Model) []named {
	out := []named{{act: actMove}}
	if i, rows := m.chosenSetting(); len(rows) > 0 && !rows[i].policy {
		out = append(out, named{act: actOpen})
	}
	return append(out, named{act: actFilter}, named{act: actBack}, named{act: actCommands})
}

func (settingsView) run(m *Model, a action, key string) tea.Cmd {
	d := 1
	if back1(key) {
		d = -1
	}
	switch a {
	case actMove:
		m.stepSetting(d)
	case actPage:
		m.stepSetting(d * max(1, m.listHeight()/3))
	case actTop:
		m.stepSetting(-len(m.settingRows()))
		m.set.top = 0
	case actBottom:
		m.stepSetting(len(m.settingRows()))
	case actFilter:
		m.set.typing = true
	case actOpen:
		m.openSetting()
	case actBack:
		if m.set.query != "" {
			m.setQuery("")
		} else {
			m.closeSettings()
		}
	}
	return nil
}

func (settingsView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	switch at := msg.Mouse(); at.Button {
	case tea.MouseWheelUp:
		m.stepSetting(-1)
	case tea.MouseWheelDown:
		m.stepSetting(1)
	case tea.MouseLeft:
		head := m.settingsHead(m.w)
		y := at.Y - bodyTop
		if y < len(head) {
			m.set.typing = true
			return nil
		}
		m.set.typing = false
		body, spans := m.settingsBody(m.w)
		y += m.settingsTop(len(body), spans) - len(head)
		i, rows := m.chosenSetting()
		for n, s := range spans {
			if y < s.from || y >= s.to {
				continue
			}
			if n == i { // a second click opens it, as elsewhere
				m.openSetting()
			} else {
				m.set.sel = rows[n].Key
				m.revealSettings()
			}
		}
	}
	return nil
}

func policyNote(key string) string {
	return clean(key) + " is set in .hyperion.toml through a pull request"
}

// openSetting opens the box that changes the chosen setting; policy has none.
func (m *Model) openSetting() {
	i, rows := m.chosenSetting()
	if len(rows) == 0 {
		return
	}
	r := rows[i]
	m.set.sel = r.Key
	if r.policy {
		m.conductor.note = policyNote(r.Key)
		return
	}
	m.set.edit = settingEdit{key: r.Key, text: r.Value}
	if n := slices.Index(r.Choices, r.Value); n >= 0 {
		m.set.edit.cursor = n
	}
}

// edited is the setting whose box is open.
func (m Model) edited() Setting {
	for _, s := range m.set.data.Host {
		if s.Key == m.set.edit.key {
			return s
		}
	}
	return Setting{Key: m.set.edit.key} // a read has dropped it: the command says why
}

const removeChoice = "remove the setting"

// confirmSetting shows the command that writes value, for a yes (palette.go).
func (m *Model) confirmSetting(s Setting, value string) {
	args := []string{"settings", "set", "-C", m.dir}
	if strings.HasPrefix(value, "-") {
		args = append(args, "--") // so that it is not read as a flag
	}
	var about []string
	if value == "" {
		about = append(about, "An empty value removes the setting, so that what comes after it applies again.")
	}
	if s.Note != "" {
		about = append(about, s.Note)
	}
	m.set.edit = settingEdit{}
	m.palette = palette{step: paletteConfirm, act: act{name: "change " + clean(s.Key)}, args: append(args, s.Key, value), about: about}
}

// settingEditKey takes a key while a setting's box is open. It takes every key itself.
func (m Model) settingEditKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	s, e := m.edited(), &m.set.edit
	last := len(s.Choices) // the entry that removes it
	switch key := msg.String(); {
	case key == "ctrl+c":
		return m, tea.Quit
	case key == "esc":
		m.set.edit = settingEdit{}
	case key == "enter":
		value := strings.TrimSpace(e.text)
		if len(s.Choices) > 0 {
			value = ""
			if e.cursor < last {
				value = s.Choices[e.cursor]
			}
		}
		m.confirmSetting(s, value)
	case len(s.Choices) == 0:
		e.text = typed(e.text, msg)
	case key == "up" || key == "k":
		e.cursor = max(0, e.cursor-1)
	case key == "down" || key == "j":
		e.cursor = min(last, e.cursor+1)
	}
	return m, nil
}

func (m *Model) pasteSetting(s string) {
	if len(m.edited().Choices) == 0 {
		m.set.edit.text += printable(s)
		return
	}
	m.conductor.note = notPasted
}

func (m Model) settingEditHints() [][2]string {
	if len(m.edited().Choices) > 0 {
		return [][2]string{{m.theme.Glyphs.Move, "choose"}, {"enter", "next"}, {"esc", "close"}}
	}
	return [][2]string{{"enter", "next"}, {"ctrl+u", "empty"}, {"esc", "close"}}
}

// settingEditView is the box as a pane over the body.
type settingEditView struct{}

func (settingEditView) own(Model) []binding                { return nil }
func (settingEditView) does(Model, action) string          { return "" }
func (settingEditView) run(*Model, action, string) tea.Cmd { return nil }

func (settingEditView) lines(m Model, _ int) []string {
	lines, at, _ := m.settingEditDraw()
	return m.theme.boxed(lines, min(max(1, m.w-2), boxWidth), at)
}

// settingEditDraw is the box's lines, the chosen one, and the line of the first choice.
func (m Model) settingEditDraw() (out []string, at, first int) {
	t, s, e := m.theme, m.edited(), m.set.edit
	room := max(1, min(m.w-3, boxWidth-2))
	add := func(style func(...string) string, text string) {
		for _, l := range wrapText(text, room) {
			out = append(out, " "+style(l))
		}
	}
	at, first = -1, -1
	if m.boxPadded() {
		out = append(out, "")
	}
	add(t.Group.Render, clean(s.Key))
	add(t.Muted.Render, clean(s.About))
	add(t.Item.Render, "now: "+orElse(clean(s.Value), "not set")+"  ("+clean(s.Source)+")")
	if s.Note != "" {
		add(t.Item.Render, "note: "+clean(s.Note))
	}
	out = append(out, "")
	if len(s.Choices) > 0 {
		first = len(out)
		for i, c := range append(slices.Clone(s.Choices), removeChoice) {
			mark := "  "
			if i == e.cursor {
				mark, at = t.Glyphs.Cursor+" ", len(out)
			}
			if i < len(s.Choices) && c == s.Value {
				c += "  (now)"
			}
			if i == e.cursor {
				out = append(out, " "+t.Selected.Render(mark+c))
			} else {
				out = append(out, " "+mark+c)
			}
		}
	} else {
		// The end of a long value is what is being typed, so it is wrapped, never cut.
		for _, l := range wrapText("> "+e.text+t.Glyphs.Cursor, room) {
			out = append(out, " "+t.Item.Render(l))
		}
		add(t.Muted.Render, "Emptied, the setting is removed.")
	}
	if m.boxPadded() {
		out = append(out, "")
	}
	return out, at, first
}

// mouse chooses the value clicked, and a click on the chosen one goes on, as enter does.
func (settingEditView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	at := msg.Mouse()
	_, _, first := m.settingEditDraw()
	if first < 0 {
		return nil
	}
	n := len(m.edited().Choices)
	switch at.Button {
	case tea.MouseWheelUp:
		m.set.edit.cursor = max(0, m.set.edit.cursor-1)
	case tea.MouseWheelDown:
		m.set.edit.cursor = min(n, m.set.edit.cursor+1)
	case tea.MouseLeft:
		i := at.Y - bodyTop - first
		switch {
		case i < 0 || i > n:
		case i == m.set.edit.cursor:
			next, cmd := m.settingEditKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			*m = next.(Model)
			return cmd
		default:
			m.set.edit.cursor = i
		}
	}
	return nil
}

// settingsHead is the search box, which stays while the rows scroll.
func (m Model) settingsHead(w int) []string {
	t, bg := m.theme, m.theme.Colours.Background
	box := t.Colours.Raised
	left := []seg{t.dim(" / ")}
	switch {
	case m.set.typing:
		left = append(left, t.bold(m.set.query), t.blue(t.Glyphs.Cursor))
	case m.set.query != "":
		left = append(left, t.bold(m.set.query))
	default:
		left = append(left, t.dim("search settings by name or description"))
	}
	var right []seg
	if m.set.query != "" && m.set.got {
		all := len(m.set.data.Host) + len(m.set.data.Policy)
		right = []seg{t.dim(fmt.Sprintf("%d of %d ", len(m.settingRows()), all))}
	}
	out := []string{t.fill(2, bg) + t.line(max(1, w-4), box, left, right) + t.fill(2, bg)}
	if m.roomy() {
		out = append([]string{t.fill(w, bg)}, out...)
	}
	return append(out, t.fill(w, bg))
}

// span is the lines of the rows that one setting has.
type span struct{ from, to int }

// settingsBody is the rows under the search box, and where on them each listed setting is.
func (m Model) settingsBody(w int) (out []string, spans []span) {
	t, bg := m.theme, m.theme.Colours.Background
	note := func(s seg) {
		for _, l := range wrapText(s.s, max(1, w-4)) {
			part := s
			part.s = l
			out = append(out, t.inset(w, 2, bg, []seg{part}, nil))
		}
	}
	switch {
	case m.set.read == nil:
		note(t.dim("The settings cannot be read here."))
		return out, nil
	case m.set.err != nil:
		note(t.red("cannot read the settings: " + clean(m.set.err.Error())))
		return out, nil
	case !m.set.got:
		note(t.dim("Reading the settings" + t.Glyphs.Ellipsis))
		return out, nil
	}
	sel, rows := m.chosenSetting()
	if len(rows) == 0 {
		note(t.dim("no setting matches \u201c" + clean(m.set.query) + "\u201d"))
		return out, nil
	}
	// The columns are as wide as all the rows need, so that they stand still under a search.
	name, value, source := 0, 0, 0
	for _, s := range slices.Concat(m.set.data.Host, m.set.data.Policy) {
		name = max(name, cells.StringWidth(clean(s.Key)))
		value = max(value, cells.StringWidth(orElse(clean(s.Value), "not set")))
		source = max(source, cells.StringWidth(clean(s.Source)))
	}
	wide := w >= settingsWide
	if wide {
		name, value, source = min(name, 32), min(value, w/6), min(source, 26)
	} else {
		name, source = min(name, max(12, w*2/5)), min(source, max(8, w*3/10))
		value = max(8, min(value, w-name-source-8))
	}
	cell := func(s seg, n int) []seg {
		s.s = padTo(s.s, n, t.Glyphs.Ellipsis)
		return []seg{s, t.text("  ")}
	}
	section := ""
	for i, r := range rows {
		if r.section != section {
			if section != "" {
				out = append(out, t.inset(w, 2, bg, []seg{t.border(strings.Repeat(t.Glyphs.Line, max(0, w-4)))}, nil))
			}
			section = r.section
			head := []seg{t.head(section)}
			if r.policy {
				head = append(head, t.dim("   read-only, from .hyperion.toml in this checkout"))
			}
			out = append(out, t.inset(w, 2, bg, head, nil))
		}
		on, mark := bg, "  "
		if i == sel {
			on, mark = t.Colours.Selected, t.Glyphs.Cursor+" "
		}
		key, val, about, src := clean(r.Key), orElse(clean(r.Value), "not set"), clean(r.About), clean(r.Source)
		ks, vs, as, ss := t.text(key), t.bold(val), t.second(about), t.dim(src)
		if r.Value == "" {
			vs = t.dim(val)
		}
		if r.policy {
			ks, vs, as = t.dim(key), t.dim(val), t.dim(about)
		}
		span := span{from: len(out)}
		row := func(left []seg) {
			out = append(out, t.line(w, on, left, nil))
		}
		// Under a row of one line its notes stand under the value; a row of two has them under its
		// name, where they have the width.
		indent := 4
		if wide {
			indent += name
		}
		under := func(s seg) {
			for _, l := range wrapText(s.s, max(1, w-indent-2)) {
				part := s
				part.s = l
				row([]seg{t.text(strings.Repeat(" ", indent)), part})
			}
		}
		lead := []seg{t.blue(mark)}
		lead = append(lead, cell(ks, name)...)
		lead = append(lead, cell(vs, value)...)
		cut, short := cells.StringWidth(val) > value || cells.StringWidth(key) > name, false
		if wide {
			room := max(0, w-segsWidth(lead)-source-4)
			short = cells.StringWidth(about) > room
			lead = append(lead, cell(as, room)...)
			row(append(lead, cell(ss, source)...))
		} else {
			row(append(lead, cell(ss, source)...))
			under(as)
		}
		if r.Note != "" {
			under(t.text("note: " + clean(r.Note)))
		}
		if i == sel {
			// What the row had no room for, and where the value is from.
			if cut {
				under(t.text(key + " = " + val))
			}
			if short {
				under(t.second(about))
			}
			if r.Path != "" {
				under(t.dim("from " + clean(r.Path)))
			}
		}
		span.to = len(out)
		spans = append(spans, span)
	}
	return out, spans
}

// settingsTop is the first line of the rows on screen: the one scrolled to, moved as far as the
// chosen row needs, with the heading above the first row of a section.
func (m Model) settingsTop(lines int, spans []span) int {
	h := max(1, m.listHeight()-len(m.settingsHead(m.w)))
	top := m.set.top
	if i, rows := m.chosenSetting(); i < len(spans) {
		from := spans[i].from
		if i == 0 || rows[i-1].section != rows[i].section {
			from = max(0, from-2)
		}
		top = max(min(top, from), min(spans[i].to-h, spans[i].from))
	}
	return max(0, min(top, lines-h))
}

func (m *Model) revealSettings() {
	if !m.set.open {
		return
	}
	body, spans := m.settingsBody(m.w)
	m.set.top = m.settingsTop(len(body), spans)
}

func (settingsView) lines(m Model, w int) []string {
	body, spans := m.settingsBody(w)
	return append(m.settingsHead(w), body[m.settingsTop(len(body), spans):]...)
}
