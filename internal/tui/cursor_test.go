package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

var cursorWidths = []int{160, 120, 80}

// atCursor is the cursor's screen line, cut at the cursor: what is drawn before it and from it.
func atCursor(t *testing.T, m Model) (before, from string) {
	t.Helper()
	v := m.View()
	if v.Cursor == nil {
		t.Fatalf("no cursor:\n%s", plain(m))
	}
	rows := strings.Split(ansi.Strip(v.Content), "\n")
	if v.Cursor.Y < 0 || v.Cursor.Y >= len(rows) {
		t.Fatalf("cursor on line %d of %d", v.Cursor.Y, len(rows))
	}
	line := rows[v.Cursor.Y]
	return ansi.Cut(line, 0, v.Cursor.X), ansi.Cut(line, v.Cursor.X, ansi.StringWidth(line))
}

// cursorAfter checks that the cursor's line has before right in front of the cursor and from
// right at it.
func cursorAfter(t *testing.T, m Model, before, from string) {
	t.Helper()
	b, f := atCursor(t, m)
	if !strings.HasSuffix(b, before) || !strings.HasPrefix(f, from) {
		t.Errorf("the cursor is between %q and %q, want %q and %q:\n%s", b, f, before, from, plain(m))
	}
}

// boxAt is the conductor's box with the keys, at w cells.
func boxAt(t *testing.T, w int) Model {
	t.Helper()
	return do(talking(t, w, 30, &fakeTalker{}, nil, Options{}), "c")
}

func TestTheCursorIsWhereTheBoxDrawsIt(t *testing.T) {
	for _, w := range cursorWidths {
		m := boxAt(t, w)
		cursorAfter(t, m, " > ", "Ask the conductor")
		m = do(m, "hello")
		cursorAfter(t, m, " > hello", " ")
		m = send(send(m, tea.KeyPressMsg{Code: tea.KeyLeft}), tea.KeyPressMsg{Code: tea.KeyLeft})
		cursorAfter(t, m, " > hel", "lo")
		m = send(m, tea.KeyPressMsg{Code: tea.KeyHome})
		cursorAfter(t, m, " > ", "hello")
		if c := m.View().Cursor; c.Shape != tea.CursorBar || !c.Blink {
			t.Errorf("width %d: cursor %+v", w, c)
		}
		if got := m.View().Content; strings.Contains(got, cursorOpen) || strings.Contains(got, "\x1b[7m") {
			t.Errorf("width %d: a mark or a drawn cursor is left on the screen", w)
		}
	}
}

func TestTheCursorFollowsWrappedAndWideText(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"words": strings.Repeat("widget sizes and colours ", 12) + "end",
		"Thai":  strings.Repeat("สวัสดีที่นี่ ", 20) + "ครับ",
		"CJK":   strings.Repeat("漢字テキスト", 30) + "終",
		"mixed": strings.Repeat("ab 漢字 ที่ ", 20) + "z",
	} {
		for _, w := range cursorWidths {
			m := boxAt(t, w)
			typed := []rune(text)
			for i, r := range typed {
				m = do(m, string(r))
				// A space may end a row, and a mark draws with the character before it.
				if r == ' ' || ansi.StringWidth(string(r)) == 0 {
					continue
				}
				c := m.View().Cursor
				if c == nil {
					t.Fatalf("%s at %d: no cursor after %q", name, w, string(typed[:i+1]))
				}
				before, _ := atCursor(t, m)
				// The character just typed ends in the cell before the cursor, or at the end of
				// the row above when it filled that one.
				if s := strings.TrimRight(before, " "); s == "" || strings.HasSuffix(s, "|") {
					above := strings.Split(plain(m), "\n")[c.Y-1]
					before = strings.TrimRight(ansi.Cut(above, c.X, c.X+m.mainWidth()-4), " ")
					c.X = ansi.StringWidth(before) // to look at its end
					if !strings.HasSuffix(before, string(r)) {
						t.Fatalf("%s at %d, %d typed: a new row, but the one above ends %q, not %q:\n%s", name, w, i+1, before, string(r), plain(m))
					}
				}
				if !strings.Contains(ansi.Cut(before, max(0, c.X-3), c.X), string(r)) {
					t.Fatalf("%s at %d, %d typed: the cursor is after %q, not %q:\n%s", name, w, i+1, before, string(r), plain(m))
				}
			}
			before, from := atCursor(t, m) // the text ends short of a full row
			if strings.TrimSpace(ansi.Cut(from, 0, 1)) != "" || !strings.HasSuffix(before, string(typed[len(typed)-1])) {
				t.Errorf("%s at %d: the cursor is between %q and %q", name, w, before, from)
			}
		}
	}
}

func TestTheCursorStaysInAScrolledBox(t *testing.T) {
	for _, w := range cursorWidths {
		m := boxAt(t, w)
		for _, l := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine"} {
			m = do(m, l, "newline")
		}
		m = do(m, "ten")
		has(t, plain(m), []string{"five", "ten"}, []string{"four"}) // six rows
		cursorAfter(t, m, "  ten", "")
		bottom := m.View().Cursor.Y
		for range 7 {
			m = do(m, "up")
		}
		cursorAfter(t, m, "> thr", "ee")
		has(t, plain(m), []string{"three", "eight"}, []string{"nine"})
		if y := m.View().Cursor.Y; y != bottom-5 {
			t.Errorf("width %d: the cursor is on line %d, the box starts at %d", w, y, bottom-5)
		}
		m = do(m, "up", "up")
		cursorAfter(t, m, " > one", "")
	}
}

func TestUpAndDownLeaveTheBoxAtItsEnds(t *testing.T) {
	b := textBox{}
	b.insert("abc\nde")
	up, down := tea.KeyPressMsg{Code: tea.KeyUp}, tea.KeyPressMsg{Code: tea.KeyDown}
	if b.key(down) || !b.key(up) || b.key(up) || !b.key(down) {
		t.Error("up and down did not stop at the first and last lines")
	}
}

func TestTheCursorIsInTheNoteBox(t *testing.T) {
	for _, w := range cursorWidths {
		m, _ := noteOn(t, true, w, lanerec.RunnerHeadless)
		if m.View().Cursor != nil {
			t.Errorf("width %d: a cursor before the box has the keys", w)
		}
		m = press(m, "m")
		cursorAfter(t, m, " > ", "Say something to this lane")
		m = press(m, "mind the ที่ 漢字")
		cursorAfter(t, m, " > mind the ที่ 漢字", "")
		m = press(m, " "+strings.Repeat("and the cache ", 12)+"too")
		cursorAfter(t, m, "too", "")
		// The command waits for a yes: nothing is being typed.
		if m = press(m, "enter"); m.View().Cursor != nil {
			t.Errorf("width %d: a cursor on the confirm step", w)
		}
		if m = press(m, "n", "esc"); m.View().Cursor != nil {
			t.Errorf("width %d: a cursor after esc", w)
		}
	}
}

func TestNoCursorWithoutABoxToTypeIn(t *testing.T) {
	for _, w := range cursorWidths {
		m := boxAt(t, w)
		for name, got := range map[string]Model{
			"the list":   talking(t, w, 30, &fakeTalker{}, nil, Options{}),
			"after esc":  do(m, "hello", "esc"),
			"under acts": do(m, "ctrl+p"),
		} {
			if c := got.View().Cursor; c != nil {
				t.Errorf("width %d, %s: cursor at %d,%d", w, name, c.X, c.Y)
			}
		}
	}
}
