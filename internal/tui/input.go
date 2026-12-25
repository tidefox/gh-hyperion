package tui

import (
	"strconv"
	"strings"
	"unicode"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// The conductor's text box: several lines, with pasted text kept as it was. Enter is not its
// key: talk.go sends on it. ctrl+j, alt+enter or shift+enter starts a new line; not every
// terminal tells shift+enter from enter. A bubbles textarea holds the text, wraps it and
// scrolls it; its cursor is the terminal's own.

// boxRows is the most lines of text the box shows; longer text scrolls with the cursor.
const boxRows = 6

// textBox is empty when zero. A copy of one that holds text shares it.
type textBox struct{ ta *textarea.Model }

func (b textBox) String() string {
	if b.ta == nil {
		return ""
	}
	return b.ta.Value()
}

// area is the box's textarea, made when there is none.
func (b *textBox) area() *textarea.Model {
	if b.ta == nil {
		ta := textarea.New()
		ta.SetStyles(textarea.Styles{}) // the terminal's own text, on no surface
		ta.SetVirtualCursor(false)
		ta.ShowLineNumbers = false
		ta.CharLimit, ta.MaxWidth = 0, 0 // hyp lane say has the last word on a note's length
		ta.DynamicHeight, ta.MinHeight, ta.MaxHeight = true, 1, boxRows
		ta.Prompt = ""
		ta.Focus()
		b.ta = &ta
	}
	return b.ta
}

// settle scrolls a textarea to its cursor after its text or size changed.
func settle(ta *textarea.Model) {
	ta.View() // the viewport scrolls only over what it was last given
	ta.SetHeight(ta.Height())
}

// typedText is text as the box holds it: line ends as newlines and the rest as cleanOutput
// leaves it, so what is shown is what is sent.
func typedText(s string) string {
	return cleanOutput(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s))
}

// unseen says whether r shows nothing, or turns the text around it: the controls of the text's
// direction, the tag characters, and the spaces and joiners of no width. Text that holds one is
// not what it looks like. The joiner and the variation selectors that emoji need are not among
// them.
func unseen(r rune) bool {
	switch {
	case r == 0x061C, r == 0x200B, r == 0x200E, r == 0x200F, r == 0xFEFF,
		r >= 0x202A && r <= 0x202E, r >= 0x2060 && r <= 0x2069, r >= 0xE0000 && r <= 0xE007F:
		return true
	}
	return false
}

func withoutUnseen(s string) string {
	return strings.Map(func(r rune) rune {
		if unseen(r) {
			return -1
		}
		return r
	}, s)
}

func (b *textBox) insert(s string) {
	ta := b.area()
	ta.InsertString(typedText(s))
	settle(ta)
}

// keyText is what a key types: its text, or the character of an alt chord.
func keyText(msg tea.KeyPressMsg) string {
	switch {
	case msg.Text != "":
		return msg.Text
	case msg.Mod == tea.ModAlt && unicode.IsPrint(msg.Code):
		return string(msg.Code)
	case msg.Mod == tea.ModAlt|tea.ModShift && unicode.IsPrint(msg.Code):
		return string(unicode.ToUpper(msg.Code))
	}
	return ""
}

// notPasted says that pasted text went nowhere.
const notPasted = "nothing pasted: no text box has the keys"

// paste puts pasted text into whichever text input has the keys, cleaned by typedText; a
// conversation of the conductor's, or a note that waits for its yes, goes back to its box for it.
// It is never read as keys, and sends nothing.
func (m *Model) paste(s string) {
	m.conductor.note = ""
	s = typedText(s)
	switch {
	case s == "":
	case m.palette.step != paletteClosed:
		m.pastePalette(s)
	case m.overlay() == pane(settingEditView{}):
		m.pasteSetting(s)
	case m.searching():
		m.setQuery(m.set.query + printable(s))
	case m.filtering():
		m.setFilter(m.bd.filter + printable(s))
	case m.focused() == pane(talkView{}):
		m.enterBox()
		m.typeOn()
		m.talk.cur.box.insert(s)
	case m.noting() && m.draft().step != noteRunning:
		d := m.draft()
		d.step, d.refused = noteEdit, ""
		d.box.insert(s)
	default:
		m.conductor.note = notPasted
	}
}

// key applies an editing key and says whether it was one. Up on the first line and down on
// the last are not: they scroll the conversation.
func (b *textBox) key(msg tea.KeyPressMsg) bool {
	if s := keyText(msg); s != "" {
		b.insert(s)
		return true
	}
	ta := b.area()
	switch msg.String() {
	case "ctrl+j", "alt+enter", "shift+enter":
		b.insert("\n")
		return true
	case "up":
		if ta.Line() == 0 && ta.LineInfo().RowOffset == 0 {
			return false
		}
	case "down":
		if l := ta.LineInfo(); ta.Line() == ta.LineCount()-1 && l.RowOffset >= l.Height-1 {
			return false
		}
	case "ctrl+u":
		if ta.Column() == 0 {
			return true // it cuts to the start of the line, and joins none
		}
	case "shift+backspace":
		msg = tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "backspace", "delete", "left", "right", "home", "ctrl+a", "end", "ctrl+e", "ctrl+w":
	default:
		return false
	}
	*ta, _ = ta.Update(msg)
	return true
}

// rows is the box's lines at w cells, at most boxRows of them around the cursor. With focus, the
// line that holds the cursor is marked with its cell (cursorAt). An empty box has one empty line.
func (b *textBox) rows(w int, focus bool) []string {
	out := []string{""}
	row, col := 0, 0
	if b.String() != "" {
		ta := b.area()
		ta.SetWidth(max(1, w-1)) // a cell is the cursor's
		settle(ta)
		out = strings.Split(ansi.Strip(ta.View()), "\n")
		for i := range out {
			out[i] = strings.TrimRight(out[i], " ")
		}
		c := ta.Cursor()
		row, col = c.Y, c.X
	}
	if focus && row >= 0 && row < len(out) {
		out[row] = cursorAt(col, out[row])
	}
	return out
}

// composer is a text box as every view draws it: raised, an empty line above and below the text.
// An empty one says hint, and send at its end. Where there are no surfaces a mark stands before
// the text.
func (t Theme) composer(b *textBox, w int, focus bool, hint, send string) []string {
	on := t.Colours.Raised
	lead := "  "
	if on == "" {
		lead = "> "
	}
	empty := b.String() == ""
	out := []string{t.fill(w, on)}
	for i, l := range b.rows(w-4, focus) {
		left, right := []seg{t.text(lead)}, []seg{t.text("  ")}
		mark := ""
		if at := strings.Index(l, cursorClose); at >= 0 {
			at += len(cursorClose)
			mark, l = l[:at], l[at:]
		}
		if i > 0 {
			left[0].s = "  "
		}
		if empty {
			left = append(left, t.dim(hint))
			right = []seg{t.dim(send + "  ")}
		} else {
			left = append(left, t.text(l))
		}
		line := t.line(w, on, left, right)
		if mark != "" { // the text starts past the lead
			col, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(mark, cursorOpen), cursorClose))
			line = cursorAt(col+len(lead), line)
		}
		out = append(out, line)
	}
	return append(out, t.fill(w, on))
}

// A pane says where the terminal's cursor goes by marking one of its lines with cursorAt. The
// mark takes no cells, so it goes wherever the line is put; takeCursor finds it on the drawn
// screen and takes it out. A line that is cut off takes its mark with it.
const (
	cursorOpen  = "\x1b_hyp-cursor;"
	cursorClose = "\x1b\\"
)

// cursorAt marks line as holding the cursor, col cells in from its start.
func cursorAt(col int, line string) string {
	return cursorOpen + strconv.Itoa(col) + cursorClose + line
}

// takeCursor is the screen without its cursor mark, and the cursor the mark asks for, nil when
// there is none. Its shape is a blinking bar: Bubble Tea has no way to leave the terminal's.
func takeCursor(screen string) (string, *tea.Cursor) {
	before, rest, found := strings.Cut(screen, cursorOpen)
	if !found {
		return screen, nil
	}
	n, after, _ := strings.Cut(rest, cursorClose)
	col, _ := strconv.Atoi(n)
	line := before[strings.LastIndexByte(before, '\n')+1:]
	c := tea.NewCursor(cells.StringWidth(line)+col, strings.Count(before, "\n"))
	c.Shape = tea.CursorBar
	return before + after, c
}
