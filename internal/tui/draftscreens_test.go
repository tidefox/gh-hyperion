package tui

import (
	"testing"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// Each drawn screen, reached by the keys that reach it.

func TestDraftMain(t *testing.T) {
	m := draftOpen(t, draftModel(t, 160, 44, draftView(), draftOptions(t)), "PVTI_41")
	matchesDraft(t, "main", m, 160, 44)
}

func TestDraftNarrow(t *testing.T) {
	m := draftOpen(t, draftModel(t, 80, 44, draftView(), draftOptions(t)), "PVTI_41")
	m = do(m, "enter")
	matchesDraft(t, "narrow", m, 80, 44)
}

func TestDraftQuestion(t *testing.T) {
	m := draftOpen(t, draftModel(t, 160, 44, draftView(), draftOptions(t)), "PVTI_42")
	m = do(m, "enter")
	matchesDraft(t, "question", m, 160, 44)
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
	matchesDraft(t, "conductor", m, 160, 44)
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
	matchesDraft(t, "telemetry", do(m, "T"), 160, 44)
}
