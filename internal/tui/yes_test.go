package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The cases of yes.go that were once wrong, each as an operator met it. yes_walk_test.go holds
// the rule in general.

// twoCards is a conversation whose last turn made two proposals.
func twoCards(t *testing.T, h int, r *ran) (Model, *fakeTalker) {
	t.Helper()
	f := &fakeTalker{results: []TalkResult{{Session: "s-1", Proposals: []TalkProposal{proposalOf("aaaa"), proposalOf("bbbb")}}}}
	return do(talking(t, 130, h, f, r, Options{}), "c", "I want widget sizes", "enter"), f
}

func applied(r *ran) (ids []string) {
	for _, c := range r.calls {
		ids = append(ids, strings.TrimSuffix(strings.TrimPrefix(c[len(c)-1], "/state/"), ".json"))
	}
	return ids
}

// The words typed after the lane ended were read as keys: p opened the pacing panel, c its clear
// command, and y ran it.
func TestANoteBoxKeepsTheKeysWhenItsLaneEnds(t *testing.T) {
	for _, w := range []int{100, 130, 170} {
		for name, v := range map[string]view.View{"no lane": without(streamItem, false), "no item": without(streamItem, true)} {
			m, s := noteOn(t, true, w, lanerec.RunnerHeadless)
			m.pools = func(time.Time) ([]PacePool, error) { return testPools(), nil }
			m = do(m, "m", "please ")
			m = send(m, viewMsg{v: v, changed: true})
			for _, r := range "specify" {
				m = do(m, string(r))
			}
			has(t, plain(m), []string{"The lane has ended", "> please specify", "esc leave the box"}, []string{"pool main", "enter send"})
			// There is nobody to send it to.
			if m = do(m, "enter", "y"); len(s.calls) != 0 || strings.Contains(plain(m), "run it?") {
				t.Fatalf("width %d, %s: ran %q\n%s", w, name, s.calls, plain(m))
			}
			if m = do(m, "esc"); m.noting() || strings.Contains(plain(m), "The lane has ended") {
				t.Errorf("width %d, %s: esc did not leave the box\n%s", w, name, plain(m))
			}
		}
	}
}

func TestAYesThatWaitedIsDroppedWhenTheLaneEnds(t *testing.T) {
	m, s := noteOn(t, true, 130, lanerec.RunnerHeadless)
	m = send(do(m, "m", "wait", "enter"), viewMsg{v: without(streamItem, false), changed: true})
	if m = do(m, "y"); len(s.calls) != 0 {
		t.Fatalf("ran %q", s.calls)
	}
	has(t, plain(m), []string{"The lane has ended", "> waity"}, []string{"run it?"})
}

// The conductor was drawn over the lane's conversation while the keys were still that one's.
func TestTheKeysAreAlwaysTheConversationsOnScreen(t *testing.T) {
	for _, w := range []int{130, 170} {
		for name, on := range map[string]func(Model) Model{
			"the wheel over the list": func(m Model) Model {
				for range 9 {
					m = send(m, tea.MouseWheelMsg{X: 5, Y: 8, Button: tea.MouseWheelUp})
				}
				return m
			},
			"the item left the list": func(m Model) Model { return send(m, viewMsg{v: without(streamItem, true), changed: true}) },
		} {
			m, s := noteOn(t, true, w, lanerec.RunnerHeadless)
			m = on(m)
			has(t, plain(m), []string{"before the note"}, []string{"What should we work on?"})
			m = do(m, "m", "wait", "enter")
			if name == "the wheel over the list" {
				has(t, plain(m), []string{"-- PVTI_w1 wait", "run it? y/n"}, nil)
			} else if do(m, "y"); len(s.calls) != 0 {
				t.Errorf("width %d, %s: ran %q", w, name, s.calls)
			}
		}
	}
}

func TestASecondYesDoesNotReachTheOtherCard(t *testing.T) {
	r := &ran{}
	m, _ := twoCards(t, 60, r)
	m = do(m, "enter")
	if n := strings.Count(plain(m), "[Y  Add]"); n != 1 {
		t.Fatalf("%d cards show their answers:\n%s", n, plain(m))
	}
	if m = do(m, "y", "y", "Y"); !slices.Equal(applied(r), []string{"bbbb"}) {
		t.Fatalf("applied %v", applied(r))
	}
	// The other one has the keys when it is given them.
	has(t, plain(m), []string{"Waits for its own yes. Press enter"}, []string{"y accept"})
	m = do(m, "enter")
	has(t, plain(m), []string{"y accept"}, []string{"Waits for its own yes"})
	if do(m, "y"); !slices.Equal(applied(r), []string{"bbbb", "aaaa"}) {
		t.Errorf("applied %v", applied(r))
	}
}

func TestAClickChoosesWhichCardIsAnswered(t *testing.T) {
	r := &ran{}
	m, _ := twoCards(t, 60, r)
	at := func(s string) int {
		return slices.IndexFunc(strings.Split(plain(m), "\n"), func(l string) bool { return strings.Contains(l, s) })
	}
	m = do(m, "enter")
	m = send(m, leftClick(60, at("/state/aaaa.json")))
	if y := at("[Y  Add]"); len(r.calls) != 0 || y < at("aaaa.json") || y > at("bbbb.json") {
		t.Fatalf("the click ran %q, or the answers are not on the card clicked:\n%s", r.calls, plain(m))
	}
	if do(m, "y"); !slices.Equal(applied(r), []string{"aaaa"}) {
		t.Errorf("applied %v", applied(r))
	}
}

// Enter gives a card the keys with its command on screen, also one that others stand under.
func TestACardGivenTheKeysIsBroughtOnScreen(t *testing.T) {
	r := &ran{}
	m, _ := twoCards(t, 22, r)
	m = do(m, "enter", "y")
	if strings.Contains(plain(m), "/state/aaaa.json") {
		t.Fatalf("the screen is too high for this test:\n%s", plain(m))
	}
	m = do(m, "enter")
	has(t, plain(m), []string{"/state/aaaa.json", "[Y  Add]", "y accept"}, nil)
}

func TestACardThatArrivesDoesNotTakeTheKeys(t *testing.T) {
	r := &ran{}
	f := &fakeTalker{results: []TalkResult{{Session: "s-1", Proposals: []TalkProposal{proposalOf("aaaa")}}}}
	m := do(talking(t, 130, 70, f, r, Options{}), "c", "I want widget sizes", "enter", "enter", "y")
	m.lanes = LaneLogs(t.TempDir(), "acme-widgets")
	m = send(m, viewMsg{v: claimed("feat(widgets): store sizes"), changed: true})
	// The applied card has the keys, for its links, when the next turn ends with another.
	m = do(m, "enter", "more")
	next, turn := m.Update(keyMsg("enter"))
	m = do(next.(Model), "enter")
	f.results = []TalkResult{{Session: "s-1", Proposals: []TalkProposal{proposalOf("bbbb")}}}
	m = talkDeliver(m, turn)
	has(t, plain(m), []string{"/state/bbbb.json", "1 opens it"}, []string{"y accept", "[Y  Add]"})
	if do(m, "y"); len(r.calls) != 1 {
		t.Fatalf("applied %v", applied(r))
	}
	// Its digit still opens its lane.
	if got := do(m, "1"); selectedID(t, got) != "PVTI_new" {
		t.Errorf("1 opened %q", selectedID(t, got))
	}
}

// claimed is testView with an item of the title that a lane holds.
func claimed(title string) view.View {
	v := testView()
	v.Groups[1].Items = append(v.Groups[1].Items, view.Item{ID: "PVTI_new", Ref: "acme/widgets#21", Title: title, Status: "In progress", Lane: "4"})
	return v
}

// A yes must come a moment after what it is to: not from a double press or a held key.
func TestAYesTooSoonIsNotTaken(t *testing.T) {
	now := testNow
	f := &fakeHyp{}
	m := paceOn(t, f, testPools(), &now)
	m.settle = yesAfter
	m = do(m, "c")
	for range 40 { // longer than the wait, but never a pause
		now = now.Add(30 * time.Millisecond)
		m = do(m, "y")
	}
	if len(f.calls) != 0 {
		t.Fatalf("a held key ran %q", f.calls)
	}
	has(t, plain(m), []string{"nothing run", "answer again", "run it? y/n"}, nil)
	now = now.Add(time.Second)
	if do(m, "y"); len(f.calls) != 1 {
		t.Errorf("a yes after reading ran %q", f.calls)
	}
}
