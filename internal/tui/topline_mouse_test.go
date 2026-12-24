package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// clickTop presses the left button on the first letter of word in the top line.
func clickTop(t *testing.T, m Model, word string) Model {
	t.Helper()
	before, _, found := strings.Cut(topOf(m), word)
	if !found {
		t.Fatalf("no %q in the top line: %q", word, topOf(m))
	}
	return send(m, leftClick(cells.StringWidth(before), 0))
}

func onScreen(m Model) string {
	switch {
	case m.trends.open:
		return "Telemetry"
	case m.board && !m.entered():
		return "Board"
	case m.board:
		return "a conversation on the board"
	}
	return "Lanes"
}

func TestAClickOnAViewsNameOpensIt(t *testing.T) {
	names := []string{"Lanes", "Board", "Telemetry"}
	for _, w := range []int{160, 120, 80} {
		for _, from := range names {
			for _, to := range names {
				m := clickTop(t, clickTop(t, start(t, w, 30, testView()), from), to)
				if got := onScreen(m); got != to {
					t.Errorf("%d columns, from %s a click on %s shows %s", w, from, to, got)
				}
			}
		}
	}
}

// Where only the view on screen is named, the names not drawn take no click.
func TestAClickWhereANameWasDoesNothing(t *testing.T) {
	m := start(t, 160, 30, testView())
	before, _, _ := strings.Cut(topOf(m), "Telemetry")
	m = send(m, tea.WindowSizeMsg{Width: 30, Height: 30})
	if strings.Contains(topOf(m), "Telemetry") {
		t.Fatalf("the names are all still drawn: %q", topOf(m))
	}
	if m = send(m, leftClick(cells.StringWidth(before), 0)); m.trends.open {
		t.Error("a name that is not drawn took a click")
	}
}

func TestBoardGoesBackFromAConversationOnTheBoard(t *testing.T) {
	m := do(boardOn(t, 160, 44, draftView()), "enter", "enter")
	if got := onScreen(m); got != "a conversation on the board" {
		t.Fatalf("enter on the board's card shows %s:\n%s", got, plain(m))
	}
	if m = clickTop(t, m, "Board"); onScreen(m) != "Board" {
		t.Errorf("Board from the conversation shows %s", onScreen(m))
	}
}

func TestAClickElsewhereOrUnderAnOverlayDoesNothing(t *testing.T) {
	m := start(t, 160, 30, testView())
	cursor := m.cursor
	before, _, _ := strings.Cut(topOf(m), "Telemetry")
	after := cells.StringWidth(before + "Telemetry ")
	count, _, _ := strings.Cut(topOf(m), "blocked")
	for x := after; x < cells.StringWidth(count)-6; x++ {
		m = send(m, leftClick(x, 0))
	}
	m = clickTop(t, m, "hyperion")
	if onScreen(m) != "Lanes" || m.cursor != cursor || m.pane.focus {
		t.Errorf("a click off the names changed the state: %s, cursor %d", onScreen(m), m.cursor)
	}
	m = press(m, "?")
	m = clickTop(t, clickTop(t, m, "Board"), "blocked")
	if !m.help.open || m.board || m.cursor != cursor {
		t.Errorf("a click under the overlay changed the state:\n%s", plain(m))
	}
}

func TestAClickOnTheCountDoesWhatNDoes(t *testing.T) {
	for _, from := range []string{"Lanes", "Board", "Telemetry"} {
		m := clickTop(t, start(t, 160, 30, testView()), from)
		want := press(m, "n")
		got := clickTop(t, m, "blocked")
		if onScreen(got) != onScreen(want) || selectedID(t, got) != selectedID(t, want) {
			t.Errorf("from %s: %s %q, n gives %s %q", from, onScreen(got), selectedID(t, got), onScreen(want), selectedID(t, want))
		}
	}
}

func TestAClickOnTheCountOpensTheConductorForItsCard(t *testing.T) {
	m, _ := proposed(t, 160, 44, &ran{})
	v := testView()
	v.Groups = slices.DeleteFunc(slices.Clone(v.Groups), func(g view.Group) bool { return g.Name == view.GroupNeedsYou })
	m = send(m, viewMsg{v: v, changed: true})
	m = clickTop(t, m, "Telemetry")
	if m = clickTop(t, m, "review"); !m.onTalk() || !m.talk.focus {
		t.Errorf("the conductor did not open:\n%s", plain(m))
	}
}

func TestAClickKeepsTheTextTyped(t *testing.T) {
	note, _ := noteOn(t, true, 160, "headless")
	note = press(note, "m", "mind the cache")
	draft := note.note.drafts[streamItem]
	if note = clickTop(t, note, "Telemetry"); !note.trends.open || note.noting() {
		t.Fatalf("the note box kept the keys:\n%s", plain(note))
	}
	if got := draft.box.String(); got != "mind the cache" {
		t.Errorf("the note is %q", got)
	}

	talk, _ := proposed(t, 160, 44, &ran{})
	talk = do(talk, "also depth")
	if talk = clickTop(t, talk, "Board"); !talk.board || talk.typing() {
		t.Fatalf("the conductor's box kept the keys:\n%s", plain(talk))
	}
	if got := talk.talk.cur.box.String(); got != "also depth" {
		t.Errorf("the message is %q", got)
	}

	board := press(start(t, 160, 30, testView()), "b", "/", "cart")
	if board = clickTop(t, board, "Lanes"); board.board || board.bd.filter != "cart" || board.bd.typing {
		t.Errorf("filter %q, typing %v:\n%s", board.bd.filter, board.bd.typing, plain(board))
	}
}
