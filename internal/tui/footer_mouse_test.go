package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// footAt is the column of the hint's first cell on the bottom line, and that line.
func footAt(t *testing.T, m Model, hint string) (x, y int) {
	t.Helper()
	before, _, found := strings.Cut(footOf(m), hint)
	if !found {
		t.Fatalf("no %q in the bottom line: %q", hint, footOf(m))
	}
	return ansi.StringWidth(before), m.h - 1
}

// clickAt clicks at x, y and delivers what the click started.
func clickAt(m Model, x, y int) Model {
	next, cmd := m.Update(leftClick(x, y))
	return talkDeliver(next.(Model), cmd)
}

func clickFoot(t *testing.T, m Model, hint string) Model {
	t.Helper()
	x, y := footAt(t, m, hint)
	return clickAt(m, x, y)
}

func TestAClickOnAHintInTheLanesDoesWhatItsKeyDoes(t *testing.T) {
	m := start(t, 130, 30, testView())
	for hint, key := range map[string]string{"ctrl+p": "ctrl+p", "n next": "n"} {
		if got, want := plain(clickFoot(t, m, hint)), plain(press(m, key)); got != want {
			t.Errorf("click on %q:\n%s\nwant, as %s does:\n%s", hint, got, key, want)
		}
	}
}

func TestAClickElsewhereOnTheBottomLineDoesNothing(t *testing.T) {
	m := start(t, 130, 30, testView())
	before := plain(m)
	x, y := footAt(t, m, "ctrl+p")
	move, _ := footAt(t, m, m.theme.Glyphs.Move)
	for name, at := range map[string]int{"a hint of two keys": move, "the gap": x - 2, "the margin": 0, "past the hints": m.w - 1} {
		if got := plain(clickAt(m, at, y)); got != before {
			t.Errorf("a click on %s changed the screen:\n%s", name, got)
		}
	}
}

func TestAClickOnAHintOfTheBoard(t *testing.T) {
	m := boardOn(t, 160, 44, draftView())
	if got := clickFoot(t, m, m.theme.Glyphs.MoveAll); plain(got) != plain(m) {
		t.Errorf("a click on move did something:\n%s", plain(got))
	}
	got := clickFoot(t, m, "/ filter")
	if !got.filtering() {
		t.Fatalf("the filter has no keys:\n%s", plain(got))
	}
	// The filter is typed: its hints take clicks and put nothing in it.
	got = press(got, "w")
	if kept := clickFoot(t, got, "enter keep"); kept.filtering() || kept.bd.filter != "w" {
		t.Errorf("enter keep left %q, typing %v", kept.bd.filter, kept.filtering())
	}
	if cleared := clickFoot(t, got, "esc clear"); cleared.filtering() || cleared.bd.filter != "" {
		t.Errorf("esc clear left %q, typing %v", cleared.bd.filter, cleared.filtering())
	}
}

func TestAClickOnAHintUnderATextBox(t *testing.T) {
	m, s := noteOn(t, true, 130, lanerec.RunnerHeadless)
	m = do(m, "m", "wait")
	if m = clickFoot(t, m, "enter send"); !strings.Contains(plain(m), "run it? y/n") {
		t.Fatalf("enter send showed no command:\n%s", plain(m))
	}
	m = clickFoot(t, m, "n back to the box")
	if got := m.note.drafts[streamItem].box.String(); got != "wait" {
		t.Errorf("the box holds %q", got)
	}
	m = clickFoot(t, do(m, "enter"), "y run")
	if len(s.calls) != 1 {
		t.Errorf("y run ran %q", s.calls)
	}
}

func TestAClickedAnswerInTheConductorsBoxIsNotTyped(t *testing.T) {
	r := &ran{}
	m, _ := twoCards(t, 60, r)
	armed := clickFoot(t, m, "y accept")
	if armed.talk.arm.key != "y" || len(r.calls) != 0 || strings.Contains(plain(armed), "> y") {
		t.Fatalf("armed %q, ran %q:\n%s", armed.talk.arm.key, r.calls, plain(armed))
	}
	if typed := press(armed, "x"); typed.talk.cur.box.String() != "x" {
		t.Errorf("the box holds %q after a clicked y and a typed x", typed.talk.cur.box.String())
	}
	armed.talk.cur.box = textBox{} // the models share the conversation
	if clickFoot(t, armed, "enter runs it"); len(r.calls) != 1 {
		t.Errorf("enter runs it applied %v", applied(r))
	}
}

func TestAClickOnAHintOfThePalette(t *testing.T) {
	f := &fakeHyp{}
	m := paletteOn(t, f, nil)
	if got := clickFoot(t, m, "esc close"); got.palette.step != paletteClosed {
		t.Fatalf("esc close left the palette open:\n%s", plain(got))
	}
	m = clickFoot(t, m, "enter choose")
	if m.palette.step == paletteAsk {
		if m.palette.text != "" {
			t.Fatalf("the click typed %q", m.palette.text)
		}
		m = clickFoot(t, press(m, "why"), "enter next")
	}
	if m.palette.step != paletteConfirm || m.palette.filter != "" {
		t.Fatalf("no command to confirm, filter %q:\n%s", m.palette.filter, plain(m))
	}
	if clickFoot(t, m, "y run"); len(f.calls) != 1 {
		t.Errorf("y run ran %q", f.calls)
	}
}

func TestADoubleClickOnAYesRunsItOnceAndNothingElse(t *testing.T) {
	now := testNow
	f := &fakeHyp{}
	m := paletteOn(t, f, nil)
	m.now, m.settle = func() time.Time { return now }, yesAfter
	m = press(m, "enter")
	if m.palette.step == paletteAsk {
		m = press(m, "why", "enter")
	}
	x, y := footAt(t, m, "y run")
	// A click that comes as soon as the command did is no yes.
	if m = clickAt(m, x, y); len(f.calls) != 0 {
		t.Fatalf("ran %q at once", f.calls)
	}
	m = press(m, "z") // any key takes the reason off the line
	now = now.Add(time.Second)
	next, run := m.Update(leftClick(x, y))
	if run == nil {
		t.Fatalf("y run ran nothing:\n%s", plain(next.(Model)))
	}
	now = now.Add(100 * time.Millisecond)
	// "ctrl+c quit" is there by now.
	if _, cmd := next.(Model).Update(leftClick(x, y)); cmd != nil {
		t.Errorf("the second click did something:\n%s", plain(next.(Model)))
	}
}
