//go:build unix

package lane

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func rateLimitLine(status string, reset time.Time, overage bool) string {
	return fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"%s","resetsAt":%d,"rateLimitType":"five_hour","isUsingOverage":%t}}`+"\n", status, reset.Unix(), overage)
}

// Only a refused request parks the lane; every other turn without a verdict stays a failure.
func TestHeadlessTurnParksOnlyOnARefusedRequest(t *testing.T) {
	reset := time.Date(2026, 12, 23, 17, 0, 0, 0, time.UTC)
	quoted := `{"type":"assistant","message":{"content":[{"type":"text","text":"You've hit your 5-hour limit · resets 3pm (UTC)"}]}}` + "\n"
	for name, tc := range map[string]struct {
		stream string
		parked bool
	}{
		"rejected":        {rateLimitLine("rejected", reset, false), true},
		"allowed":         {rateLimitLine("allowed", reset, false), false},
		"allowed_warning": {rateLimitLine("allowed_warning", reset, false), false},
		"overage":         {rateLimitLine("rejected", reset, true), false},
		"quoted by model": {quoted, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHeadlessRig(t)
			r.turn.Pool = "claude-main"
			r.stream(tc.stream)
			r.run(context.Background())
			parks, fails := r.entries(lanerec.KindParked), r.entries(KindFailure)
			if !tc.parked {
				if len(parks) != 0 || len(fails) != 1 {
					t.Fatalf("parks = %+v, failures = %+v, want a failure only", parks, fails)
				}
				return
			}
			if len(parks) != 1 || len(fails) != 0 {
				t.Fatalf("parks = %+v, failures = %+v, want a park only", parks, fails)
			}
			f := parks[0].Fields
			if f["pool"] != "claude-main" || f["harness"] != "claude" || f["reset_at"] != reset.Format(time.RFC3339) {
				t.Errorf("park = %+v", f)
			}
		})
	}
}

// A verify that passed before the limit was reached stands.
func TestHeadlessTurnThatPassedIsNotParked(t *testing.T) {
	r := newHeadlessRig(t)
	r.hookWrites(KindVerifyPassed, "{}")
	r.stream(rateLimitLine("rejected", time.Now().Add(time.Hour), false))
	if res := r.run(context.Background()); !res.Passed {
		t.Fatalf("result = %+v", res)
	}
	if got := r.entries(lanerec.KindParked); len(got) != 0 {
		t.Fatalf("parked: %+v", got)
	}
}

// Without an event, the message's clock time is read as of the turn, so the foreman, looking
// after the reset, does not wait for the next day's.
func TestHeadlessTurnParksOnTheLimitMessage(t *testing.T) {
	r := newHeadlessRig(t)
	r.jr.Now = func() time.Time { return time.Date(2026, 12, 23, 14, 59, 0, 0, time.UTC) }
	r.stream(`{"type":"assistant","message":{"content":[{"type":"text","text":"You've hit your 5-hour limit · resets 3pm (UTC)"}]},"error":"rate_limit"}` + "\n")
	var out strings.Builder
	r.turn.Out = &out
	r.run(context.Background())
	got := r.entries(lanerec.KindParked)
	if len(got) != 1 || got[0].Fields["reset_at"] != "2026-12-23T15:00:00Z" || got[0].Fields["pool"] != "claude" {
		t.Fatalf("parks = %+v", got)
	}
	if !strings.Contains(out.String(), "\n"+HeadlessParkedPrefix) {
		t.Errorf("pane lacks the park line:\n%s", out.String())
	}
}
