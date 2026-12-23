package opbrief

import (
	"reflect"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// The brief's own list must not grow because a viewer lists more.
func TestEventsWithNamesMoreThanEvents(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	jr := &journal.Journal{Root: t.TempDir(), Now: func() time.Time { return at }}
	for _, k := range []string{lanerec.KindClaim, lanerec.KindPush, lanerec.KindWake} {
		if _, err := jr.Append("acme-widgets", "PVTI_a", k, map[string]any{"pr": 7}); err != nil {
			t.Fatal(err)
		}
	}
	brief, err := Events(jr, "acme-widgets", time.Time{}, at)
	if err != nil {
		t.Fatal(err)
	}
	claimed := Event{Time: at, Item: "PVTI_a", Kind: Claimed, PR: 7}
	if want := []Event{claimed}; !reflect.DeepEqual(brief, want) {
		t.Errorf("Events = %+v, want %+v", brief, want)
	}
	more, err := EventsWith(jr, "acme-widgets", time.Time{}, at, func(e journal.Entry) (Event, bool) {
		return Event{Kind: "pushed"}, e.Kind == lanerec.KindPush
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []Event{claimed, {Time: at, Item: "PVTI_a", Kind: "pushed", PR: 7}}; !reflect.DeepEqual(more, want) {
		t.Errorf("EventsWith = %+v, want %+v", more, want)
	}
}
