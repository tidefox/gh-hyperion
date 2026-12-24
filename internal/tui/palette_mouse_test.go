package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// cellOf is where word is on the last line above the bottom one that has line in it.
func cellOf(t *testing.T, m Model, line, word string) (x, y int) {
	t.Helper()
	rows := strings.Split(plain(m), "\n")
	for y := len(rows) - 2; y >= 0; y-- {
		if at := strings.Index(rows[y], line); at >= 0 {
			w := at + strings.Index(rows[y][at:], word)
			return ansi.StringWidth(rows[y][:w]), y
		}
	}
	t.Fatalf("no %q on screen:\n%s", line, plain(m))
	return 0, 0
}

func clickAct(t *testing.T, m Model, name string) Model {
	t.Helper()
	x, y := cellOf(t, m, name, name)
	return clickAt(m, x, y)
}

// answerClick clicks the yes or the no of the confirm step.
func answerClick(t *testing.T, m Model, word string) Model {
	t.Helper()
	x, y := cellOf(t, m, "run it?", word)
	return clickAt(m, x, y)
}

func turnWheel(m Model, b tea.MouseButton, n int) Model {
	for range n {
		m = send(m, tea.MouseWheelMsg{X: 5, Y: 5, Button: b})
	}
	return m
}

func TestAClickChoosesConfirmsAndCancelsAnAct(t *testing.T) {
	f := &fakeHyp{}
	m := clickAct(t, paletteOn(t, f, nil), "hold")
	if m.palette.step != paletteConfirm || len(f.calls) != 0 {
		t.Fatalf("step %d, ran %q:\n%s", m.palette.step, f.calls, plain(m))
	}
	if got := answerClick(t, m, "no"); got.palette.step != paletteClosed || len(f.calls) != 0 {
		t.Fatalf("no: step %d, ran %q", got.palette.step, f.calls)
	}
	answerClick(t, m, "yes")
	if want := []string{"lane", "hold", "-C", "/w", "PVTI_n1"}; len(f.calls) != 1 || !slices.Equal(f.calls[0], want) {
		t.Errorf("yes ran %q, want %q", f.calls, want)
	}
}

func TestAClickOnAnActWithAQuestionAsksIt(t *testing.T) {
	m := clickAct(t, paletteOn(t, &fakeHyp{}, nil), "say")
	if m.palette.step != paletteAsk || m.palette.act.name != "say" {
		t.Fatalf("not asked:\n%s", plain(m))
	}
}

func TestAClickElsewhereInThePaletteDoesNothing(t *testing.T) {
	f := &fakeHyp{}
	m := paletteOn(t, f, nil)
	x, y := cellOf(t, m, "Acts ", "Acts")
	if got := clickAt(m, x, y); plain(got) != plain(m) {
		t.Errorf("the heading took a click:\n%s", plain(got))
	}
	m = clickAct(t, m, "hold")
	x, y = cellOf(t, m, "run it?", "run")
	yesX, _ := cellOf(t, m, "run it?", "yes")
	for _, got := range []Model{
		clickAt(m, x, y),
		send(m, tea.MouseClickMsg{X: yesX, Y: y, Button: tea.MouseRight}),
		turnWheel(m, tea.MouseWheelDown, 1),
	} {
		if plain(got) != plain(m) || len(f.calls) != 0 {
			t.Errorf("the confirm step moved, ran %q:\n%s", f.calls, plain(got))
		}
	}
}

func TestTheWheelMovesTheSelectionAndAClickFindsTheActDrawn(t *testing.T) {
	m := send(paletteOn(t, &fakeHyp{}, nil), tea.WindowSizeMsg{Width: 100, Height: 8})
	list := m.palette.matches()
	m = turnWheel(m, tea.MouseWheelDown, len(list)+2)
	if m.palette.cursor != len(list)-1 {
		t.Fatalf("cursor %d of %d", m.palette.cursor, len(list))
	}
	last := list[len(list)-1].name
	if !strings.Contains(plain(m), m.theme.Glyphs.Cursor+" "+last) {
		t.Fatalf("the selection is off screen:\n%s", plain(m))
	}
	if strings.Contains(plain(m), list[0].name+" ") {
		t.Fatalf("the list did not scroll:\n%s", plain(m))
	}
	above := list[len(list)-2].name
	if got := clickAct(t, m, above); got.palette.act.name != above {
		t.Errorf("chose %q, clicked %q", got.palette.act.name, above)
	}
	if got := turnWheel(m, tea.MouseWheelUp, 1); got.palette.cursor != len(list)-2 {
		t.Errorf("wheel up: cursor %d", got.palette.cursor)
	}
}

func TestAClickInAFilteredListChoosesTheActDrawn(t *testing.T) {
	m := press(paletteOn(t, &fakeHyp{}, nil), "r", "s")
	list := m.palette.matches()
	if len(list) == 0 || list[0].name == acts[0].name {
		t.Fatalf("the filter left %d acts", len(list))
	}
	want := list[len(list)-1].name
	if got := clickAct(t, m, want); got.palette.act.name != want {
		t.Errorf("chose %q, clicked %q", got.palette.act.name, want)
	}
}

func TestADoubleClickOnAnActRunsNothing(t *testing.T) {
	now := testNow
	f := &fakeHyp{}
	m := paletteOn(t, f, nil)
	m.now, m.settle = func() time.Time { return now }, yesAfter
	chosen := clickAct(t, m, "hold")
	// The second click of the pair lands on the yes, wherever that is drawn.
	now = now.Add(100 * time.Millisecond)
	got := answerClick(t, chosen, "yes")
	if len(f.calls) != 0 || got.palette.step != paletteConfirm {
		t.Fatalf("ran %q:\n%s", f.calls, plain(got))
	}
	now = now.Add(time.Second)
	answerClick(t, got, "yes")
	if len(f.calls) != 1 {
		t.Errorf("a yes after a moment ran %q", f.calls)
	}
}

func TestClicksDoNothingWhileAnActRuns(t *testing.T) {
	m := clickAct(t, paletteOn(t, &fakeHyp{}, nil), "hold")
	x, y := cellOf(t, m, "run it?", "yes")
	running := send(m, leftClick(x, y)) // the answer is not delivered
	if running.palette.step != paletteRunning {
		t.Fatalf("not running:\n%s", plain(running))
	}
	// The bottom line's ctrl+c hint is left to footClick.
	for row := range running.h - 1 {
		for col := range running.w {
			next, cmd := running.Update(leftClick(col, row))
			if cmd != nil || next.(Model).palette.step != paletteRunning {
				t.Fatalf("a click at %d,%d did something", col, row)
			}
		}
	}
}

// A yes is only asked beside the whole command: none of it may be cut off at the side.
func TestTheConfirmStepShowsTheWholeCommand(t *testing.T) {
	for w := 40; w <= 60; w++ {
		m := send(paletteOn(t, &fakeHyp{}, nil), tea.WindowSizeMsg{Width: w, Height: 30})
		m = press(m, "say", "enter", strings.Repeat("x", 90), "enter")
		body := ansi.Strip(strings.Join(m.body(), "\n"))
		if strings.Contains(body, m.theme.Glyphs.Ellipsis) || strings.Count(body, "x") < 90 {
			t.Fatalf("%d columns cut the command:\n%s", w, plain(m))
		}
	}
}
