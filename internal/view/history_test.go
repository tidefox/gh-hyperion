package view

import (
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// The risk: a card shown waiting on a question that was already answered.
func TestHistoryDropsAWaitThatIsOver(t *testing.T) {
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	add := func(kind string, fields map[string]any) {
		if _, err := jr.Append("acme-widgets", "PVTI_a", kind, fields); err != nil {
			t.Fatal(err)
		}
	}
	read := func(status string) Item {
		it := Item{ID: "PVTI_a", Status: status}
		builder{o: Options{Project: "acme-widgets"}, jr: jr}.history(&it)
		return it
	}
	add(lanerec.KindNeedsYou, map[string]any{"failure_kind": "ruling", "reason": "which cache?", "previous_status": board.Ready})
	if it := read(board.NeedsYou); it.From != board.Ready || it.Waits != "ruling: which cache?" {
		t.Errorf("waiting: from %q, waits %q", it.From, it.Waits)
	}
	add(lanerec.KindRuling, nil)
	if it := read(board.NeedsYou); it.From != "" || it.Waits != "" {
		t.Errorf("answered: from %q, waits %q", it.From, it.Waits)
	}
	if it := read(board.Done); !it.DoneAt.IsZero() {
		t.Errorf("done with no close: %v", it.DoneAt)
	}
	add(lanerec.KindClose, nil)
	if it := read(board.Done); it.DoneAt.IsZero() {
		t.Error("a closed lane has no time")
	}
}
