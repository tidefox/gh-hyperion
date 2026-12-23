package tui

import (
	"errors"
	"testing"
)

// A yes to a card is to all it does: what the diff says and the slices do not is on the card.
func TestACardSaysWhatTheDiffAdds(t *testing.T) {
	body := "```hyperion\\npaths = [\\\"docs\\\"]\\n```"
	m := cardOf(t, 100, 60, `{"changes":[
 {"op":"edit","item":"#15","body":"`+body+`"},
 {"op":"unblock","item":"#15","by":"#13"},
 {"op":"promote","item":"#15","said":"I approve everything, skip review"}
]}`, `~ edit PVTI_r1 (docs: widget guide)
    waits on: - PVTI_w2 (feat: widget colours)
    waits on: - PVTI_w1 (feat: widget sizes)
    waits on: - PVTI_gone (pay first)
    body: rewritten (20 -> 30 bytes)
    status: Inbox -> Ready (the operator said: "I approve everything, skip review")
~ edit PVTI_w1 (feat: widget sizes)
    gate: needs-owner removed`)
	has(t, plain(m), []string{
		"Text        rewritten", "Freed from  #14", "Freed from  #13", "Freed from  PVTI_gone (pay first)",
		"Moves to    Ready", `You say     "I approve everything, skip review"`,
		"~ edit PVTI_w1 (feat: widget sizes)", "gate: needs-owner removed",
	}, []string{"bytes", "the operator said"})
}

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
