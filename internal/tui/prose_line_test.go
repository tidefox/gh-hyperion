package tui

import "testing"

// The risk: a lane's row in the list shows the marks of its markdown.
func TestProseLineIsTheFirstWordsWithoutMarks(t *testing.T) {
	for in, want := range map[string]string{
		"## Plan\n- add the **sizes** to `list.go`\n- run": "add the sizes to list.go",
		"## Plan":                         "Plan",
		"One line\nand its rest.\n\nMore": "One line and its rest.",
		"| a | b |\n|---|---|\n| 1 | 2 |": "| a | b | |---|---| | 1 | 2 |",
		"":                                "",
		"bad\x1b[31mred":                  "badred",
	} {
		if got := proseLine(in); got != want {
			t.Errorf("proseLine(%q) = %q, want %q", in, got, want)
		}
	}
}
