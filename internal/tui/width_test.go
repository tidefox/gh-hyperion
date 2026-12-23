package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// The renderer counts by wcwidth until the terminal says that it draws whole characters (mode
// 2027). A line counted in any other way is cut or pushed aside.
func TestLinesAreMeasuredAsTheRendererMeasuresThem(t *testing.T) {
	t.Cleanup(func() { cells = ansi.WcWidth })
	const thai = "งานนี้ทำงานซ้ำตามคำสั่ง และจำเป็นต้องนำไปใช้ 👩‍💻 "
	m := look{stream: []string{lineTurn, sayLine(20, strings.Repeat(thai, 6)),
		callLine(19, "a", "Bash", map[string]any{"command": "scripts/seed.sh", "description": strings.Repeat(thai, 5)}), answerLine(18, "a", thai, false),
	}}.open(t, 160, 44)
	check := func(by ansi.Method) {
		t.Helper()
		for i, l := range strings.Split(m.View().Content, "\n") {
			if n := by.StringWidth(l); n != 160 {
				t.Errorf("line %d is %d cells: %q", i, n, ansi.Strip(l))
			}
		}
	}
	check(ansi.WcWidth)
	m = send(m, tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModeNotRecognized})
	check(ansi.WcWidth)
	m = send(m, tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModeReset})
	check(ansi.GraphemeWidth)
}

// A Thai word is not broken at its sara am, whichever way cells are counted, and no word is lost.
func TestProseWrapsThaiAsOneWord(t *testing.T) {
	t.Cleanup(func() { cells = ansi.WcWidth })
	for _, cells = range []ansi.Method{ansi.WcWidth, ansi.GraphemeWidth} {
		var got []string
		for _, l := range markdown(NewTheme(PlainGlyphs()), "ทำงานนี้ซ้ำ ทำงานนี้ซ้ำ ทำงานนี้ซ้ำ", 10) {
			got = append(got, strings.TrimSpace(ansi.Strip(l)))
		}
		if want := "ทำงานนี้ซ้ำ|ทำงานนี้ซ้ำ|ทำงานนี้ซ้ำ"; strings.Join(got, "|") != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
