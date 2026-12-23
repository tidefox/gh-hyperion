package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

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
