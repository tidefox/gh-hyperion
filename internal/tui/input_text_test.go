package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func TestPastedTextIsNeverDroppedWithoutAWord(t *testing.T) {
	paste := func(m Model, s string) Model { return send(m, tea.PasteMsg{Content: s}) }

	// A note that waits for its yes goes back to the box, with the text added.
	m, s := noteOn(t, true, 100, lanerec.RunnerHeadless)
	m = paste(do(m, "m", "one", "enter"), " and two")
	has(t, plain(m), []string{"> one and two"}, []string{"run it?"})
	if m = do(m, "enter"); len(s.calls) != 0 {
		t.Fatalf("a paste sent %q", s.calls)
	}
	has(t, plain(m), []string{"'one and two'", "run it? y/n"}, nil)

	// In the conductor's conversation it enters the box, whatever else had the keys.
	for name, keys := range map[string][]string{"the card": {"enter"}, "scrolling": {"esc"}} {
		r := &ran{}
		m, f := proposed(t, 100, 40, r)
		sent := len(f.sent)
		m = paste(do(m, keys...), "yes, split it")
		if m.talk.cur.box.String() != "yes, split it" || !m.typing() || len(f.sent) != sent || len(r.calls) != 0 {
			t.Errorf("%s: the box has %q", name, m.talk.cur.box.String())
		}
	}

	// Where there is no box, it is said.
	m, _ = noteOn(t, true, 100, lanerec.RunnerHeadless)
	has(t, plain(paste(m, "hello")), []string{"nothing pasted"}, nil)
	has(t, plain(paste(do(m, "ctrl+p", "stop", "enter"), "y")), []string{"nothing pasted", "run it? y/n"}, nil)
}

// What is shown is what is sent, and a title cannot turn the line it is on.
func TestUnseenCharactersAreDropped(t *testing.T) {
	const hidden = "a\u202eb\u2066c\u200bd\u200ee\U000E0041f\ufeffg"
	const emoji = "\U0001F469\u200d\U0001F4BB \u2764\ufe0f"
	for name, f := range map[string]func(string) string{"clean": clean, "cleanOutput": cleanOutput, "typedText": typedText} {
		if got := f(hidden + " " + emoji); got != "abcdefg "+emoji {
			t.Errorf("%s: %q", name, got)
		}
	}
	m := talking(t, 130, 40, &fakeTalker{}, nil, Options{})
	m = send(do(m, "c"), tea.PasteMsg{Content: "hi" + hidden})
	if got := m.talk.cur.box.String(); got != "hiabcdefg" {
		t.Errorf("the box holds %q", got)
	}
	v := testView()
	v.Groups[1].Items[0].Title = "feat: \u202ewidget sizes"
	if strings.Contains(send(m, viewMsg{v: v, changed: true}).View().Content, "\u202e") {
		t.Error("a title's control of direction reached the screen")
	}
}
