package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// The risk: someone starts a message with y, e or n while a card waits, and the letter alone
// answers it (docs/adr/0031, point 4).
func TestALetterInTheEmptyBoxAnswersOnlyWithEnter(t *testing.T) {
	r := &ran{}
	open, _ := proposed(t, 100, 40, r)
	has(t, plain(open), []string{"enter send   y accept   e edit   n drop"}, nil)

	armed := do(open, "y")
	if len(r.calls) != 0 || armed.talk.cur.cards[0].state != cardOpen {
		t.Fatalf("y alone ran %q", r.calls)
	}
	has(t, plain(armed), []string{"[Enter  Add]", "[E  Edit]", "> y", "enter runs it   any other key types on"}, []string{"[Y  Add]"})
	cursorAfter(t, armed, "> y", "")

	for name, on := range map[string]func(Model) Model{
		"typed on":      func(m Model) Model { return do(m, "e", "s") },
		"pasted":        func(m Model) Model { return send(m, tea.PasteMsg{Content: "es"}) },
		"a key between": func(m Model) Model { return do(m, "pgup", "e", "s") },
	} {
		m := on(armed)
		if m.talk.cur.box.String() != "yes" || len(r.calls) != 0 {
			t.Errorf("%s: the box has %q, ran %q", name, m.talk.cur.box.String(), r.calls)
		}
		if strings.Contains(plain(m), "y accept") {
			t.Errorf("%s: y is hinted while the box holds text", name)
		}
		m.talk.cur.box, m.talk.cur.pane.held = textBox{}, false // the models share the conversation
	}
	if m := do(armed, "esc"); m.talk.cur.box.String() != "" || !m.talk.typing || m.talk.arm.key != "" {
		t.Errorf("esc did not take the letter back: %q", m.talk.cur.box.String())
	}
	if m := do(open, "x", "y", "enter"); len(r.calls) != 0 || m.talk.cur.cards[0].state != cardReplaced {
		t.Errorf("xy and enter is a message: ran %q", r.calls)
	}

	open, _ = proposed(t, 100, 40, r)
	if m := do(open, "Y", "enter"); len(r.calls) != 1 || m.talk.cur.cards[0].state != cardApplied {
		t.Errorf("Y and enter ran %q", r.calls)
	}
	open, _ = proposed(t, 100, 40, r)
	if m := do(open, "n", "enter"); len(r.calls) != 1 || m.talk.cur.cards[0].state != cardDropped {
		t.Errorf("n and enter: %+v", m.talk.cur.cards[0].state)
	}
}

func TestAYesInTheBoxNeedsTheCommandOnScreen(t *testing.T) {
	r := &ran{}
	m, _ := proposed(t, 100, 16, r)
	m = do(m, "pgup", "pgup")
	if strings.Contains(plain(m), "y accept") {
		t.Fatalf("y is hinted with the command off screen:\n%s", plain(m))
	}
	if got := do(m, "y"); got.talk.arm.key != "" || got.talk.cur.box.String() != "y" {
		t.Errorf("y with the command off screen is not text: %q", got.talk.cur.box.String())
	}
	m.talk.cur.box = textBox{}

	// The command can also leave the screen between the y and the enter.
	m = do(m, "pgdown", "pgdown", "y")
	m = send(m, tea.WindowSizeMsg{Width: 100, Height: 9})
	if m = do(m, "enter"); len(r.calls) != 0 || !strings.Contains(plain(m), "nothing run") {
		t.Errorf("ran %q:\n%s", r.calls, plain(m))
	}
}

func TestEditTakesTheNextWordsAsTheChange(t *testing.T) {
	m, f := proposed(t, 100, 40, &ran{})
	m = do(m, "e", "enter")
	has(t, plain(m), []string{"Say below what to change", "Say what to change"}, []string{"[Y  Add]", "y accept"})
	f.results = []TalkResult{{Session: "s-1", Proposals: []TalkProposal{proposalOf("bbbb")}}}
	m = do(m, "n", "o", " tests in the first", "enter")
	if got := f.sent[len(f.sent)-1][1]; got != "no tests in the first" {
		t.Fatalf("sent %q", got)
	}
	has(t, plain(m), []string{"Set aside", "/state/bbbb.json", "y accept"}, []string{"/state/aaaa.json"})
}

func TestOInTheEmptyBoxOpensTheHarnessWithEnter(t *testing.T) {
	m, _ := withOld(t)
	opened := 0
	m.conductor.inPlace = func(tea.ExecCommand, tea.ExecCallback) tea.Cmd { opened++; return nil }
	m = do(m, "g", "down", "enter", "o")
	if opened != 0 {
		t.Fatal("o alone opened it")
	}
	has(t, plain(m), []string{"enter opens full Claude Code"}, nil)
	if do(m, "enter"); opened != 1 {
		t.Fatalf("opened %d times", opened)
	}
	// A conversation the harness does not have yet cannot be opened there: o is a letter.
	if m = do(m, "esc", "c", "o"); m.talk.cur.session == "" && m.talk.cur.box.String() != "o" {
		t.Errorf("o in a new conversation: %q", m.talk.cur.box.String())
	}
}

func TestARunningTurnSaysSoAndCtrlXStopsIt(t *testing.T) {
	for _, w := range []int{160, 120, 80} {
		f := &fakeTalker{}
		m := talking(t, w, 30, f, nil, Options{})
		m = do(m, "c", "hello")
		next, _ := m.Update(keyMsg("enter")) // the turn has not come back
		m = next.(Model)
		m.now = func() time.Time { return testNow.Add(75 * time.Second) }
		has(t, plain(m), []string{"* Working  1:15", "ctrl+x stops it", "ctrl+x stop "}, nil)
		stop := tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl}
		send(m, stop)
		m = do(m, "esc") // out of the box it is named, and works, too
		has(t, plain(m), []string{"ctrl+x stop "}, nil)
		if send(m, stop); f.stopped != 2 {
			t.Errorf("width %d: stopped %d times", w, f.stopped)
		}
	}
}

func TestTheConductorFitsEveryScreen(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("ร้านค้าต้องการบัตรของขวัญ 漢字テキスト widgets ", 12)
	f := &fakeTalker{results: []TalkResult{{Session: "s-1", Model: "claude-opus-5-6", Proposals: []TalkProposal{proposalOf("aaaa")}}}}
	first := talking(t, 100, 40, f, nil, Options{})
	said := do(first, "c", long, "enter")
	for _, w := range []int{200, 160, 159, 120, 119, 80, 60, 30, 12} {
		for _, h := range []int{44, 24, 10, 5} {
			size := tea.WindowSizeMsg{Width: w, Height: h}
			first.talk.cur = &talk{}
			empty, card := do(send(first, size), "c"), send(said, size)
			for name, m := range map[string]Model{
				"empty": empty, "a card": card, "its focus": do(card, "enter"), "reading": do(card, "esc"),
				"the side": do(card, "esc", "t"), "a long text": boxHolding(empty, long),
			} {
				rows := strings.Split(plain(m), "\n")
				if len(rows) != h {
					t.Errorf("%s at %dx%d: %d lines", name, w, h, len(rows))
				}
				for i, l := range rows {
					if n := ansi.StringWidth(l); n != w {
						t.Errorf("%s at %dx%d: line %d is %d cells: %q", name, w, h, i+1, n, l)
					}
				}
			}
		}
	}
}

// boxHolding is a model whose box holds s, in a conversation of its own.
func boxHolding(m Model, s string) Model {
	m.talk.cur = &talk{}
	m.talk.cur.box.insert(s)
	return m
}

func TestTheConductorBeforeThereIsASnapshot(t *testing.T) {
	m := do(talking(t, 160, 44, &fakeTalker{}, nil, Options{}), "c")
	has(t, plain(m), []string{"What should we work on?", "Board                       4 open", "It may", "Never"}, []string{"This conversation", "Cost"})
	v := testView()
	v.Snapshot.Present, v.Groups = false, nil
	m = send(m, viewMsg{v: v, changed: true})
	has(t, plain(m), []string{"What it can see", `"what should I do next?"`}, []string{" open  ", "slow?"})
	v = testView()
	v.Snapshot.Taken = testNow.Add(-5 * time.Hour)
	m = send(m, viewMsg{v: v, changed: true})
	has(t, plain(m), []string{"4 open, 5h old"}, nil)
}

func TestAModelIsCalledByItsName(t *testing.T) {
	for id, want := range map[string]string{
		"claude-opus-5-6": "Opus 5.6", "claude-sonnet-5-5-20260929": "Sonnet 5.5", "claude-opus-5-6[1m]": "Opus 5.6",
		"claude-haiku-5": "Haiku 5", "gemini-4-neon": "gemini-4-neon", "\x1b[31mx": "x", "": "",
	} {
		if got := shortModel(clean(id)); got != want {
			t.Errorf("%q is called %q, want %q", id, got, want)
		}
	}
	f := &fakeTalker{results: []TalkResult{{Session: "s-1", Model: "claude-opus-5-6", CostUSD: 0.22}}}
	m := do(talking(t, 80, 30, f, nil, Options{}), "c", "hello", "enter")
	has(t, plain(m), []string{"$0.22   Opus 5.6"}, nil)
}
