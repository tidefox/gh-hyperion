package usage

import (
	"strings"
	"testing"
	"time"
)

func TestCheckLargeQuota(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	weeklyReset := now.Add(84 * time.Hour)
	shortReset := now.Add(2 * time.Hour)
	pool := Pool{Name: "claude", Harness: "claude", WeeklyShare: 0.70, WindowReserve: 0.20, PerLane: 0.07}

	makeChecks := func(weeklyUsed, shortUsed float64) []PoolCheck {
		snap := Snapshot{
			Pool: "claude",
			Windows: map[string]Window{
				"seven_day": {Used: weeklyUsed, ResetsAt: weeklyReset, SeenAt: now.Add(-time.Minute), Source: ClaudeSource},
				"five_hour": {Used: shortUsed, ResetsAt: shortReset, SeenAt: now.Add(-time.Minute), Source: ClaudeSource},
			},
		}
		return []PoolCheck{CheckSnapshot(snap, pool, 0, now)}
	}

	t.Run("above threshold allows large claims", func(t *testing.T) {
		if ref := CheckLargeQuota(makeChecks(0.20, 0.50), 0.30); ref != nil {
			t.Fatalf("unexpected refusal: %v", ref)
		}
	})

	t.Run("at exact threshold allows large claims", func(t *testing.T) {
		if ref := CheckLargeQuota(makeChecks(0.20, 0.70), 0.30); ref != nil {
			t.Fatalf("at 30%% remaining boundary: unexpected refusal: %v", ref)
		}
	})

	t.Run("below threshold on short window refuses large claims", func(t *testing.T) {
		ref := CheckLargeQuota(makeChecks(0.20, 0.72), 0.30)
		if ref == nil {
			t.Fatal("expected refusal at 28% remaining below 30% floor")
		}
		if ref.Gate != GateLargeQuota || ref.Pool != "claude" || ref.Window != "five_hour" {
			t.Fatalf("ref = %+v", ref)
		}
		if !strings.Contains(ref.Error(), "(large quota threshold)") || !strings.Contains(ref.Error(), "28.0% remaining") {
			t.Errorf("error = %q", ref.Error())
		}
	})

	t.Run("below threshold on weekly window refuses large claims", func(t *testing.T) {
		ref := CheckLargeQuota(makeChecks(0.75, 0.10), 0.30)
		if ref == nil {
			t.Fatal("expected refusal at 25% weekly remaining below 30% floor")
		}
		if ref.Gate != GateLargeQuota || ref.Window != "seven_day" {
			t.Fatalf("ref = %+v", ref)
		}
	})

	t.Run("disabled threshold (0) allows", func(t *testing.T) {
		if ref := CheckLargeQuota(makeChecks(0.75, 0.75), 0); ref != nil {
			t.Fatalf("unexpected refusal with disabled floor: %v", ref)
		}
	})

	t.Run("missing or stale reading fails closed", func(t *testing.T) {
		staleChecks := []PoolCheck{{
			Pool: pool,
			Windows: []WindowCheck{{
				Pool:   "claude",
				Window: "five_hour",
				Stale:  true,
				Reason: "stale reading",
			}},
		}}
		if ref := CheckLargeQuota(staleChecks, 0.30); ref == nil || ref.Gate != GateLargeQuota {
			t.Fatalf("stale = %+v, want large quota refusal", ref)
		}
	})
}
