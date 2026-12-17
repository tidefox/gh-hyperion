package opbrief

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/usage"
)

func TestSummarizeQuotasUnpaced(t *testing.T) {
	got := SummarizeQuotas(nil)
	if !got.Unpaced || len(got.Pools) != 0 {
		t.Fatalf("SummarizeQuotas(nil) = %+v, want unpaced with empty pools", got)
	}
}

func TestSummarizeQuotasBehindAheadStaleAndMissing(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	weeklyReset := now.Add(84 * time.Hour) // halfway through 168h week -> elapsed 0.50 -> pace 35%
	shortReset := now.Add(2 * time.Hour)
	fresh := now.Add(-2 * time.Minute)
	stale := now.Add(-15 * time.Minute)

	pool := usage.Pool{
		Name:          "claude",
		Harness:       "claude",
		WeeklyShare:   0.70,
		WindowReserve: 0.20, // limit 80%
		PerLane:       0.07,
		MaxAge:        10 * time.Minute,
	}

	t.Run("behind pace with lane headroom", func(t *testing.T) {
		snap := usage.Snapshot{
			Pool: "claude",
			Windows: map[string]usage.Window{
				"seven_day": {Used: 0.14, ResetsAt: weeklyReset, SeenAt: fresh, Source: usage.ClaudeSource}, // pace 35% -> 21% behind -> 3 lanes total; 0 running -> 3 headroom
				"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: usage.ClaudeSource},  // limit 80% -> 10 lanes
			},
		}
		got := SummarizeQuotas([]usage.PoolCheck{usage.CheckSnapshot(snap, pool, 0, now)})
		if got.Unpaced || len(got.Pools) != 1 {
			t.Fatalf("got = %+v", got)
		}
		p := got.Pools[0]
		if !p.Allowed || p.Headroom != 3 || p.Stale || p.Closed != "" {
			t.Fatalf("pool = %+v, want allowed headroom=3", p)
		}
		want := "claude: week 14% (21% behind pace, resets 2026-12-20T22:00:00Z), 5h 10% (resets 2026-12-17T12:00:00Z), 3 lanes of headroom"
		if p.Line != want {
			t.Errorf("line =\n  %q\nwant:\n  %q", p.Line, want)
		}
	})

	t.Run("running lanes reduce headroom to singular lane", func(t *testing.T) {
		snap := usage.Snapshot{
			Pool: "claude",
			Windows: map[string]usage.Window{
				"seven_day": {Used: 0.14, ResetsAt: weeklyReset, SeenAt: fresh, Source: usage.ClaudeSource}, // 3 total - 2 running = 1 lane
				"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: usage.ClaudeSource},
			},
		}
		got := SummarizeQuotas([]usage.PoolCheck{usage.CheckSnapshot(snap, pool, 2, now)})
		p := got.Pools[0]
		if !p.Allowed || p.Headroom != 1 {
			t.Fatalf("pool = %+v, want allowed headroom=1", p)
		}
		if !strings.HasSuffix(p.Line, ", 1 lane of headroom") {
			t.Errorf("line = %q, want singular 1 lane of headroom", p.Line)
		}
	})

	t.Run("ahead of pace closes gate with reset time", func(t *testing.T) {
		snap := usage.Snapshot{
			Pool: "claude",
			Windows: map[string]usage.Window{
				"seven_day": {Used: 0.43, ResetsAt: weeklyReset, SeenAt: fresh, Source: usage.ClaudeSource}, // 8% ahead of 35% pace
				"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: usage.ClaudeSource},
			},
		}
		got := SummarizeQuotas([]usage.PoolCheck{usage.CheckSnapshot(snap, pool, 0, now)})
		p := got.Pools[0]
		if p.Allowed || p.Headroom != 0 {
			t.Fatalf("pool = %+v, want closed headroom=0", p)
		}
		wantLine := "claude: week 43% (8% ahead of pace, resets 2026-12-20T22:00:00Z), 5h 10% (resets 2026-12-17T12:00:00Z), 0 lanes of headroom (closed)"
		if p.Line != wantLine {
			t.Errorf("line =\n  %q\nwant:\n  %q", p.Line, wantLine)
		}
		wantClosed := "claims wait, nothing is broken; weekly pace closed, resets 2026-12-20T22:00:00Z"
		if p.Closed != wantClosed {
			t.Errorf("closed = %q, want %q", p.Closed, wantClosed)
		}
	})

	t.Run("window reserve caps headroom and closes gate", func(t *testing.T) {
		snap := usage.Snapshot{
			Pool: "claude",
			Windows: map[string]usage.Window{
				"seven_day": {Used: 0.05, ResetsAt: weeklyReset, SeenAt: fresh, Source: usage.ClaudeSource}, // 4 lanes weekly
				"five_hour": {Used: 0.66, ResetsAt: shortReset, SeenAt: fresh, Source: usage.ClaudeSource},  // 0.80 - 0.66 = 0.14 -> 2 lanes short
			},
		}
		got := SummarizeQuotas([]usage.PoolCheck{usage.CheckSnapshot(snap, pool, 0, now)})
		if p := got.Pools[0]; !p.Allowed || p.Headroom != 2 {
			t.Fatalf("capped by short window: pool = %+v, want headroom=2", p)
		}

		snap.Windows["five_hour"] = usage.Window{Used: 0.75, ResetsAt: shortReset, SeenAt: fresh, Source: usage.ClaudeSource}
		got = SummarizeQuotas([]usage.PoolCheck{usage.CheckSnapshot(snap, pool, 0, now)})
		p := got.Pools[0]
		if p.Allowed || p.Headroom != 0 {
			t.Fatalf("short closed: pool = %+v", p)
		}
		wantClosed := "claims wait, nothing is broken; window reserve closed, resets 2026-12-17T12:00:00Z"
		if p.Closed != wantClosed {
			t.Errorf("closed = %q, want %q", p.Closed, wantClosed)
		}
	})

	t.Run("stale snapshot names age and closes gate", func(t *testing.T) {
		snap := usage.Snapshot{
			Pool: "claude",
			Windows: map[string]usage.Window{
				"seven_day": {Used: 0.14, ResetsAt: weeklyReset, SeenAt: stale, Source: usage.ClaudeSource},
				"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: stale, Source: usage.ClaudeSource},
			},
		}
		got := SummarizeQuotas([]usage.PoolCheck{usage.CheckSnapshot(snap, pool, 0, now)})
		p := got.Pools[0]
		if p.Allowed || p.Headroom != 0 || !p.Stale || p.StaleAge != "15m" {
			t.Fatalf("stale pool = %+v, want stale 15m closed", p)
		}
		for _, want := range []string{"stale 15m old", "21% behind pace", "0 lanes of headroom (closed)"} {
			if !strings.Contains(p.Line, want) {
				t.Errorf("stale line %q lacks %q", p.Line, want)
			}
		}
		if !strings.Contains(p.Closed, "stale (15m old)") || !strings.Contains(p.Closed, weeklyReset.Format(time.RFC3339)) {
			t.Errorf("stale closed = %q", p.Closed)
		}
	})

	t.Run("missing and unreadable snapshots", func(t *testing.T) {
		emptyDir := t.TempDir()
		got := SummarizeQuotas([]usage.PoolCheck{usage.CheckPool(emptyDir, pool, 0, now)})
		p := got.Pools[0]
		if p.Allowed || !p.Missing || p.Headroom != 0 {
			t.Fatalf("missing pool = %+v", p)
		}
		if p.Line != "claude: missing usage snapshot, 0 lanes of headroom (closed)" {
			t.Errorf("missing line = %q", p.Line)
		}
		if p.Closed != "claims wait, nothing is broken; missing usage snapshot" {
			t.Errorf("missing closed = %q", p.Closed)
		}

		badDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(badDir, "usage-claude.json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		got = SummarizeQuotas([]usage.PoolCheck{usage.CheckPool(badDir, pool, 0, now)})
		p = got.Pools[0]
		if p.Line != "claude: unreadable usage snapshot, 0 lanes of headroom (closed)" {
			t.Errorf("unreadable line = %q", p.Line)
		}
	})

	t.Run("on pace formats cleanly", func(t *testing.T) {
		snap := usage.Snapshot{
			Pool: "claude",
			Windows: map[string]usage.Window{
				"seven_day": {Used: 0.35, ResetsAt: weeklyReset, SeenAt: fresh, Source: usage.ClaudeSource},
				"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: usage.ClaudeSource},
			},
		}
		got := SummarizeQuotas([]usage.PoolCheck{usage.CheckSnapshot(snap, pool, 0, now)})
		if !strings.Contains(got.Pools[0].Line, "week 35% (on pace,") {
			t.Errorf("line = %q, want 'on pace'", got.Pools[0].Line)
		}
	})
}
