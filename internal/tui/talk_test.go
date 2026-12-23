package tui

import (
	"errors"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/view"
)

const sizesSet = `{"changes":[
 {"op":"add","key":"show","title":"feat(widgets): show sizes","size":"S",
  "body":"` + "```hyperion\\npaths = [\\\"internal/widget/show.go\\\"]\\ndone_when = \\\"the list shows a size\\\"\\n```" + `"},
 {"op":"add","key":"store","title":"feat(widgets): store sizes","size":"M",
  "body":"` + "```hyperion\\npaths = [\\\"internal/widget/store.go\\\"]\\ndone_when = \\\"go test ./internal/widget\\\"\\n```" + `"},
 {"op":"block","item":"show","by":"store"}
]}`

func proposalOf(id string) TalkProposal {
	return TalkProposal{ID: id, Set: []byte(sizesSet),
		Diff:        "+ add new:show \"feat(widgets): show sizes\" in Inbox\n+ add new:store \"feat(widgets): store sizes\" in Inbox",
		Command:     []string{"/bin/hyp", "board", "apply", "-C", "/work/acme-widgets", "--yes", "/state/" + id + ".json"},
		CommandLine: "/bin/hyp board apply -C /work/acme-widgets --yes /state/" + id + ".json"}
}

// fakeTalker answers each turn with the next of its results.
type fakeTalker struct {
	argv     []string // the harness command, claude when nil
	dir      string
	list     []TalkRef
	results  []TalkResult
	sent     [][2]string // session, message
	stopped  int
	recheck  *TalkProposal // the card to answer with when it changed
	checkErr error
}

func (f *fakeTalker) Conversations() ([]TalkRef, error) { return slices.Clone(f.list), nil }

func (f *fakeTalker) Turn(session, message string, on func(driver.StreamEvent)) (TalkResult, error) {
	f.sent = append(f.sent, [2]string{session, message})
	if len(f.results) == 0 {
		return TalkResult{}, errors.New("no more answers")
	}
	res := f.results[0]
	f.results = f.results[1:]
	on(driver.StreamEvent{Kind: driver.StreamSession, Session: res.Session})
	on(driver.StreamEvent{Kind: driver.StreamToolCall, Tool: "Read", ToolID: "r1", Input: []byte(`{"file_path":"internal/widget/store.go"}`)})
	on(driver.StreamEvent{Kind: driver.StreamToolResult, ToolID: "r1", Text: "package widget"})
	words := "Sizes belong in the store. Which unit?"
	if len(res.Proposals) > 0 {
		words = "Two slices.\n```hyperion-changes\n" + sizesSet + "\n```"
	}
	on(driver.StreamEvent{Kind: driver.StreamText, Text: words})
	if len(f.list) == 0 || f.list[0].ID != res.Session {
		f.list = append([]TalkRef{{ID: res.Session, Title: message, Updated: testNow}}, f.list...)
	}
	return res, nil
}

func (f *fakeTalker) Stop() { f.stopped++ }

func (f *fakeTalker) Recheck(p TalkProposal) (TalkProposal, bool, error) {
	if f.recheck != nil {
		return *f.recheck, false, f.checkErr
	}
	return p, true, f.checkErr
}

func (f *fakeTalker) Harness(session string) ([]string, string) {
	if f.argv != nil {
		return f.argv, f.dir
	}
	return []string{"claude", "--resume", session}, "/work/acme-widgets"
}

type ran struct{ calls [][]string }

func (r *ran) exec(args []string) (string, error) {
	r.calls = append(r.calls, args)
	return "applied: 3 writes\n", nil
}

// deliver runs a command and gives the model its messages, and theirs, but for the clock's.
func talkDeliver(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			m = talkDeliver(m, c)
		}
	case talkPulseMsg, tickMsg, nil:
	default:
		next, c := m.Update(msg)
		m = talkDeliver(next.(Model), c)
	}
	return m
}

// do presses keys, delivering what each asks for.
func do(m Model, keys ...string) Model {
	for _, k := range keys {
		if k == "newline" {
			k = "ctrl+j"
		}
		msg := keyMsg(k)
		next, cmd := m.Update(msg)
		m = talkDeliver(next.(Model), cmd)
	}
	return m
}

func talking(t *testing.T, w, h int, f *fakeTalker, r *ran, o Options) Model {
	t.Helper()
	o.Talk, o.Theme = f, NewTheme(PlainGlyphs())
	if r != nil {
		o.Exec = r.exec
	}
	if o.Getenv == nil {
		o.Getenv = func(string) string { return "" }
	}
	o.Now = func() time.Time { return testNow }
	m := New(o)
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: w, Height: h})
	m = talkDeliver(m, m.listTalks())
	return send(m, viewMsg{v: testView(), changed: true})
}

// proposed is a conversation that has come to its first card.
func proposed(t *testing.T, w, h int, r *ran) (Model, *fakeTalker) {
	t.Helper()
	f := &fakeTalker{results: []TalkResult{
		{Session: "s-1", CostUSD: 0.12, ContextTokens: 12000, ContextWindow: 200000},
		{Session: "s-1", CostUSD: 0.34, Proposals: []TalkProposal{proposalOf("aaaa")}},
	}}
	m := talking(t, w, h, f, r, Options{})
	m = do(m, "c", "I want widget sizes", "enter")
	m = do(m, "millimetres", "enter")
	return m, f
}

func TestDiscussProposeYesFollow(t *testing.T) {
	r := &ran{}
	f := &fakeTalker{results: []TalkResult{
		{Session: "s-1", CostUSD: 0.12},
		{Session: "s-1", CostUSD: 0.34, Proposals: []TalkProposal{proposalOf("aaaa")}},
	}}
	m := talking(t, 160, 44, f, r, Options{})
	m = do(m, "c", "I want widget sizes", "enter")
	has(t, plain(m), []string{"> I want widget sizes", "Read the widget code   1 file", "Which unit?", "$0.12"}, []string{"Change the board"})

	m = do(m, "millimetres", "enter")
	if f.sent[1] != [2]string{"s-1", "millimetres"} {
		t.Fatalf("sent %q", f.sent)
	}
	has(t, plain(m), []string{
		"! Change the board", "2 to add",
		"+ feat(widgets): store sizes", "Files       internal/widget/store.go", "Done when   go test ./internal/widget",
		"+ feat(widgets): show sizes", "Waits on    slice 1",
		"/bin/hyp board apply -C /work/acme-widgets --yes /state/aaaa.json",
	}, []string{`"changes"`})
	if out := plain(m); strings.Index(out, "store sizes") > strings.Index(out, "show sizes") {
		t.Errorf("the slice that waits is not after the one it waits on:\n%s", out)
	}

	m = do(m, "enter")
	has(t, plain(m), []string{"[Y  Add]", "[E  Edit]", "[N  Drop it]", "y accept   e edit   n drop"}, nil)
	m = do(m, "y")
	want := []string{"board", "apply", "-C", "/work/acme-widgets", "--yes", "/state/aaaa.json"}
	if len(r.calls) != 1 || !slices.Equal(r.calls[0], want) {
		t.Fatalf("ran %q", r.calls)
	}
	has(t, plain(m), []string{"+ Changed the board", "2 added", "Applied."}, []string{"[Y  Add]", "y accept"})

	// The foreman's next tick shows the items, one of them claimed.
	v := testView()
	v.Groups[1].Items = append(v.Groups[1].Items, view.Item{ID: "PVTI_new", Ref: "acme/widgets#21",
		Title: "feat(widgets): store sizes", Status: "In progress", Lane: "4"})
	m.lanes = LaneLogs(t.TempDir(), "acme-widgets")
	m = send(m, viewMsg{v: v, changed: true})
	has(t, plain(m), []string{"> #21  lane 4, In progress", "1 opens it"}, nil)

	// Leaving the card and coming back gives it the keys again, for its links.
	m = do(m, "esc", "enter", "1")
	if got := selectedID(t, m); got != "PVTI_new" || !m.reading() || m.talk.focus {
		t.Fatalf("did not open the lane: %q\n%s", got, plain(m))
	}
}

// The risk: the board is written without the operator's yes to what is on the screen.
func TestNothingIsWrittenWithoutAYesToTheCardOnScreen(t *testing.T) {
	r := &ran{}
	m, f := proposed(t, 100, 40, r)

	// In the box a letter is text; a first y waits for enter to be a yes (talk_keys_test.go).
	m = do(m, "y", "e")
	if m.talk.cur.box.String() != "ye" || len(r.calls) != 0 {
		t.Fatalf("ye in the box: %q, ran %q", m.talk.cur.box.String(), r.calls)
	}
	m.talk.cur.box = textBox{}
	// Out of the box, the card does not have the focus yet.
	if got := do(m, "esc", "y", "Y"); len(r.calls) != 0 || got.talk.cur.cards[0].state != cardOpen {
		t.Fatalf("y without the card's focus ran %q", r.calls)
	}

	// Scrolled away, the command is not on screen.
	card := do(m, "enter")
	short := send(card, tea.WindowSizeMsg{Width: 100, Height: 12})
	short = do(short, "g", "y")
	if len(r.calls) != 0 || !strings.Contains(plain(short), "nothing run") {
		t.Fatalf("y with the card off screen ran %q:\n%s", r.calls, plain(short))
	}

	// A board that changed makes another card, which needs its own yes.
	other := proposalOf("bbbb")
	f.recheck = &other
	m = do(card, "G", "y")
	if len(r.calls) != 0 {
		t.Fatalf("a changed card ran %q", r.calls)
	}
	has(t, plain(m), []string{"nothing was written; read the new one", "/state/bbbb.json"}, nil)
	f.recheck, f.checkErr = nil, errors.New("board apply refused")
	m = do(m, "esc", "enter", "y")
	if len(r.calls) != 0 {
		t.Fatalf("a failed check ran %q", r.calls)
	}

	// Dropped, or talked past, it can no longer be said yes to.
	f.checkErr = nil
	m, f = proposed(t, 100, 40, r)
	m = do(m, "enter", "n", "esc", "enter", "y")
	if len(r.calls) != 0 || m.talk.cur.cards[0].state != cardDropped {
		t.Fatalf("a dropped card ran %q", r.calls)
	}
	m, f = proposed(t, 100, 40, r)
	f.results = []TalkResult{{Session: "s-1", Proposals: []TalkProposal{proposalOf("cccc")}}}
	m = do(m, "enter", "e", "smaller slices", "enter")
	if m.talk.cur.cards[0].state != cardReplaced || m.talk.cur.cards[1].state != cardOpen || m.talk.card != nil {
		t.Fatalf("after more talk: %+v", m.talk.cur.cards)
	}
	if m = do(m, "y"); len(r.calls) != 0 {
		t.Fatalf("y on a card that had just arrived ran %q", r.calls)
	}
}

func TestWithTheConversationOffThereIsNoRowNoKeyAndNoBox(t *testing.T) {
	f := &fakeRex{}
	m := New(Options{Theme: NewTheme(PlainGlyphs()), Rex: f.run, Getenv: func(string) string { return "b0" }})
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: 160, Height: 30})
	m = send(m, viewMsg{v: testView(), changed: true})
	for _, keys := range [][]string{nil, {"c"}, {"a"}, {"o"}, {"g"}} {
		got := do(m, keys...)
		has(t, plain(got), nil, []string{"Conductor", "conductor", "c cond", "say what you want"})
		if got.talk.focus || len(f.calls) != 0 {
			t.Errorf("%v: focus %v, rex %v", keys, got.talk.focus, f.calls)
		}
	}
}

func TestTheConductorRowIsFirstAndCOpensIt(t *testing.T) {
	f := &fakeTalker{list: []TalkRef{{ID: "s-old", Title: "widget colours", Updated: testNow.Add(-3 * time.Hour)}}}
	m := talking(t, 100, 30, f, nil, Options{})
	out := plain(m)
	// The conversations are listed only while the cursor is the conductor's.
	has(t, out, []string{"Conductor", "Ask, plan, or hand over work"}, []string{"widget colours 3h"})
	if selectedID(t, m) != "PVTI_n1" {
		t.Errorf("did not open on what needs you")
	}
	out = plain(do(m, "g"))
	at := func(s string) int { return strings.Index(out, s) }
	if at("Conductor") < 0 || !(at("Conductor") < at("widget colours") && at("widget colours") < at("Needs you")) {
		t.Fatalf("order:\n%s", out)
	}
	// The row says its key.
	if !regexp.MustCompile(`Conductor +c\b`).MatchString(out) {
		t.Errorf("the Conductor row does not say c:\n%s", out)
	}

	got := do(m, "c")
	has(t, plain(got), []string{"your own Claude Code session", "What should we work on?", "Ask the conductor", "enter send"}, []string{"Needs you  1"})

	// An old one is reopened from its row, and what is sent resumes it.
	f.results = []TalkResult{{Session: "s-old"}}
	got = do(m, "g", "down", "enter", "and blue", "enter")
	if len(f.sent) != 1 || f.sent[0] != [2]string{"s-old", "and blue"} {
		t.Fatalf("sent %q", f.sent)
	}
	has(t, plain(got), []string{"widget colours", "earlier turns are kept by the harness"}, nil)
}

func TestTheBoxTakesSeveralLinesAndPastedText(t *testing.T) {
	f := &fakeTalker{results: []TalkResult{{Session: "s-1"}}}
	m := talking(t, 100, 30, f, nil, Options{})
	m = do(m, "c", "first", "newline")
	m = send(m, tea.PasteMsg{Content: "two\r\nthree\x1b[31m q\x03"})
	has(t, plain(m), []string{"> first", "two", "three q"}, nil)
	if len(f.sent) != 0 {
		t.Fatal("a paste or a new line sent")
	}
	do(m, "enter")
	if len(f.sent) != 1 || f.sent[0][1] != "first\ntwo\nthree q" {
		t.Fatalf("sent %q", f.sent)
	}

	b := textBox{}
	b.insert("abc\nde")
	b.key(keyMsg("up"))
	b.insert("X")
	if b.String() != "abXc\nde" {
		t.Errorf("up then type: %q", b.String())
	}
}

func TestInRexOOpensTheFullHarnessBesideTheUI(t *testing.T) {
	rex := &fakeRex{}
	f := &fakeTalker{list: []TalkRef{{ID: "s-old", Title: "widget colours", Updated: testNow}}}
	m := talking(t, 100, 30, f, nil, Options{Rex: rex.run, Getenv: func(string) string { return "b0" }})
	do(m, "g", "down", "o")
	want := []string{"split", "-b", "b0", "--split", "right", "--label", "hyp-conductor:acme-widgets:s-old",
		"--cwd", "/work/acme-widgets", "--", "claude", "--resume", "s-old"}
	if got := rex.ran("split"); !slices.Equal(got, want) {
		t.Errorf("split = %q", got)
	}
	// While that pane is there, nothing is sent to the conversation.
	rex.open, rex.label = true, "hyp-conductor:acme-widgets:s-old"
	got := do(m, "g", "down", "enter", "hello", "enter")
	if len(f.sent) != 0 || got.talk.cur.box.String() != "hello" {
		t.Errorf("sent %q", f.sent)
	}
	has(t, plain(got), []string{"open in the full harness"}, nil)
}

// Clicks on the card do what its letters do; the card and the box take one too.
func TestAClickDoesWhatItsKeyDoes(t *testing.T) {
	r := &ran{}
	m, _ := proposed(t, 160, 44, r)
	on := func(m Model, id string) Model {
		t.Helper()
		m.zone.Clear(id)
		m.View()
		for n := 0; n < 500; n++ {
			if z := m.zone.Get(id); z != nil && !z.IsZero() {
				next, cmd := m.Update(leftClick(z.StartX, z.StartY))
				return talkDeliver(next.(Model), cmd)
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("%s is not on screen:\n%s", id, plain(m))
		return m
	}
	if m = on(m, "talk-y"); m.talk.card == nil || len(r.calls) != 0 {
		t.Fatalf("the first click on the card focuses it and runs nothing: ran %q\n%s", r.calls, plain(m))
	}
	if m = on(m, "talk-y"); len(r.calls) != 1 {
		t.Fatalf("a click on y ran %q:\n%s", r.calls, plain(m))
	}
	if m = on(m, "talk-box-1"); !m.talk.typing {
		t.Error("a click on the box does not type")
	}
}

// The screens of the pull request body, at both widths: HYP_UI_SHOW=1 prints them.
func TestScreensAt160And80(t *testing.T) {
	for _, w := range []int{160, 80} {
		m, _ := proposed(t, w, 36, &ran{})
		m = do(m, "enter")
		out := plain(m)
		has(t, out, []string{"Change the board", "[Y  Add]", "acme-widgets"}, nil)
		for _, l := range strings.Split(out, "\n") {
			if n := ansi.StringWidth(l); n > w {
				t.Errorf("at %s a line is %d cells: %q", strconv.Itoa(w), n, l)
			}
		}
		if os.Getenv("HYP_UI_SHOW") != "" {
			t.Log("\n" + out)
		}
	}
}

func TestTelemetryAndTheConductorReplaceEachOther(t *testing.T) {
	m := talking(t, 160, 30, &fakeTalker{}, nil, Options{})

	got := do(m, "T", "c", "hello")
	has(t, plain(got), []string{"[Lanes]", "your own Claude Code session", "hello"}, []string{"[Telemetry]"})

	got = do(got, "esc", "T") // out of the box, still in the conversation
	has(t, plain(got), []string{"[Telemetry]"}, []string{"your own Claude Code session"})
}
