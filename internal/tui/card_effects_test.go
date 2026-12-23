package tui

import (
	"errors"
	"testing"
)

// Keys that do nothing are not named: a card that was just applied opens no lane yet.
func TestAnAppliedCardNamesOnlyTheDigitsThatOpen(t *testing.T) {
	r := &ran{}
	m, _ := proposed(t, 130, 44, r)
	m = do(m, "enter", "y")
	has(t, plain(m), []string{"Applied."}, []string{"open its lane", "1-9"})
	m.lanes = LaneLogs(t.TempDir(), "acme-widgets")
	m = send(m, viewMsg{v: claimed("feat(widgets): show sizes"), changed: true})
	has(t, plain(m), []string{"2 opens it", "2 open its lane"}, []string{"1 opens it", "1-9"})

	// A card that failed answers to nothing: esc leaves the conversation at once.
	m, f := proposed(t, 130, 44, r)
	f.checkErr = errors.New("the board is gone")
	m = do(m, "enter", "y")
	has(t, plain(m), []string{"nothing written"}, []string{"open its lane", "y accept"})
	if m = do(m, "esc"); m.talk.focus {
		t.Error("esc did not leave the conversation")
	}
}
