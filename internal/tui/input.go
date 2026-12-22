package tui

import (
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// The conductor's text box: several lines, with pasted text kept as it was. Enter is not its
// key: talk.go sends on it. ctrl+j or alt+enter starts a new line, since a terminal does not
// tell shift+enter from enter.

// boxRows is the most lines of text the box shows; longer text scrolls with the cursor.
const boxRows = 6

type textBox struct {
	r  []rune
	at int // the cursor, as an index into r
}

func (b textBox) String() string { return string(b.r) }

// typedText is text as the box holds it: line ends as newlines, no escape sequences and no
// other control characters, so what is shown is what is sent.
func typedText(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", "    ").Replace(ansi.Strip(s))
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func (b *textBox) insert(s string) {
	in := []rune(typedText(s))
	b.r = slices.Insert(slices.Clone(b.r), b.at, in...)
	b.at += len(in)
}

func (b *textBox) cut(from, to int) {
	b.r = slices.Delete(slices.Clone(b.r), from, to)
	b.at = from
}

// lineStart and lineEnd are the ends of the typed line that holds i.
func (b textBox) lineStart(i int) int {
	for i > 0 && b.r[i-1] != '\n' {
		i--
	}
	return i
}

func (b textBox) lineEnd(i int) int {
	for i < len(b.r) && b.r[i] != '\n' {
		i++
	}
	return i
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

// paste puts pasted text into whichever text input has the keys, cleaned by typedText. It is
// never read as keys, and sends nothing.
func (m *Model) paste(s string) {
	m.conductor.note = ""
	s = typedText(s)
	switch {
	case m.palette.step != paletteClosed:
		m.pastePalette(s)
	case m.typing():
		m.talk.cur.box.insert(s)
	case m.noting():
		if d := m.draft(); d.step == noteEdit && s != "" {
			d.box.insert(s)
			d.refused = ""
		}
	}
}

// key applies an editing key and says whether it was one. Up on the first typed line and down
// on the last are not: they scroll the conversation.
func (b *textBox) key(msg tea.KeyPressMsg) bool {
	if s := keyText(msg); s != "" {
		b.insert(s)
		return true
	}
	switch msg.String() {
	case "ctrl+j", "alt+enter", "shift+enter":
		b.insert("\n")
	case "backspace", "shift+backspace":
		if b.at > 0 {
			b.cut(b.at-1, b.at)
		}
	case "delete":
		if b.at < len(b.r) {
			b.cut(b.at, b.at+1)
		}
	case "left":
		b.at = max(0, b.at-1)
	case "right":
		b.at = min(len(b.r), b.at+1)
	case "home", "ctrl+a":
		b.at = b.lineStart(b.at)
	case "end", "ctrl+e":
		b.at = b.lineEnd(b.at)
	case "ctrl+u":
		b.cut(b.lineStart(b.at), b.at)
	case "ctrl+w":
		i := b.at
		for i > 0 && unicode.IsSpace(b.r[i-1]) {
			i--
		}
		for i > 0 && !unicode.IsSpace(b.r[i-1]) {
			i--
		}
		b.cut(i, b.at)
	case "up":
		start := b.lineStart(b.at)
		if start == 0 {
			return false
		}
		prev := b.lineStart(start - 1)
		b.at = min(prev+b.at-start, start-1)
	case "down":
		end := b.lineEnd(b.at)
		if end == len(b.r) {
			return false
		}
		b.at = min(end+1+b.at-b.lineStart(b.at), b.lineEnd(end+1))
	default:
		return false
	}
	return true
}

// view is the box's text at w cells, at most boxRows lines around the cursor, which is drawn
// when cursor is not "". An empty box shows hint.
func (b textBox) view(w int, cursor, hint string) []string {
	room := max(1, w-4) // the prompt, and a cell for the cursor
	if len(b.r) == 0 {
		return []string{" > " + cursor + ansi.Truncate(hint, max(0, room-1), "")}
	}
	var rows []string
	on, col, width := 0, 0, 0
	var line []rune
	end := func() {
		rows = append(rows, string(line))
		line, width = nil, 0
	}
	for i := 0; ; i++ {
		var r rune
		if i < len(b.r) {
			r = b.r[i]
		}
		n := ansi.StringWidth(string(r))
		if i < len(b.r) && r != '\n' && width+n > room {
			end()
		}
		if i == b.at {
			on, col = len(rows), len(line)
		}
		if i == len(b.r) {
			end()
			break
		}
		if r == '\n' {
			end()
			continue
		}
		line, width = append(line, r), width+n
	}
	first := max(0, min(on-boxRows+1, len(rows)-boxRows))
	var out []string
	for i := first; i < len(rows) && len(out) < boxRows; i++ {
		s := rows[i]
		if i == on && cursor != "" {
			r := []rune(s)
			s = string(r[:col]) + cursor + string(r[col:])
		}
		lead := "   "
		if i == 0 {
			lead = " > "
		}
		out = append(out, lead+s)
	}
	return out
}
