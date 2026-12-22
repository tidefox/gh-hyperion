package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

const question = "Which cache should widgets use? a) an LRU of 100 entries b) a TTL of one minute (recommended) c) none"

// cardOn is a Model over testView with the Needs you item (PVTI_n1) selected, whose journal
// records why it is there.
func cardOn(t *testing.T, f *fakeHyp, kind, reason string) (Model, *journal.Journal) {
	t.Helper()
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	jr.Now = func() time.Time { return testNow.Add(-time.Minute) }
	if kind != "" {
		needsYouEntry(t, jr, kind, reason)
	}
	m := New(Options{
		Dir: "/w", Theme: NewTheme(PlainGlyphs()), Lanes: LaneLogs(jr.Root, "acme-widgets"),
		Exec: func(args []string) (string, error) {
			f.calls = append(f.calls, args)
			return f.out, f.err
		},
	})
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m = send(m, viewMsg{v: testView(), changed: true})
	return press(m, "g", "down"), jr
}

func needsYouEntry(t *testing.T, jr *journal.Journal, kind, reason string) {
	t.Helper()
	if _, err := jr.Append("acme-widgets", "PVTI_n1", lanerec.KindNeedsYou, map[string]any{"failure_kind": kind, "reason": reason}); err != nil {
		t.Fatal(err)
	}
}

func TestRulingOpensAsACardWithItsChoices(t *testing.T) {
	m, _ := cardOn(t, &fakeHyp{}, "ruling", question)
	out := plain(press(m, "enter"))
	for _, want := range []string{
		"acme/widgets#12", "Which cache should widgets use?",
		"a) an LRU of 100 entries", "b) a TTL of one minute  (recommended)", "c) none",
		"d) something else",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the card lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "(recommended)") != 1 {
		t.Errorf("one option is recommended:\n%s", out)
	}
	if out = plain(press(m, "enter", "esc")); strings.Contains(out, "something else") {
		t.Errorf("esc did not close:\n%s", out)
	}
}

func TestRulingLetterRecordsThroughHypRulingAndReloads(t *testing.T) {
	f := &fakeHyp{}
	m, jr := cardOn(t, f, "ruling", question)
	src := &fakeSource{v: testView()}
	m.src = src
	m = press(m, "enter", "b")
	want := []string{"ruling", "-C", "/w", "--answer", "a TTL of one minute", "PVTI_n1"}
	if len(f.calls) != 0 || !strings.Contains(plain(m), commandLine(want)) {
		t.Fatalf("the command is shown before it runs:\n%s", plain(m))
	}
	// The command's own journal entry, as `hyp ruling` leaves it.
	if _, err := jr.Append("acme-widgets", "PVTI_n1", lanerec.KindRuling, map[string]any{"answer": "a TTL of one minute"}); err != nil {
		t.Fatal(err)
	}
	m, cmd := yes(t, m)
	if len(f.calls) != 1 || !slices.Equal(f.calls[0], want) {
		t.Fatalf("ran %q, want %q", f.calls, want)
	}
	if cmd == nil {
		t.Fatal("no reload after the answer")
	}
	m = press(send(m, cmd()), "esc")
	if src.reloads != 1 {
		t.Errorf("reloads: %d", src.reloads)
	}
	// The snapshot still has the item in Needs you: the card must not ask again.
	out := plain(m)
	if !strings.Contains(out, "answered: a TTL of one minute") || strings.Contains(out, "something else") {
		t.Errorf("after the answer:\n%s", out)
	}
	if got := press(m, "a"); got.palette.step != paletteClosed {
		t.Error("an answered ruling took a second answer")
	}
}

func TestRulingFreeTextChoice(t *testing.T) {
	for _, c := range []struct{ reason, key string }{
		{question, "d"},
		{"What should the widget be called?", "a"},
	} {
		f := &fakeHyp{}
		m, _ := cardOn(t, f, "ruling", c.reason)
		m = press(m, "enter", c.key)
		if m.palette.step != paletteAsk {
			t.Fatalf("%s did not ask for text:\n%s", c.key, plain(m))
		}
		m = press(m, "enter")
		if m.palette.step != paletteAsk {
			t.Error("an empty ruling went on")
		}
		yes(t, press(m, "-both, then b", "enter"))
		want := []string{"ruling", "-C", "/w", "--answer", "-both, then b", "PVTI_n1"}
		if len(f.calls) != 1 || !slices.Equal(f.calls[0], want) {
			t.Errorf("ran %q, want %q", f.calls, want)
		}
	}
}

// clickCard presses the left button on the card's line that holds text.
func clickCard(t *testing.T, m Model, text string) Model {
	t.Helper()
	for i, l := range strings.Split(plain(m), "\n") {
		x := strings.Index(l, text)
		if x < 0 {
			continue
		}
		id := pickID(i - 1) // the header is the screen's first line
		for n := 0; n < 200 && m.zone.Get(id) == nil; n++ {
			time.Sleep(time.Millisecond)
		}
		return send(m, tea.MouseMsg{X: x, Y: i, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	}
	t.Fatalf("%q is not on screen:\n%s", text, plain(m))
	return m
}

func TestRulingClickPicksTheChoice(t *testing.T) {
	m, _ := cardOn(t, &fakeHyp{}, "ruling", question)
	m = press(m, "enter")
	got := clickCard(t, m, "c) none")
	if got.palette.step != paletteConfirm || got.palette.text != "none" {
		t.Errorf("click on c: step %d, text %q\n%s", got.palette.step, got.palette.text, plain(got))
	}
	if got = clickCard(t, m, "something else"); got.palette.step != paletteAsk {
		t.Errorf("click on the free choice:\n%s", plain(got))
	}
	if got = clickCard(t, m, "Which cache"); got.palette.step != paletteClosed {
		t.Error("a click on the question picked something")
	}
}

func TestClickOpensTheCard(t *testing.T) {
	m, _ := cardOn(t, &fakeHyp{}, "ruling", question)
	if out := plain(click(t, m, 1)); !strings.Contains(out, "something else") {
		t.Errorf("a second click on the item in the list:\n%s", out)
	}
	// And on the board.
	v := testView()
	v.Columns = []view.Column{{Status: "Needs you", Items: v.Groups[0].Items}}
	m = press(send(press(m, "esc"), viewMsg{v: v, changed: true}), "b")
	m.View()
	for n := 0; n < 200 && m.zone.Get(cardID(2, 0, 0)) == nil; n++ {
		time.Sleep(time.Millisecond)
	}
	z := m.zone.Get(cardID(2, 0, 0))
	if z == nil {
		t.Fatalf("no card on the board:\n%s", plain(m))
	}
	m = send(m, tea.MouseMsg{X: z.StartX + 1, Y: z.StartY, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if out := plain(m); !strings.Contains(out, "something else") {
		t.Errorf("a click on the board's card:\n%s", out)
	}
}

func TestOtherNeedsYouKindsShowReasonAndActs(t *testing.T) {
	for _, c := range []struct {
		kind, reason string
		override     bool
	}{
		{"blocked", "the toolchain is missing", true},
		{"verify_failed", "go test failed: same failure twice", true},
		{"gate", "a human gate: a) is not a choice b) here", false},
	} {
		f := &fakeHyp{}
		m, _ := cardOn(t, f, c.kind, c.reason)
		m = press(m, "enter")
		out := plain(m)
		for _, want := range []string{c.kind, c.reason, "x) stop"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: the card lacks %q:\n%s", c.kind, want, out)
			}
		}
		if strings.Contains(out, "something else") {
			t.Errorf("%s: offers a ruling:\n%s", c.kind, out)
		}
		if got := strings.Contains(out, "o) override"); got != c.override {
			t.Errorf("%s: override offered %v, want %v:\n%s", c.kind, got, c.override, out)
		}
		if got := press(m, "o"); (got.palette.step == paletteAsk) != c.override {
			t.Errorf("%s: o:\n%s", c.kind, plain(got))
		}
		yes(t, press(m, "x"))
		want := []string{"lane", "stop", "-C", "/w", "PVTI_n1"}
		if len(f.calls) != 1 || !slices.Equal(f.calls[0], want) {
			t.Errorf("%s: ran %q, want %q", c.kind, f.calls, want)
		}
		if c.override {
			f.calls = nil
			yes(t, press(m, "o", "flaky", "enter"))
			want = []string{"lane", "override", "-C", "/w", "--reason", "flaky", "PVTI_n1"}
			if len(f.calls) != 1 || !slices.Equal(f.calls[0], want) {
				t.Errorf("%s: ran %q, want %q", c.kind, f.calls, want)
			}
		}
	}
}

func TestCardWithNoRecordAndCardThatLeavesNeedsYou(t *testing.T) {
	m, _ := cardOn(t, &fakeHyp{}, "", "")
	if out := plain(press(m, "enter")); !strings.Contains(out, "no record on this host") {
		t.Errorf("no journal entry:\n%s", out)
	}
	m, _ = cardOn(t, &fakeHyp{}, "ruling", question)
	m = press(m, "enter")
	v := testView()
	v.Groups[0].Items = nil
	if out := plain(send(m, viewMsg{v: v, changed: true})); strings.Contains(out, "something else") {
		t.Errorf("the card outlived its item:\n%s", out)
	}
}

func TestParseChoices(t *testing.T) {
	for _, c := range []struct {
		in, ask string
		opts    []choice
	}{
		{"Which? (a) one; (b) two (Recommended)", "Which?", []choice{{text: "one"}, {text: "two", recommended: true}}},
		{"Which?\na) one, or\nb) two", "Which?", []choice{{text: "one"}, {text: "two"}}},
		{"Is f(a) or f(b) right?", "Is f(a) or f(b) right?", nil},
		{"Only a) one", "Only a) one", nil},
		{"Skips b) one c) two", "Skips b) one c) two", nil},
	} {
		ask, opts := parseChoices(c.in)
		if ask != c.ask || !slices.Equal(opts, c.opts) {
			t.Errorf("parseChoices(%q) = %q, %+v; want %q, %+v", c.in, ask, opts, c.ask, c.opts)
		}
	}
}
