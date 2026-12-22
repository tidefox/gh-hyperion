package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

const (
	lineEarly = `{"type":"assistant","timestamp":"2000-01-01T00:00:00Z","message":{"content":[{"type":"text","text":"before the note"}]}}`
	lineLate  = `{"type":"assistant","timestamp":"2999-01-01T00:00:00Z","message":{"content":[{"type":"text","text":"after the note"}]}}`
)

// sayer stands in for `hyp lane say`: it journals the note, or refuses with out.
type sayer struct {
	t      *testing.T
	jr     *journal.Journal
	refuse string
	calls  [][]string
}

func (s *sayer) exec(args []string) (string, error) {
	s.calls = append(s.calls, args)
	if s.refuse != "" {
		return s.refuse, errors.New("exit status 1")
	}
	journalSay(s.t, s.jr, args[len(args)-1])
	return "PVTI_w1: noted for its next brief\n", nil
}

func journalSay(t *testing.T, jr *journal.Journal, msg string) {
	t.Helper()
	if _, err := jr.Append("acme-widgets", streamItem, lane.KindSay, map[string]any{"msg": msg}); err != nil {
		t.Fatal(err)
	}
}

// noteOn is the UI on the conversation of a working lane, with [lab] conversation on or off.
func noteOn(t *testing.T, on bool, w int, runner string) (Model, *sayer) {
	t.Helper()
	jr, _ := streamState(t, runner)
	if runner == lanerec.RunnerHeadless {
		appendStream(t, jr, lines(lineEarly))
	}
	s := &sayer{t: t, jr: jr}
	o := Options{Theme: NewTheme(PlainGlyphs()), Lanes: LaneLogs(jr.Root, "acme-widgets"), Exec: s.exec,
		Dir: "/work/acme-widgets", Getenv: func(string) string { return "" }}
	if on {
		o.Talk = &fakeTalker{}
	}
	m := New(o)
	m.now = jr.Now
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: w, Height: 30})
	m = send(m, viewMsg{v: testView(), changed: true})
	m = selectItem(t, m, streamItem)
	m.pane.loading = false // press dropped the read the selection asked for
	m = run(m, m.pollStream())
	m = deliver(m, enterKey())
	m.pane.loading = false
	return run(m, m.pollStream()), s
}

// repoll reads the lane again, as the clock does.
func repoll(m Model) Model {
	m.pane.loading = false
	return run(m, m.pollStream())
}

// sayIt writes a note in the box and answers the command it shows with y.
func sayIt(m Model, note string) Model {
	m = press(m, "m", note, "enter")
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	return repoll(run(next.(Model), cmd))
}

func TestNoteBoxShowsTheCommandAndRunsItOnAYes(t *testing.T) {
	for _, w := range []int{100, 130, 170} {
		m, s := noteOn(t, true, w, lanerec.RunnerHeadless)
		has(t, plain(m), []string{"m writes a note"}, nil)
		m = press(m, "m", "mind the cache", "enter")
		has(t, plain(m), []string{"hyp lane say -C /work/acme-widgets -- PVTI_w1", "'mind the cache'", "run it? y/n"}, nil)
		if len(s.calls) != 0 {
			t.Fatalf("width %d: ran before a yes: %v", w, s.calls)
		}
		m = repoll(deliver(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")}))
		want := []string{"lane", "say", "-C", "/work/acme-widgets", "--", streamItem, "mind the cache"}
		if len(s.calls) != 1 || !slices.Equal(s.calls[0], want) {
			t.Fatalf("width %d: calls %v", w, s.calls)
		}
		has(t, plain(m), []string{"a note for this lane", "(sent)"}, []string{"run it?"}) // sent, and ready for more
	}
}

func TestNoteBoxTypesLettersThatAreKeysElsewhere(t *testing.T) {
	m, _ := noteOn(t, true, 100, lanerec.RunnerHeadless)
	m = press(m, "m", "q", "b", "c")
	has(t, plain(m), []string{"> qbc"}, nil)
	m = press(m, "esc")
	if m.noting() {
		t.Error("esc did not leave the box")
	}
	has(t, plain(m), []string{"> qbc"}, nil) // the text is kept
}

func TestNoteIsNotSentWithoutAYes(t *testing.T) {
	m, s := noteOn(t, true, 100, lanerec.RunnerHeadless)
	m = press(m, "m", "mind the cache", "enter", "enter", "n")
	has(t, plain(m), []string{"> mind the cache"}, []string{"run it?"})
	// Leaving the lane drops a yes that was waiting.
	m = press(m, "enter", "esc", "esc", "enter")
	m = press(repoll(m), "y")
	if len(s.calls) != 0 {
		t.Fatalf("ran: %v", s.calls)
	}
}

func TestNoteBoxIsNotThereWithConversationOff(t *testing.T) {
	m, s := noteOn(t, false, 130, lanerec.RunnerHeadless)
	journalSay(t, s.jr, "from a shell")
	m = repoll(m)
	has(t, plain(m), []string{"before the note"}, []string{"writes a note", "from a shell"})
	m = press(m, "m", "hello", "enter", "y")
	if m.noting() || len(s.calls) != 0 {
		t.Fatalf("a note was written or sent: %v\n%s", s.calls, plain(m))
	}
}

func TestNoteShowsAsSentThenAsSeen(t *testing.T) {
	for _, runner := range []string{lanerec.RunnerHeadless, "pane"} {
		m, s := noteOn(t, true, 170, runner)
		m = sayIt(m, "mind the cache")
		has(t, plain(m), []string{"note: mind the cache  (sent)"}, []string{"(seen)"})
		if _, err := s.jr.Append("acme-widgets", streamItem, lane.KindSayShown, map[string]any{"count": 1}); err != nil {
			t.Fatal(err)
		}
		journalSay(t, s.jr, "docs can wait")
		m = repoll(m)
		has(t, plain(m), []string{"note: mind the cache  (seen)", "note: docs can wait  (sent)"}, []string{"msg=mind"})
	}
}

func TestNoteStandsWhereItWasSaid(t *testing.T) {
	m, s := noteOn(t, true, 100, lanerec.RunnerHeadless)
	journalSay(t, s.jr, "mind the cache")
	appendStream(t, s.jr, lines(lineLate))
	got := plain(repoll(m))
	before, note, after := strings.Index(got, "before the note"), strings.Index(got, "note: mind"), strings.Index(got, "after the note")
	if before < 0 || note < before || after < note {
		t.Errorf("order %d %d %d:\n%s", before, note, after, got)
	}
}

func TestANoteRefusedIsShownInFullAndTheTextKept(t *testing.T) {
	m, s := noteOn(t, true, 100, lanerec.RunnerHeadless)
	s.refuse = "lane say: the note holds a word the scan refuses\n  line one of the finding\n  " +
		strings.Repeat("long ", 30) + "end of the refusal\n"
	m = sayIt(m, "mind the cache")
	has(t, plain(m), []string{"refused", "lane say: the note holds a word", "line one of the finding", "end of the refusal", "> mind the cache"},
		[]string{"(sent)"})
}

func TestNoBoxForAnItemWithoutALane(t *testing.T) {
	m, _ := noteOn(t, true, 100, lanerec.RunnerHeadless)
	v := testView()
	v.Groups[1].Items[0] = view.Item{ID: streamItem, Ref: "acme/widgets#13", Status: "In progress"}
	m = send(m, viewMsg{v: v, changed: true})
	has(t, plain(m), nil, []string{"writes a note"})
}
