package main

import (
	"strings"
	"testing"
	"time"

	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

// A shadow pool refuses nothing, so status must not let its closed gates read as stopping claims.
func TestStatusSaysWhenAClosedGateOnlyWatches(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	weeklyReset := now.Add(84 * time.Hour)
	shortReset := now.Add(2 * time.Hour)
	const pool = "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = 0.2\n"

	// With 2 running lanes the cost is 21% and the weekly pace 35%, so 20% used closes
	// the weekly gate and leaves the window reserve open.
	status := func(t *testing.T, pools string, seen time.Time) string {
		t.Helper()
		e := newLaneEnv(t)
		setClaimClock(t, now)
		writePoolsConfig(t, pools)
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.20, ResetsAt: weeklyReset, SeenAt: seen, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: seen, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errb := hyp("status", "-C", e.root, "--no-checks")
		if code != 0 {
			t.Fatalf("code %d, err %q", code, errb)
		}
		return out
	}
	check := func(t *testing.T, out string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(out, want) {
				t.Errorf("status output lacks %q:\n%s", want, out)
			}
		}
	}
	weekly := "seven_day  20% used, pace 35%, resets " + weeklyReset.Format(time.RFC3339)
	short := "five_hour  10% used, limit 80%, resets " + shortReset.Format(time.RFC3339)
	fresh := now.Add(-2 * time.Minute)

	t.Run("shadow pool", func(t *testing.T) {
		out := status(t, pool+"shadow = true\n", fresh)
		check(t, out,
			"quota claude (claude): open, shadow (weekly share 70%",
			weekly+" [weekly pace: would refuse]",
			short+" [window reserve: open]",
		)
		if strings.Contains(out, "closed") {
			t.Errorf("a shadow pool must not read as closed:\n%s", out)
		}
	})

	t.Run("shadow pool with a stale reading", func(t *testing.T) {
		out := status(t, pool+"shadow = true\n", now.Add(-15*time.Minute))
		check(t, out, weekly+" [weekly pace: would refuse, stale 15m > 10m]")
	})

	t.Run("enforcing pool", func(t *testing.T) {
		out := status(t, pool, fresh)
		check(t, out,
			"quota claude (claude): closed (weekly share 70%",
			weekly+" [weekly pace: closed]",
			short+" [window reserve: open]",
		)
		for _, not := range []string{"shadow", "would refuse"} {
			if strings.Contains(out, not) {
				t.Errorf("an enforcing pool's status must not say %q:\n%s", not, out)
			}
		}
	})
}
