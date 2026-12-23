package foreman

import (
	"context"
	"slices"
	"testing"
)

// A claim gate whose base check is cut off by the foreman's stop must not say it claims.
func TestClaimGateWhileStopping(t *testing.T) {
	const unread = "cannot read the default branch's checks, claiming anyway: boom"
	for _, tc := range []struct {
		name    string
		stop    bool
		logs    []string
		claimed bool
	}{
		{name: "stopped during the read", stop: true},
		{name: "read failed while running", logs: []string{unread, "nothing claimed: empty"}, claimed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var logs []string
			claimed := false
			c := &Claiming{
				Log: func(line string) { logs = append(logs, line) },
				Gate: func(context.Context, int) (ClaimGate, error) {
					if tc.stop {
						cancel()
					}
					return ClaimGate{ClaimDecision: ClaimDecision{Allow: true}, BaseError: "boom"}, nil
				},
				Prepare: func(context.Context) *ClaimHold { return nil },
				Claim: func(context.Context) ClaimResult {
					claimed = true
					return ClaimResult{Outcome: ClaimNone, Text: "empty"}
				},
			}
			c.one(ctx)
			if !slices.Equal(logs, tc.logs) {
				t.Errorf("logs = %q, want %q", logs, tc.logs)
			}
			if claimed != tc.claimed {
				t.Errorf("claimed = %v, want %v", claimed, tc.claimed)
			}
		})
	}
}
