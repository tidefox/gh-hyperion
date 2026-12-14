package opbrief

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func newJournal(t *testing.T, now *time.Time) *journal.Journal {
	t.Helper()
	j, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	j.Now = func() time.Time { return *now }
	return j
}

func TestStateRoundTripAndNoneYet(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	j := newJournal(t, &now)
	if _, ok, err := ReadState(j, "acme-widgets"); err != nil || ok {
		t.Fatalf("fresh state: ok=%v err=%v, want none", ok, err)
	}
	if err := WriteState(j, "acme-widgets", State{Time: now}); err != nil {
		t.Fatal(err)
	}
	st, ok, err := ReadState(j, "acme-widgets")
	if err != nil || !ok || !st.Time.Equal(now) {
		t.Fatalf("read back: %v %v %v", st, ok, err)
	}
	// The state file is not a journal: no item may appear for it.
	items, err := j.Items("acme-widgets")
	if err != nil || len(items) != 0 {
		t.Fatalf("state listed as items: %v %v", items, err)
	}
	// Nothing is left beside it.
	ents, _ := os.ReadDir(filepath.Join(j.Root, "acme-widgets"))
	if len(ents) != 1 {
		t.Fatalf("directory holds %d files, want only the state", len(ents))
	}
}

func TestUnreadableStateIsNoState(t *testing.T) {
	now := time.Now()
	j := newJournal(t, &now)
	p, err := j.File("acme-widgets", stateItem, ".json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ReadState(j, "acme-widgets"); err != nil || ok {
		t.Fatalf("garbage state: ok=%v err=%v, want none and no error", ok, err)
	}
}

func TestEventsAreOnlyThoseInTheWindow(t *testing.T) {
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	now := t0
	j := newJournal(t, &now)
	add := func(at time.Time, item, kind string, f map[string]any) {
		t.Helper()
		now = at
		if _, err := j.Append("acme-widgets", item, kind, f); err != nil {
			t.Fatal(err)
		}
	}
	add(t0, "PVTI_a", lanerec.KindClaim, map[string]any{"mode": lanerec.ModeOperator})
	add(t0.Add(time.Hour), "PVTI_a", lanerec.KindPush, map[string]any{"sha": "abc", "pr": 7})
	add(t0.Add(2*time.Hour), "PVTI_a", lanerec.KindReview, map[string]any{"pr": 7})
	add(t0.Add(3*time.Hour), "PVTI_a", lanerec.KindClose, map[string]any{"forced": false})
	add(t0.Add(4*time.Hour), "PVTI_b", lanerec.KindFailure, map[string]any{"reason": "verify kept failing"})
	add(t0.Add(5*time.Hour), "PVTI_b", lanerec.KindWake, map[string]any{"reason": "red"})
	add(t0.Add(6*time.Hour), "PVTI_c", lanerec.KindNeedsYou, map[string]any{"reason": "conflict"})

	since, until := t0.Add(90*time.Minute), t0.Add(6*time.Hour)
	got, err := Events(j, "acme-widgets", since, until)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		Item, Kind string
		PR         int
	}
	var rows []row
	for _, e := range got {
		rows = append(rows, row{e.Item, e.Kind, e.PR})
	}
	want := []row{
		{"PVTI_a", InReview, 7},
		{"PVTI_a", Closed, 7}, // the close names the lane's pull request from its push
		{"PVTI_b", Failed, 0},
		{"PVTI_c", NeedsYou, 0}, // until is inclusive; the wake is no event
	}
	if len(rows) != len(want) {
		t.Fatalf("events = %+v, want %+v", rows, want)
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Errorf("event %d = %+v, want %+v", i, rows[i], want[i])
		}
	}
	// Strictly after since: an entry at since itself belongs to the earlier brief.
	if got, _ := Events(j, "acme-widgets", t0.Add(3*time.Hour), t0.Add(3*time.Hour)); len(got) != 0 {
		t.Errorf("window (t, t] has %d events, want 0", len(got))
	}
}
