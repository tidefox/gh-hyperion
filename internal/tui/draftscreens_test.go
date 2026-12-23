package tui

import (
	"testing"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// Each drawn screen, reached by the keys that reach it.

const (
	// askChange: the list cuts the lane's own question; the drawing has another in its place.
	askDrawn = "Asks: which rule for tax?         "
	askShown = "Asks: Which rounding rule should …"
)

func askChange(row int) draftChange {
	return draftChange{row: row, was: askDrawn, now: askShown, why: "no data gives a shorter question than the lane's"}
}

func TestDraftMain(t *testing.T) {
	m := draftOpen(t, draftModel(t, 160, 44, draftView(), draftOptions(t)), "PVTI_41")
	matchesDraft(t, "main", m, 160, 44, askChange(9))
}

func TestDraftNarrow(t *testing.T) {
	m := draftOpen(t, draftModel(t, 80, 44, draftView(), draftOptions(t)), "PVTI_41")
	m = do(m, "enter")
	matchesDraft(t, "narrow", m, 80, 44)
}

func TestDraftQuestion(t *testing.T) {
	m := draftOpen(t, draftModel(t, 160, 44, draftView(), draftOptions(t)), "PVTI_42")
	m = do(m, "enter")
	matchesDraft(t, "question", m, 160, 44, askChange(9),
		draftChange{row: 44, was: "c conductor   ", why: "c is the third answer while the question has the keys"})
}

func TestDraftConductor(t *testing.T) {
	v := draftView()
	// The drawing counts 15 open items, the board's and one more; the list draws two of its three Ready.
	for i, g := range v.Groups {
		if g.Name == view.GroupInbox {
			v.Groups[i].Items = append(g.Items, draftItem(47, "Shorter order numbers", "Ready", "P2", "S"), draftItem(0, "One more idea", "Inbox", "P3", "S"))
		}
	}
	m := draftModel(t, 160, 44, v, draftOptions(t))
	m = do(m, "c", "Customers want to pay with gift cards. Get it going.", "enter")
	for i := range m.talk.cur.blocks { // the turn's reading took 14 seconds
		if b := &m.talk.cur.blocks[i]; b.Kind == BlockTool {
			b.Started, b.Ended = draftSecs(draftNow, -14), draftNow
		}
	}
	matchesDraft(t, "conductor", m, 160, 44, askChange(9))
}

func TestDraftBoard(t *testing.T) {
	v := draftView()
	for i, c := range v.Columns { // the list draws two Ready items, the board three
		if c.Status == "Ready" {
			v.Columns[i].Items = append(c.Items, draftItem(47, "Shorter order numbers", "Ready", "P2", "S"))
		}
	}
	m := draftOpen(t, draftModel(t, 160, 44, v, draftOptions(t)), "PVTI_41")
	matchesDraft(t, "board", do(m, "b"), 160, 44)
}

func TestDraftTelemetry(t *testing.T) {
	v := draftView()
	draftTrends(&v)
	m := draftModel(t, 160, 44, v, draftOptions(t))
	matchesDraft(t, "telemetry", do(m, "T"), 160, 44,
		draftChange{row: 5, was: "6 points ahead of pace", now: "8 points ahead of pace", why: "what the drawing's own clock and quota come to"})
}
