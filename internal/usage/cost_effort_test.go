package usage

import (
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func TestLaneCostCarriesTheClaimsEffort(t *testing.T) {
	claim := journal.Entry{Kind: lanerec.KindClaim, Fields: map[string]any{"harness": "claude", "model": "claude-sonnet-5-5", "size": "M", "effort": "high"}}
	old := journal.Entry{Kind: lanerec.KindClaim, Fields: map[string]any{"harness": "claude", "model": "claude-sonnet-5-5", "size": "M"}}
	closed := func(cost map[string]any) journal.Entry {
		return journal.Entry{Kind: lanerec.KindClose, Fields: map[string]any{"cost": cost}}
	}
	for _, tc := range []struct {
		name  string
		claim journal.Entry
		cost  map[string]any
		want  string
	}{
		{"recorded at close", claim, map[string]any{"pool": "claude", "effort": "medium"}, "medium"},
		{"taken from the claim", claim, map[string]any{"pool": "claude"}, "high"},
		{"old entries", old, map[string]any{"pool": "claude"}, ""},
	} {
		got := itemLaneCosts("acme-widgets", "PVTI_1", []journal.Entry{tc.claim, closed(tc.cost)})
		if len(got) != 1 || got[0].Cost.Effort != tc.want {
			t.Errorf("%s: samples = %+v, want effort %q", tc.name, got, tc.want)
		}
	}
}
