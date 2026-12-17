package usage

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var countNow = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

func countFixture(t *testing.T, rel ...string) string {
	t.Helper()
	parts := append([]string{"..", "..", "testdata", "usage", "count"}, rel...)
	return filepath.Join(parts...)
}

func copyCountState(t *testing.T, replaceHarness ...string) string {
	t.Helper()
	srcRoot := countFixture(t, "state")
	dstRoot := t.TempDir()
	err := filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		dst := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o700)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if len(replaceHarness) == 2 {
			data = []byte(strings.ReplaceAll(string(data), `"harness":"`+replaceHarness[0]+`"`, `"harness":"`+replaceHarness[1]+`"`))
		}
		return os.WriteFile(dst, data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dstRoot
}

func withRegisteredSource(t *testing.T, s Source) {
	t.Helper()
	sourcesMu.Lock()
	saved := make([]Source, len(sources))
	copy(saved, sources)
	sourcesMu.Unlock()
	t.Cleanup(func() {
		sourcesMu.Lock()
		sources = saved
		sourcesMu.Unlock()
	})
	RegisterSource(s)
}

func assertNear(t *testing.T, label string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("%s = %.12f, want %.12f", label, got, want)
	}
}

func TestParseConfigCountBudgetsAndCorrections(t *testing.T) {
	b, err := os.ReadFile(countFixture(t, "pools.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseConfig(b, "pools.toml")
	if err != nil {
		t.Fatalf("ParseConfig pools.toml: %v", err)
	}
	p, ok := cfg.Pools["agy"]
	if !ok || !p.HasCountBudget() {
		t.Fatalf("pool = %+v, want agy with count budgets", p)
	}
	w7 := p.Windows["seven_day"]
	if w7.LaneHours != 10 || w7.Period != DefaultWeeklyPeriod || !w7.Reset.Equal(time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)) || !w7.UsedAt.IsZero() {
		t.Errorf("seven_day budget = %+v", w7)
	}
	w5 := p.Windows["five_hour"]
	if w5.LaneHours != 2 || w5.Period != DefaultShortPeriod || !w5.Reset.Equal(time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("five_hour budget = %+v", w5)
	}

	cb, err := os.ReadFile(countFixture(t, "pools-corrected.toml"))
	if err != nil {
		t.Fatal(err)
	}
	ccfg, err := ParseConfig(cb, "pools-corrected.toml")
	if err != nil {
		t.Fatalf("ParseConfig pools-corrected.toml: %v", err)
	}
	cw := ccfg.Pools["agy"].Windows["seven_day"]
	if cw.Used != 0.40 || !cw.UsedAt.Equal(time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)) {
		t.Errorf("corrected seven_day = %+v", cw)
	}
}

func TestParseConfigRejectsBadCountBudgets(t *testing.T) {
	base := "[pools.agy]\nharness = \"agy\"\nweekly_share = 0.7\nwindow_reserve = 0.2\n"
	cases := map[string]struct {
		extra string
		want  string
	}{
		"unknown window key": {
			extra: "[pools.agy.windows.seven_day]\nlane_hours = 10\nbogus = 1\n",
			want:  "unknown key",
		},
		"missing lane_hours": {
			extra: "[pools.agy.windows.seven_day]\nperiod = \"168h\"\n",
			want:  "lane_hours: required",
		},
		"zero lane_hours": {
			extra: "[pools.agy.windows.seven_day]\nlane_hours = 0\n",
			want:  "lane_hours",
		},
		"negative lane_hours": {
			extra: "[pools.agy.windows.seven_day]\nlane_hours = -2\n",
			want:  "lane_hours",
		},
		"bad window name": {
			extra: "[pools.agy.windows.\"Bad Window\"]\nlane_hours = 10\n",
			want:  "lowercase word",
		},
		"custom window without period": {
			extra: "[pools.agy.windows.daily]\nlane_hours = 4\n",
			want:  "period: required",
		},
		"bad period": {
			extra: "[pools.agy.windows.seven_day]\nlane_hours = 10\nperiod = \"0s\"\n",
			want:  "period",
		},
		"bad reset timestamp": {
			extra: "[pools.agy.windows.seven_day]\nlane_hours = 10\nreset = \"monday\"\n",
			want:  "RFC3339",
		},
		"used without used_at": {
			extra: "[pools.agy.windows.seven_day]\nlane_hours = 10\nused = 0.3\n",
			want:  "used_at: required",
		},
		"used_at without used": {
			extra: "[pools.agy.windows.seven_day]\nlane_hours = 10\nused_at = \"2026-12-17T08:00:00Z\"\n",
			want:  "used: required",
		},
		"used out of range": {
			extra: "[pools.agy.windows.seven_day]\nlane_hours = 10\nused = 1.5\nused_at = \"2026-12-17T08:00:00Z\"\n",
			want:  "used",
		},
		"bad used_at timestamp": {
			extra: "[pools.agy.windows.seven_day]\nlane_hours = 10\nused = 0.3\nused_at = \"today\"\n",
			want:  "RFC3339",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseConfig([]byte(base+tc.extra), "pools.toml"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("ParseConfig error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestCountFromFixtureJournal(t *testing.T) {
	b, err := os.ReadFile(countFixture(t, "pools.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseConfig(b, "pools.toml")
	if err != nil {
		t.Fatal(err)
	}
	pool := cfg.Pools["agy"]
	stateRoot := countFixture(t, "state")

	// Weekly window [2026-12-14T00:00Z, 2026-12-17T12:00Z]:
	//   PVTI_before_window: 1.0h (straddling boundary; earlier 3h outside window ignored)
	//   PVTI_review_wake:   1.5h (1.0h before review_requested + 0.5h after wake)
	//   PVTI_other_harness: 0.0h (claude, not agy)
	//   planner:            0.0h (non-lane entries)
	//   acme-tools/PVTI_parked_running: 1.5h (1.0h before parked + 0.5h since resumed, still running)
	// Total = 4.0 lane-hours / 10 = 0.40.
	//
	// Short window [2026-12-17T10:00Z, 2026-12-17T12:00Z]:
	//   acme-tools/PVTI_parked_running: 0.5h ([10:00, 10:30]) + 0.5h ([11:30, 12:00]) = 1.0h.
	// Total = 1.0 lane-hours / 2 = 0.50.
	got, err := Count(stateRoot, pool, countNow)
	if err != nil {
		t.Fatalf("Count: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("windows = %+v, want 2 windows", got)
	}

	w7 := got["seven_day"]
	assertNear(t, "seven_day.Used", w7.Used, 0.40)
	if w7.Source != CountSource || !w7.SeenAt.Equal(countNow) || !w7.ResetsAt.Equal(time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("seven_day = %+v", w7)
	}

	w5 := got["five_hour"]
	assertNear(t, "five_hour.Used", w5.Used, 0.50)
	if w5.Source != CountSource || !w5.SeenAt.Equal(countNow) || !w5.ResetsAt.Equal(time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("five_hour = %+v", w5)
	}

	// Verify other harness in the same fixture state counts its own lanes only.
	claudeHours, err := LaneHours(stateRoot, "claude", time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC), countNow)
	if err != nil {
		t.Fatalf("LaneHours claude: %v", err)
	}
	assertNear(t, "claude weekly lane-hours", claudeHours, 2.0)
}

func TestCountOperatorCorrectionAndExpiry(t *testing.T) {
	b, err := os.ReadFile(countFixture(t, "pools-corrected.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseConfig(b, "pools-corrected.toml")
	if err != nil {
		t.Fatal(err)
	}
	pool := cfg.Pools["agy"]
	stateRoot := countFixture(t, "state")

	// Operator reported used=0.40 at 2026-12-17T08:00Z; since 08:00Z, acme-tools ran 1.5h.
	// 0.40 + 1.5/10 = 0.55.
	got, err := Count(stateRoot, pool, countNow)
	if err != nil {
		t.Fatalf("Count corrected: %v", err)
	}
	assertNear(t, "corrected seven_day.Used", got["seven_day"].Used, 0.55)

	// Operator correction to 0 (e.g. provider reset early) clears earlier lane-hours in the window.
	poolZero := pool
	poolZero.Windows = map[string]WindowBudget{
		"seven_day": {
			LaneHours: 10,
			Reset:     time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC),
			Used:      0,
			UsedAt:    time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC),
		},
	}
	gotZero, err := Count(stateRoot, poolZero, countNow)
	if err != nil {
		t.Fatalf("Count zero correction: %v", err)
	}
	// Only [10:00, 12:00] counts (1.0h -> 0.10), not earlier 3.0h.
	assertNear(t, "zero-corrected seven_day.Used", gotZero["seven_day"].Used, 0.10)

	// After the window resets on 2026-12-21T00:00Z, the old correction expires.
	// Note PVTI_parked_running is still open, so from 2026-12-21T00:00Z to 01:00Z it runs 1.0h -> 0.10.
	nextWeek := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)
	gotNext, err := Count(stateRoot, pool, nextWeek)
	if err != nil {
		t.Fatalf("Count next week: %v", err)
	}
	assertNear(t, "post-reset seven_day.Used", gotNext["seven_day"].Used, 0.10)
	if !gotNext["seven_day"].ResetsAt.Equal(time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("post-reset ResetsAt = %v", gotNext["seven_day"].ResetsAt)
	}
}

func TestCountClampsAtFullWindowAndHandlesMissingStateDir(t *testing.T) {
	// Missing state directory counts as 0 used (not an error).
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	pool := Pool{
		Name:          "acme",
		Harness:       "acme",
		WeeklyShare:   0.70,
		WindowReserve: 0.20,
		Windows: map[string]WindowBudget{
			"seven_day": {LaneHours: 10, Reset: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)},
			"five_hour": {LaneHours: 2, Reset: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)},
		},
	}
	got, err := Count(missing, pool, countNow)
	if err != nil {
		t.Fatalf("Count missing state dir: %v", err)
	}
	if got["seven_day"].Used != 0 || got["five_hour"].Used != 0 {
		t.Errorf("missing state dir windows = %+v, want 0 used", got)
	}

	// Over-budget lane-hours clamp at 1.0.
	pool.Harness = "agy"
	pool.Windows["seven_day"] = WindowBudget{LaneHours: 2, Reset: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)}
	got, err = Count(countFixture(t, "state"), pool, countNow)
	if err != nil {
		t.Fatalf("Count over budget: %v", err)
	}
	if got["seven_day"].Used != 1 {
		t.Errorf("over-budget seven_day.Used = %v, want 1", got["seven_day"].Used)
	}
}

func TestCountDamagedJournalFailsClosed(t *testing.T) {
	stateRoot := copyCountState(t, "agy", "acme")
	bad := filepath.Join(stateRoot, "acme-widgets", "PVTI_bad.jsonl")
	if err := os.WriteFile(bad, []byte("not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pool := Pool{
		Name:          "acme",
		Harness:       "acme",
		WeeklyShare:   0.70,
		WindowReserve: 0.20,
		Windows: map[string]WindowBudget{
			"seven_day": {LaneHours: 10, Reset: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)},
			"five_hour": {LaneHours: 2, Reset: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)},
		},
	}
	if _, err := Count(stateRoot, pool, countNow); err == nil {
		t.Fatal("Count on damaged journal = nil, want error")
	}
	res := CheckPool(stateRoot, pool, 0, countNow)
	if res.Allowed {
		t.Fatal("CheckPool allowed claim on damaged journal")
	}
}

func TestCountLifecycleEdgeCases(t *testing.T) {
	stateRoot := t.TempDir()
	projDir := filepath.Join(stateRoot, "acme-widgets")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Item 1: claim_aborted immediately, then needs_you -> wake -> close, plus an entry after now.
	lines1 := strings.Join([]string{
		`{"time":"2026-12-17T08:00:00Z","kind":"claim","fields":{"harness":"acme"}}`,
		`{"time":"2026-12-17T08:00:00Z","kind":"claim_aborted","fields":{"reason":"failed"}}`,
		`{"time":"2026-12-17T09:00:00Z","kind":"claim","fields":{"harness":"acme"}}`,
		`{"time":"2026-12-17T09:30:00Z","kind":"needs_you","fields":{"reason":"stuck"}}`,
		`{"time":"2026-12-17T10:30:00Z","kind":"wake","fields":{"reason":"retry"}}`,
		`{"time":"2026-12-17T11:30:00Z","kind":"close","fields":{"forced":false}}`,
		`{"time":"2026-12-17T13:00:00Z","kind":"claim","fields":{"harness":"acme"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "PVTI_1.jsonl"), []byte(lines1), 0o600); err != nil {
		t.Fatal(err)
	}
	// Item 2: claim without harness field (ignored) and stray wake after close (ignored).
	lines2 := strings.Join([]string{
		`{"time":"2026-12-17T08:00:00Z","kind":"claim","fields":{"lane":"1"}}`,
		`{"time":"2026-12-17T09:00:00Z","kind":"close","fields":{"forced":false}}`,
		`{"time":"2026-12-17T10:00:00Z","kind":"wake","fields":{"reason":"stray"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "PVTI_2.jsonl"), []byte(lines2), 0o600); err != nil {
		t.Fatal(err)
	}

	// At 12:00: Item 1 ran [09:00, 09:30] (0.5h) + [10:30, 11:30] (1.0h) = 1.5h; 13:00 claim is in the future.
	hrs, err := LaneHours(stateRoot, "acme", time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), countNow)
	if err != nil {
		t.Fatalf("LaneHours: %v", err)
	}
	assertNear(t, "lane-hours at 12:00", hrs, 1.5)

	// Evaluated earlier at 11:00: [09:00, 09:30] (0.5h) + [10:30, 11:00] (0.5h) = 1.0h.
	earlier := time.Date(2026, 12, 17, 11, 0, 0, 0, time.UTC)
	hrsEarlier, err := LaneHours(stateRoot, "acme", time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), earlier)
	if err != nil {
		t.Fatalf("LaneHours earlier: %v", err)
	}
	assertNear(t, "lane-hours at 11:00", hrsEarlier, 1.0)
}

func TestRecordCountAndCheckPoolGateClaims(t *testing.T) {
	stateRoot := copyCountState(t, "agy", "acme")
	pool := Pool{
		Name:          "acme",
		Harness:       "acme",
		WeeklyShare:   0.70, // at elapsed=0.5 -> pace 0.35
		WindowReserve: 0.20, // limit 0.80
		PerLane:       0.07,
		Windows: map[string]WindowBudget{
			"seven_day": {LaneHours: 20, Reset: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)}, // 4h/20h = 0.20
			"five_hour": {LaneHours: 2, Reset: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)}, // 1h/2h = 0.50
		},
	}

	// 0.20 + 0.07 = 0.27 <= 0.35 (weekly open), 0.50 + 0.07 = 0.57 <= 0.80 (short open).
	res := CheckPool(stateRoot, pool, 0, countNow)
	if !res.Allowed {
		t.Fatalf("CheckPool allowed = false (%s), want true", res.Reason)
	}
	// Verify snapshot was written on disk with source = count.
	snap, err := Read(stateRoot, "acme")
	if err != nil {
		t.Fatalf("Read snapshot after CheckPool: %v", err)
	}
	if snap.Windows["seven_day"].Source != CountSource || snap.Windows["five_hour"].Source != CountSource {
		t.Fatalf("snapshot sources = %+v, want %q", snap.Windows, CountSource)
	}
	assertNear(t, "snapshot seven_day.Used", snap.Windows["seven_day"].Used, 0.20)
	assertNear(t, "snapshot five_hour.Used", snap.Windows["five_hour"].Used, 0.50)

	// Tightening short window budget to 1.25 lane-hours -> 1h/1.25h = 0.80, 0.80 + 0.07 > 0.80 -> window reserve refuses.
	cfgShort := Config{Pools: map[string]Pool{"acme": {
		Name:          "acme",
		Harness:       "acme",
		WeeklyShare:   0.70,
		WindowReserve: 0.20,
		PerLane:       0.07,
		Windows: map[string]WindowBudget{
			"seven_day": {LaneHours: 20, Reset: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)},
			"five_hour": {LaneHours: 1.25, Reset: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)},
		},
	}}}
	checks, err := CheckHarness(stateRoot, cfgShort, "acme", 0, countNow)
	if err == nil || len(checks) != 1 || checks[0].Allowed {
		t.Fatalf("CheckHarness short reserve = %+v, %v; want refusal", checks, err)
	}
	var shortRef *RefusalError
	if !errors.As(err, &shortRef) || shortRef.Window != "five_hour" || shortRef.Gate != GateWindowReserve {
		t.Fatalf("refusal = %v, want window reserve refusal", err)
	}

	// Tightening weekly budget to 10 lane-hours -> 4h/10h = 0.40, 0.40 + 0.07 > 0.35 -> weekly pace refuses.
	pool.Windows["seven_day"] = WindowBudget{LaneHours: 10, Reset: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)}
	res = CheckPool(stateRoot, pool, 0, countNow)
	if res.Allowed {
		t.Fatal("expected weekly pace refusal after tightening budget")
	}
	ref := res.Refusal()
	if ref == nil || ref.Pool != "acme" || ref.Window != "seven_day" || ref.Gate != GateWeeklyPace {
		t.Fatalf("refusal = %+v, want weekly pace refusal", ref)
	}
}

func TestPushOrPollSourceReplacesCount(t *testing.T) {
	t.Run("push or poll reading written to snapshot replaces count and is never overwritten by count", func(t *testing.T) {
		stateRoot := copyCountState(t, "agy", "acme")
		pool := Pool{
			Name:          "acme",
			Harness:       "acme",
			WeeklyShare:   0.70,
			WindowReserve: 0.20,
			Windows: map[string]WindowBudget{
				"seven_day": {LaneHours: 20, Reset: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)},
				"five_hour": {LaneHours: 2, Reset: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)},
			},
		}

		// Start with count filling the snapshot (seven_day = 0.20, five_hour = 0.50).
		snap, err := RecordCount(stateRoot, pool, countNow)
		if err != nil {
			t.Fatalf("initial RecordCount: %v", err)
		}
		if snap.Windows["seven_day"].Source != CountSource || snap.Windows["five_hour"].Source != CountSource {
			t.Fatalf("initial snapshot = %+v, want count", snap)
		}

		// Now a poll source reports real quota readings -> replaces count.
		pollSource := "acme-usage"
		pollSeen := countNow.Add(-2 * time.Minute)
		err = Write(stateRoot, "acme", map[string]Window{
			"seven_day": {Used: 0.31, ResetsAt: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC), SeenAt: pollSeen, Source: pollSource},
			"five_hour": {Used: 0.62, ResetsAt: time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC), SeenAt: pollSeen, Source: pollSource},
		})
		if err != nil {
			t.Fatalf("Write poll reading: %v", err)
		}

		// Subsequent RecordCount and Write(CountSource) must not overwrite the poll reading.
		snap, err = RecordCount(stateRoot, pool, countNow)
		if err != nil {
			t.Fatalf("RecordCount after poll: %v", err)
		}
		if snap.Windows["seven_day"].Source != pollSource || snap.Windows["seven_day"].Used != 0.31 {
			t.Errorf("seven_day overwritten = %+v, want poll 0.31", snap.Windows["seven_day"])
		}
		if snap.Windows["five_hour"].Source != pollSource || snap.Windows["five_hour"].Used != 0.62 {
			t.Errorf("five_hour overwritten = %+v, want poll 0.62", snap.Windows["five_hour"])
		}

		if err := Write(stateRoot, "acme", map[string]Window{
			"seven_day": {Used: 0.01, ResetsAt: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC), SeenAt: countNow, Source: CountSource},
		}); err != nil {
			t.Fatalf("Write count over poll: %v", err)
		}
		after, err := Read(stateRoot, "acme")
		if err != nil {
			t.Fatal(err)
		}
		if after.Windows["seven_day"].Source != pollSource || after.Windows["seven_day"].Used != 0.31 {
			t.Errorf("Write(count) clobbered poll reading: %+v", after.Windows["seven_day"])
		}

		// Even when the poll reading becomes stale, count does not replace it (fails closed).
		staleTime := pollSeen.Add(DefaultMaxAge + time.Minute)
		res := CheckPool(stateRoot, pool, 0, staleTime)
		if res.Allowed || !res.Windows[0].Stale {
			t.Fatalf("expected stale refusal from poll reading, got %+v", res)
		}
	})

	t.Run("registered push source replaces count for its harness", func(t *testing.T) {
		// Claude has ClaudeSource (SourcePush) registered. Even with count budgets on the
		// pool, a missing snapshot refuses instead of falling back to count.
		if src, ok := LiveSourceFor("claude"); !ok || src.Name != ClaudeSource || src.Kind != SourcePush {
			t.Fatalf("LiveSourceFor(claude) = %+v, %v; want push source %q", src, ok, ClaudeSource)
		}
		stateRoot := copyCountState(t)
		pool := Pool{
			Name:          "claude",
			Harness:       "claude",
			WeeklyShare:   0.70,
			WindowReserve: 0.20,
			Windows: map[string]WindowBudget{
				"seven_day": {LaneHours: 20, Reset: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)},
				"five_hour": {LaneHours: 5, Reset: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)},
			},
		}
		res := CheckPool(stateRoot, pool, 0, countNow)
		if res.Allowed {
			t.Fatal("expected missing snapshot refusal for claude (registered push source)")
		}
		if ref := res.Refusal(); ref == nil || !errors.Is(ref, fs.ErrNotExist) {
			t.Fatalf("refusal = %+v, want ErrNotExist", ref)
		}
	})

	t.Run("registering a poll source replaces count for that harness", func(t *testing.T) {
		stateRoot := copyCountState(t, "agy", "acme")
		pool := Pool{
			Name:          "acme",
			Harness:       "acme",
			WeeklyShare:   0.70,
			WindowReserve: 0.20,
			Windows: map[string]WindowBudget{
				"seven_day": {LaneHours: 20, Reset: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)},
				"five_hour": {LaneHours: 2, Reset: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)},
			},
		}

		// Before a poll source is registered, CheckPool uses count and allows the claim.
		if res := CheckPool(stateRoot, pool, 0, countNow); !res.Allowed {
			t.Fatalf("before poll registration: CheckPool refused: %s", res.Reason)
		}

		// Register a poll source for acme; on a fresh state dir with no poll reading yet,
		// count no longer stands in.
		withRegisteredSource(t, Source{Name: "acme-poll", Harness: "acme", Kind: SourcePoll})
		freshState := copyCountState(t, "agy", "acme")
		res := CheckPool(freshState, pool, 0, countNow)
		if res.Allowed {
			t.Fatal("after poll registration: expected refusal when no poll snapshot exists")
		}
		if ref := res.Refusal(); ref == nil || !errors.Is(ref, fs.ErrNotExist) {
			t.Fatalf("refusal = %+v, want ErrNotExist", ref)
		}

		// Once the poll source writes its reading, CheckPool uses it.
		err := Write(freshState, "acme", map[string]Window{
			"seven_day": {Used: 0.15, ResetsAt: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC), SeenAt: countNow, Source: "acme-poll"},
			"five_hour": {Used: 0.10, ResetsAt: time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC), SeenAt: countNow, Source: "acme-poll"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if res := CheckPool(freshState, pool, 0, countNow); !res.Allowed {
			t.Fatalf("with poll reading: CheckPool refused: %s", res.Reason)
		}
	})

	t.Run("corrupt snapshot is not silently overwritten by count", func(t *testing.T) {
		stateRoot := copyCountState(t, "agy", "acme")
		if err := os.WriteFile(filepath.Join(stateRoot, "usage-acme.json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		pool := Pool{
			Name:          "acme",
			Harness:       "acme",
			WeeklyShare:   0.70,
			WindowReserve: 0.20,
			Windows: map[string]WindowBudget{
				"seven_day": {LaneHours: 20, Reset: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)},
				"five_hour": {LaneHours: 2, Reset: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)},
			},
		}
		res := CheckPool(stateRoot, pool, 0, countNow)
		if res.Allowed || !strings.Contains(res.Reason, "unreadable usage snapshot") {
			t.Fatalf("expected unreadable snapshot refusal, got %+v", res)
		}
	})
}

func TestWindowBoundsPastAndFutureAnchors(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	wantStart := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	wantReset := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)

	anchors := []time.Time{
		DefaultWindowReset, // years in the past
		wantStart,          // start of current week
		wantReset,          // end of current week
		time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC),                                           // next week
		time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC),                                           // exact Monday
		time.Date(2026, 12, 21, 0, 0, 0, 0, time.FixedZone("UTC+7", 7*3600)).Add(7 * time.Hour), // same instant as wantReset in another zone
	}
	for _, anchor := range anchors {
		gotStart, gotReset := windowBounds(anchor, now, DefaultWeeklyPeriod)
		if !gotStart.Equal(wantStart) || !gotReset.Equal(wantReset) {
			t.Errorf("windowBounds(anchor=%v) = [%v, %v), want [%v, %v)", anchor, gotStart, gotReset, wantStart, wantReset)
		}
	}

	// Exact boundary: now == anchor starts the new window.
	gotStart, gotReset := windowBounds(wantStart, wantStart, DefaultWeeklyPeriod)
	if !gotStart.Equal(wantStart) || !gotReset.Equal(wantReset) {
		t.Errorf("exact boundary = [%v, %v), want [%v, %v)", gotStart, gotReset, wantStart, wantReset)
	}
}

func TestRegisteredSourcesAndCustomWindowNames(t *testing.T) {
	seen := map[string]Source{}
	for _, s := range Sources() {
		seen[s.Name] = s
	}
	if s, ok := seen[ClaudeSource]; !ok || s.Harness != "claude" || s.Kind != SourcePush {
		t.Errorf("ClaudeSource registration = %+v, %v", s, ok)
	}
	if s, ok := seen[CountSource]; !ok || s.Kind != SourceCount {
		t.Errorf("CountSource registration = %+v, %v", s, ok)
	}

	custom := `
[pools.agy]
harness = "agy"
weekly_share = 0.70
window_reserve = 0.20
weekly_window = "weekly"
short_window = "rolling"
weekly_period = "72h"

[pools.agy.windows.weekly]
lane_hours = 6

[pools.agy.windows.rolling]
lane_hours = 2
`
	cfg, err := ParseConfig([]byte(custom), "custom-count.toml")
	if err != nil {
		t.Fatalf("ParseConfig custom window names: %v", err)
	}
	p := cfg.Pools["agy"]
	if p.Windows["weekly"].Period != 72*time.Hour {
		t.Errorf("weekly period = %v, want 72h", p.Windows["weekly"].Period)
	}
	if p.Windows["rolling"].Period != DefaultShortPeriod {
		t.Errorf("rolling period = %v, want %v", p.Windows["rolling"].Period, DefaultShortPeriod)
	}
}
