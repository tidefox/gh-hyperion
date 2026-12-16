package usage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func poolFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLoadConfigMissingFileIsUnpaced(t *testing.T) {
	cfg, err := LoadConfig(t.TempDir())
	if err != nil {
		t.Fatalf("LoadConfig missing file: %v", err)
	}
	if len(cfg.Pools) != 0 || len(cfg.PoolsForHarness("claude")) != 0 {
		t.Fatalf("cfg = %+v, want empty", cfg)
	}
	checks, err := CheckHarness(t.TempDir(), cfg, "claude", 0, t0)
	if err != nil || len(checks) != 0 {
		t.Fatalf("CheckHarness unpaced = %+v, %v; want nil, nil", checks, err)
	}
}

func TestLoadConfigUsesXDGConfigHomeByDefault(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	dir := filepath.Join(xdg, "hyperion")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ConfigFileName), poolFixture(t, "claude.toml"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig(\"\"): %v", err)
	}
	if len(cfg.PoolsForHarness("claude")) != 1 {
		t.Fatalf("pools = %+v, want claude from XDG_CONFIG_HOME", cfg.Pools)
	}
}

func TestParseConfigFixturesAndDefaults(t *testing.T) {
	cfg, err := ParseConfig(poolFixture(t, "claude.toml"), "claude.toml")
	if err != nil {
		t.Fatal(err)
	}
	p, ok := cfg.Pools["claude"]
	if !ok {
		t.Fatalf("pools = %+v, want claude", cfg.Pools)
	}
	if p.Name != "claude" || p.Harness != "claude" || p.WeeklyShare != 0.70 || p.WindowReserve != 0.20 ||
		p.PerLane != DefaultPerLane || p.MaxAge != DefaultMaxAge ||
		p.WeeklyWindow != DefaultWeeklyWindow || p.ShortWindow != DefaultShortWindow || p.WeeklyPeriod != DefaultWeeklyPeriod {
		t.Fatalf("pool = %+v", p)
	}

	custom, err := ParseConfig(poolFixture(t, "custom.toml"), "custom.toml")
	if err != nil {
		t.Fatal(err)
	}
	cp := custom.Pools["claude"]
	if cp.WeeklyShare != 0.60 || cp.WindowReserve != 0.25 || cp.PerLane != 0.05 || cp.MaxAge != 15*time.Minute ||
		cp.WeeklyWindow != "weekly" || cp.ShortWindow != "rolling" || cp.WeeklyPeriod != 168*time.Hour {
		t.Fatalf("custom pool = %+v", cp)
	}

	multi, err := ParseConfig(poolFixture(t, "multi.toml"), "multi.toml")
	if err != nil {
		t.Fatal(err)
	}
	if got := multi.PoolsForHarness("claude"); len(got) != 1 || got[0].Name != "claude" {
		t.Errorf("claude pools = %+v", got)
	}
	if got := multi.PoolsForHarness("agy"); len(got) != 1 || got[0].Name != "agy" || got[0].MaxAge != 5*time.Minute {
		t.Errorf("agy pools = %+v", got)
	}
	if got := multi.PoolsForHarness("other"); len(got) != 0 {
		t.Errorf("other pools = %+v, want none", got)
	}
}

func TestParseConfigRejectsBadFiles(t *testing.T) {
	cases := map[string]struct {
		body string
		want string
	}{
		"syntax error": {
			body: `[pools.claude`,
			want: "pools.toml",
		},
		"unknown top key": {
			body: "[pool.claude]\nharness = \"claude\"\n",
			want: "unknown key",
		},
		"unknown pool key": {
			body: "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = 0.2\nshare = 0.5\n",
			want: "unknown key",
		},
		"bad pool name": {
			body: "[pools.\"Bad Pool\"]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = 0.2\n",
			want: "lowercase word",
		},
		"missing harness": {
			body: "[pools.claude]\nweekly_share = 0.7\nwindow_reserve = 0.2\n",
			want: "harness: required",
		},
		"unknown harness": {
			body: "[pools.claude]\nharness = \"claude-code\"\nweekly_share = 0.7\nwindow_reserve = 0.2\n",
			want: "unknown harness",
		},
		"missing weekly_share": {
			body: "[pools.claude]\nharness = \"claude\"\nwindow_reserve = 0.2\n",
			want: "weekly_share: required",
		},
		"weekly_share > 1": {
			body: "[pools.claude]\nharness = \"claude\"\nweekly_share = 1.2\nwindow_reserve = 0.2\n",
			want: "weekly_share",
		},
		"missing window_reserve": {
			body: "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.7\n",
			want: "window_reserve: required",
		},
		"window_reserve < 0": {
			body: "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = -0.1\n",
			want: "window_reserve",
		},
		"per_lane zero": {
			body: "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = 0.2\nper_lane = 0\n",
			want: "per_lane",
		},
		"bad max_age": {
			body: "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = 0.2\nmax_age = \"0s\"\n",
			want: "max_age",
		},
		"bad weekly_window": {
			body: "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = 0.2\nweekly_window = \"Bad Window\"\n",
			want: "weekly_window",
		},
		"bad short_window": {
			body: "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = 0.2\nshort_window = \"Bad Window\"\n",
			want: "short_window",
		},
		"bad weekly_period": {
			body: "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = 0.2\nweekly_period = \"-1h\"\n",
			want: "weekly_period",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseConfig([]byte(tc.body), "pools.toml"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("ParseConfig error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func makeSnap(now time.Time, weeklyUsed float64, weeklyReset time.Time, weeklySeen time.Time, shortUsed float64, shortReset time.Time, shortSeen time.Time) Snapshot {
	return Snapshot{
		Pool: "claude",
		Windows: map[string]Window{
			"seven_day": {Used: weeklyUsed, ResetsAt: weeklyReset, SeenAt: weeklySeen, Source: ClaudeSource},
			"five_hour": {Used: shortUsed, ResetsAt: shortReset, SeenAt: shortSeen, Source: ClaudeSource},
		},
	}
}

func TestGateWeeklyPaceBehindAtAndAhead(t *testing.T) {
	// Halfway through the 7-day week: elapsed = 0.5, share = 0.70 => pace = 0.35.
	// With per_lane = 0.07 and running = 0 => cost = 0.07.
	// 0.28 + 0.07 == 0.35 (also exercises IEEE-754 boundary rounding).
	pool := Pool{Name: "claude", Harness: "claude", WeeklyShare: 0.70, WindowReserve: 0.20}
	weeklyReset := t0.Add(84 * time.Hour) // 3.5 days left -> 50% elapsed
	shortReset := t0.Add(3 * time.Hour)
	seen := t0.Add(-2 * time.Minute)

	cases := []struct {
		name    string
		used    float64
		running int
		allowed bool
	}{
		{"behind pace", 0.20, 0, true},
		{"at pace", 0.28, 0, true},
		{"ahead of pace", 0.281, 0, false},
		{"running lane scales cost fits", 0.21, 1, true},     // 0.21 + 0.14 == 0.35
		{"running lane scales cost crosses", 0.22, 1, false}, // 0.22 + 0.14 = 0.36 > 0.35
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := makeSnap(t0, tc.used, weeklyReset, seen, 0.10, shortReset, seen)
			res := CheckSnapshot(snap, pool, tc.running, t0)
			if res.Allowed != tc.allowed {
				t.Fatalf("Allowed = %v, want %v (reason: %s)", res.Allowed, tc.allowed, res.Reason)
			}
			if !tc.allowed {
				ref := res.Refusal()
				if ref == nil || ref.Pool != "claude" || ref.Window != "seven_day" || ref.Gate != GateWeeklyPace {
					t.Fatalf("refusal = %+v", ref)
				}
				for _, want := range []string{"pool claude", "seven_day", "weekly pace", "exceeds 35.0% pace", weeklyReset.Format(time.RFC3339)} {
					if !strings.Contains(ref.Error(), want) {
						t.Errorf("error %q lacks %q", ref.Error(), want)
					}
				}
			}
		})
	}
}

func TestGateWindowReserveInsideAtAndPast(t *testing.T) {
	// Weekly is well behind pace (50% elapsed, share 0.70 -> 0.35; used 0.05).
	// Window reserve = 0.30 -> limit = 0.70. Cost with running=0 is 0.07.
	// 0.63 + 0.07 == 0.70 (also exercises IEEE-754 boundary rounding).
	pool := Pool{Name: "claude", Harness: "claude", WeeklyShare: 0.70, WindowReserve: 0.30}
	weeklyReset := t0.Add(84 * time.Hour)
	shortReset := t0.Add(2 * time.Hour)
	seen := t0.Add(-1 * time.Minute)

	cases := []struct {
		name    string
		used    float64
		running int
		allowed bool
	}{
		{"inside reserve", 0.50, 0, true},
		{"at reserve limit", 0.63, 0, true},
		{"past reserve", 0.631, 0, false},
		{"running lane crosses reserve", 0.60, 1, false}, // 0.60 + 0.14 = 0.74 > 0.70
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := makeSnap(t0, 0.05, weeklyReset, seen, tc.used, shortReset, seen)
			res := CheckSnapshot(snap, pool, tc.running, t0)
			if res.Allowed != tc.allowed {
				t.Fatalf("Allowed = %v, want %v (reason: %s)", res.Allowed, tc.allowed, res.Reason)
			}
			if !tc.allowed {
				ref := res.Refusal()
				if ref == nil || ref.Pool != "claude" || ref.Window != "five_hour" || ref.Gate != GateWindowReserve {
					t.Fatalf("refusal = %+v", ref)
				}
				for _, want := range []string{"pool claude", "five_hour", "window reserve", "exceeds 70.0% limit", "30.0% reserve", shortReset.Format(time.RFC3339)} {
					if !strings.Contains(ref.Error(), want) {
						t.Errorf("error %q lacks %q", ref.Error(), want)
					}
				}
			}
		})
	}
}

func TestGateWeeklyCheckedFirstWhenBothFail(t *testing.T) {
	pool := Pool{Name: "claude", Harness: "claude", WeeklyShare: 0.70, WindowReserve: 0.20}
	snap := makeSnap(t0, 0.50, t0.Add(84*time.Hour), t0, 0.90, t0.Add(2*time.Hour), t0)
	res := CheckSnapshot(snap, pool, 0, t0)
	if res.Allowed {
		t.Fatal("expected refusal when both gates fail")
	}
	ref := res.Refusal()
	if ref.Window != "seven_day" || ref.Gate != GateWeeklyPace {
		t.Fatalf("first refusal = %+v, want weekly pace first", ref)
	}
	if len(res.Windows) != 2 || res.Windows[0].Allowed || res.Windows[1].Allowed {
		t.Fatalf("both windows should be evaluated and marked not allowed: %+v", res.Windows)
	}
}

func TestGateStalenessFreshStaleAndPastReset(t *testing.T) {
	pool := Pool{Name: "claude", Harness: "claude", WeeklyShare: 0.70, WindowReserve: 0.20, MaxAge: 10 * time.Minute}
	weeklyReset := t0.Add(84 * time.Hour)
	shortReset := t0.Add(2 * time.Hour)

	t.Run("fresh at exact max_age", func(t *testing.T) {
		seen := t0.Add(-10 * time.Minute)
		snap := makeSnap(t0, 0.10, weeklyReset, seen, 0.20, shortReset, seen)
		res := CheckSnapshot(snap, pool, 0, t0)
		if !res.Allowed {
			t.Fatalf("expected allowed at exact max_age, got %s", res.Reason)
		}
	})

	t.Run("stale weekly before reset refuses", func(t *testing.T) {
		snap := makeSnap(t0, 0.10, weeklyReset, t0.Add(-11*time.Minute), 0.20, shortReset, t0.Add(-1*time.Minute))
		res := CheckSnapshot(snap, pool, 0, t0)
		if res.Allowed {
			t.Fatal("expected refusal for stale weekly window")
		}
		ref := res.Refusal()
		if !ref.Check.Stale || ref.Window != "seven_day" || ref.Gate != GateWeeklyPace {
			t.Fatalf("refusal = %+v", ref)
		}
		for _, want := range []string{"pool claude", "seven_day", "weekly pace", "stale"} {
			if !strings.Contains(ref.Error(), want) {
				t.Errorf("error %q lacks %q", ref.Error(), want)
			}
		}
	})

	t.Run("stale short window before reset refuses", func(t *testing.T) {
		snap := makeSnap(t0, 0.10, weeklyReset, t0.Add(-1*time.Minute), 0.20, shortReset, t0.Add(-15*time.Minute))
		res := CheckSnapshot(snap, pool, 0, t0)
		if res.Allowed {
			t.Fatal("expected refusal for stale five_hour window")
		}
		ref := res.Refusal()
		if !ref.Check.Stale || ref.Window != "five_hour" || ref.Gate != GateWindowReserve {
			t.Fatalf("refusal = %+v", ref)
		}
		for _, want := range []string{"pool claude", "five_hour", "window reserve", "stale"} {
			if !strings.Contains(ref.Error(), want) {
				t.Errorf("error %q lacks %q", ref.Error(), want)
			}
		}
	})

	t.Run("stale short window past reset counts as 0 used", func(t *testing.T) {
		// five_hour was 95% used 6 hours ago, and reset 1 hour ago -> counts as 0 used.
		snap := makeSnap(t0, 0.10, weeklyReset, t0.Add(-2*time.Minute), 0.95, t0.Add(-1*time.Hour), t0.Add(-6*time.Hour))
		res := CheckSnapshot(snap, pool, 0, t0)
		if !res.Allowed {
			t.Fatalf("expected allowed when stale five_hour is past reset, got %s", res.Reason)
		}
		short := res.Windows[1]
		if !short.ResetPassed || short.Used != 0 || short.Stale {
			t.Fatalf("short window = %+v, want ResetPassed=true, Used=0, Stale=false", short)
		}
	})

	t.Run("stale weekly past reset counts as 0 used and advances week boundary", func(t *testing.T) {
		// Weekly reset was 3.5 days ago -> 50% into the new week (pace 0.35), used=0 -> 0 + 0.07 <= 0.35.
		oldWeeklyReset := t0.Add(-84 * time.Hour)
		oldSeen := t0.Add(-90 * time.Hour)
		snap := makeSnap(t0, 0.95, oldWeeklyReset, oldSeen, 0.95, t0.Add(-2*time.Hour), oldSeen)
		res := CheckSnapshot(snap, pool, 0, t0)
		if !res.Allowed {
			t.Fatalf("expected allowed halfway into new week after reset, got %s", res.Reason)
		}
		w := res.Windows[0]
		if !w.ResetPassed || w.Used != 0 || w.Elapsed != 0.5 || !w.ResetsAt.Equal(t0.Add(84*time.Hour)) {
			t.Fatalf("weekly check = %+v", w)
		}
	})

	t.Run("stale weekly just past reset is 0 used but still paced against new week", func(t *testing.T) {
		// Weekly reset was 15m ago -> ~0.15% into the new week (pace ~0.1%), so 0 + 7% exceeds pace.
		justReset := t0.Add(-15 * time.Minute)
		oldSeen := t0.Add(-2 * time.Hour)
		snap := makeSnap(t0, 0.95, justReset, oldSeen, 0.95, t0.Add(-1*time.Hour), oldSeen)
		res := CheckSnapshot(snap, pool, 0, t0)
		if res.Allowed {
			t.Fatal("expected weekly pace refusal right after weekly reset")
		}
		w := res.Windows[0]
		if w.Stale || !w.ResetPassed || w.Used != 0 {
			t.Fatalf("weekly check = %+v, want ResetPassed=true, Used=0, Stale=false", w)
		}
		if !strings.Contains(res.Reason, "0.0% used") || !strings.Contains(res.Reason, "weekly pace") {
			t.Errorf("reason = %q", res.Reason)
		}
	})

	t.Run("stale weekly more than a week past reset wraps cleanly", func(t *testing.T) {
		// 10.5 days past reset = 1 full week + 3.5 days -> elapsed = 0.5.
		oldReset := t0.Add(-(7*24 + 84) * time.Hour)
		snap := makeSnap(t0, 0.90, oldReset, oldReset.Add(-time.Hour), 0.90, oldReset, oldReset.Add(-time.Hour))
		res := CheckSnapshot(snap, pool, 0, t0)
		if !res.Allowed {
			t.Fatalf("expected allowed 10.5 days past reset, got %s", res.Reason)
		}
		if res.Windows[0].Elapsed != 0.5 {
			t.Errorf("elapsed = %v, want 0.5", res.Windows[0].Elapsed)
		}
	})
}

func TestGateMissingAndUnreadableSnapshots(t *testing.T) {
	pool := Pool{Name: "claude", Harness: "claude", WeeklyShare: 0.70, WindowReserve: 0.20}

	t.Run("missing snapshot file", func(t *testing.T) {
		res := CheckPool(t.TempDir(), pool, 0, t0)
		if res.Allowed {
			t.Fatal("expected refusal for missing snapshot")
		}
		ref := res.Refusal()
		if !errors.Is(ref, fs.ErrNotExist) {
			t.Errorf("expected ErrNotExist wrap, got %v", ref.Err)
		}
		for _, want := range []string{"pool claude", "seven_day", "weekly pace", "missing usage snapshot"} {
			if !strings.Contains(ref.Error(), want) {
				t.Errorf("error %q lacks %q", ref.Error(), want)
			}
		}
	})

	t.Run("corrupt snapshot file", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "usage-claude.json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		res := CheckPool(root, pool, 0, t0)
		if res.Allowed {
			t.Fatal("expected refusal for corrupt snapshot")
		}
		for _, want := range []string{"pool claude", "seven_day", "weekly pace", "unreadable usage snapshot"} {
			if !strings.Contains(res.Reason, want) {
				t.Errorf("reason %q lacks %q", res.Reason, want)
			}
		}
	})

	t.Run("snapshot missing seven_day", func(t *testing.T) {
		snap := Snapshot{
			Pool: "claude",
			Windows: map[string]Window{
				"five_hour": {Used: 0.10, ResetsAt: t0.Add(2 * time.Hour), SeenAt: t0, Source: ClaudeSource},
			},
		}
		res := CheckSnapshot(snap, pool, 0, t0)
		if res.Allowed {
			t.Fatal("expected refusal when seven_day is missing")
		}
		ref := res.Refusal()
		if !ref.Check.Missing || ref.Window != "seven_day" || ref.Gate != GateWeeklyPace {
			t.Fatalf("refusal = %+v", ref)
		}
	})

	t.Run("snapshot missing five_hour", func(t *testing.T) {
		snap := Snapshot{
			Pool: "claude",
			Windows: map[string]Window{
				"seven_day": {Used: 0.10, ResetsAt: t0.Add(84 * time.Hour), SeenAt: t0, Source: ClaudeSource},
			},
		}
		res := CheckSnapshot(snap, pool, 0, t0)
		if res.Allowed {
			t.Fatal("expected refusal when five_hour is missing")
		}
		ref := res.Refusal()
		if !ref.Check.Missing || ref.Window != "five_hour" || ref.Gate != GateWindowReserve {
			t.Fatalf("refusal = %+v", ref)
		}
	})
}

func TestCheckHarnessFromSnapshotOnDisk(t *testing.T) {
	state := t.TempDir()
	cfg, err := ParseConfig(poolFixture(t, "claude.toml"), "claude.toml")
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(state, "claude", map[string]Window{
		"seven_day": {Used: 0.10, ResetsAt: t0.Add(84 * time.Hour), SeenAt: t0, Source: ClaudeSource},
		"five_hour": {Used: 0.20, ResetsAt: t0.Add(2 * time.Hour), SeenAt: t0, Source: ClaudeSource},
	}); err != nil {
		t.Fatal(err)
	}
	checks, err := CheckHarness(state, cfg, "claude", 0, t0)
	if err != nil || len(checks) != 1 || !checks[0].Allowed {
		t.Fatalf("CheckHarness = %+v, %v; want allowed", checks, err)
	}
	// Harness with no configured pool runs unpaced.
	checks, err = CheckHarness(state, cfg, "agy", 0, t0)
	if err != nil || len(checks) != 0 {
		t.Fatalf("CheckHarness agy = %+v, %v; want unpaced", checks, err)
	}
}
