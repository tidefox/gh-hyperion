package foreman

import (
	"encoding/json"
	"testing"
	"time"
)

func TestClaimDecisionJSONHasUntilOnlyWithAnEndTime(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		until time.Time
		want  string // the until value; empty means no key
	}{
		{name: "no end time"},
		{name: "end time", until: now.Add(2 * time.Hour), want: `"2026-12-13T14:00:00Z"`},
		{name: "end time passed", until: now.Add(-time.Hour), want: `"2026-12-13T11:00:00Z"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(CheckClaim(ClaimGateInput{Until: tc.until, Now: now}))
			if err != nil {
				t.Fatal(err)
			}
			var keys map[string]json.RawMessage
			if err := json.Unmarshal(data, &keys); err != nil {
				t.Fatal(err)
			}
			got, ok := keys["until"]
			if ok != (tc.want != "") || string(got) != tc.want {
				t.Errorf("until = %s (present %t), want %q in %s", got, ok, tc.want, data)
			}
		})
	}
}
