package usage

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func costFixture(t *testing.T, rel ...string) string {
	t.Helper()
	parts := append([]string{"..", "..", "testdata", "usage", "cost"}, rel...)
	return filepath.Join(parts...)
}

func TestModelClass(t *testing.T) {
	cases := map[string]string{
		"claude-opus-5-5":          "claude-opus",
		"claude-opus-4-6":          "claude-opus",
		"claude-opus-4-5-20251101": "claude-opus",
		"claude-sonnet-5-5":        "claude-sonnet",
		"claude-sonnet-5-5-high":   "claude-sonnet",
		"claude-sonnet-4-6-low":    "claude-sonnet",
		"claude-haiku-4-5":         "claude-haiku",
		"gemini-4-neon-high":       "gemini-neon",
		"gemini-4-neon-medium":     "gemini-neon",
		"gemini-4-carbon-high":     "gemini-carbon",
		"gemini-2.5-pro":           "gemini-pro",
		"gemini-2.5-flash":         "gemini-flash",
		"sonnet":                   "sonnet",
		"acme-fast-2-xhigh":        "acme-fast",
		"gpt-4o":                   "gpt-4o",
		"123":                      "123",
		"":                         "",
		"   ":                      "",
	}
	for in, want := range cases {
		if got := ModelClass(in); got != want {
			t.Errorf("ModelClass(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMeasureLaneCostAndWindowReset(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	weeklyReset := t0.Add(84 * time.Hour)
	shortReset := t0.Add(2 * time.Hour)
	outcome := LaneOutcome{Merged: true, CIAttempts: 2, Wakes: 1}

	t.Run("normal drop across both windows", func(t *testing.T) {
		start := Snapshot{
			Pool: "claude",
			Windows: map[string]Window{
				"seven_day": {Used: 0.215, ResetsAt: weeklyReset, SeenAt: t0, Source: ClaudeSource},
				"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: t0, Source: ClaudeSource},
			},
		}
		end := Snapshot{
			Pool: "claude",
			Windows: map[string]Window{
				// Minor 15s jitter in resets_at stays within the same active window.
				"seven_day": {Used: 0.275, ResetsAt: weeklyReset.Add(15 * time.Second), SeenAt: t0.Add(30 * time.Minute), Source: ClaudeSource},
				"five_hour": {Used: 0.24, ResetsAt: shortReset, SeenAt: t0.Add(30 * time.Minute), Source: ClaudeSource},
			},
		}
		got, ok := MeasureLaneCost(start, end, "claude", "claude-sonnet-5-5-high", "M", outcome)
		if !ok {
			t.Fatal("MeasureLaneCost returned ok=false")
		}
		if got.Pool != "claude" || got.Harness != "claude" || got.Model != "claude-sonnet-5-5-high" ||
			got.ModelClass != "claude-sonnet" || got.Size != "M" || got.Outcome != outcome {
			t.Fatalf("metadata = %+v", got)
		}
		if got.Windows["seven_day"] != 0.06 || got.Windows["five_hour"] != 0.14 {
			t.Errorf("windows = %+v, want seven_day=0.06 five_hour=0.14", got.Windows)
		}
	})

	t.Run("resetting short window records no cost while weekly still records", func(t *testing.T) {
		start := Snapshot{
			Pool: "claude",
			Windows: map[string]Window{
				"seven_day": {Used: 0.20, ResetsAt: weeklyReset, SeenAt: t0, Source: ClaudeSource},
				"five_hour": {Used: 0.45, ResetsAt: t0.Add(30 * time.Minute), SeenAt: t0, Source: ClaudeSource},
			},
		}
		end := Snapshot{
			Pool: "claude",
			Windows: map[string]Window{
				"seven_day": {Used: 0.25, ResetsAt: weeklyReset, SeenAt: t0.Add(45 * time.Minute), Source: ClaudeSource},
				"five_hour": {Used: 0.08, ResetsAt: t0.Add(5*time.Hour + 30*time.Minute), SeenAt: t0.Add(45 * time.Minute), Source: ClaudeSource},
			},
		}
		got, ok := MeasureLaneCost(start, end, "claude", "claude-sonnet-5-5", "S", outcome)
		if !ok {
			t.Fatal("MeasureLaneCost returned ok=false")
		}
		if _, hasShort := got.Windows["five_hour"]; hasShort {
			t.Errorf("reset five_hour should record no cost, got %+v", got.Windows)
		}
		if got.Windows["seven_day"] != 0.05 {
			t.Errorf("seven_day = %v, want 0.05", got.Windows["seven_day"])
		}
	})

	t.Run("reset with shifted resets_at records no cost even if used increased", func(t *testing.T) {
		start := Snapshot{
			Pool: "claude",
			Windows: map[string]Window{
				"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: t0, Source: ClaudeSource},
			},
		}
		end := Snapshot{
			Pool: "claude",
			Windows: map[string]Window{
				"five_hour": {Used: 0.20, ResetsAt: shortReset.Add(5 * time.Hour), SeenAt: t0.Add(30 * time.Minute), Source: ClaudeSource},
			},
		}
		got, ok := MeasureLaneCost(start, end, "claude", "claude-sonnet-5-5", "S", outcome)
		if !ok {
			t.Fatal("MeasureLaneCost returned ok=false")
		}
		if len(got.Windows) != 0 {
			t.Errorf("shifted resets_at should record no window cost, got %+v", got.Windows)
		}
	})

	t.Run("decreasing usage without reset shift records no cost", func(t *testing.T) {
		start := Snapshot{
			Pool: "claude",
			Windows: map[string]Window{
				"five_hour": {Used: 0.30, ResetsAt: shortReset, SeenAt: t0, Source: ClaudeSource},
			},
		}
		end := Snapshot{
			Pool: "claude",
			Windows: map[string]Window{
				"five_hour": {Used: 0.20, ResetsAt: shortReset, SeenAt: t0.Add(20 * time.Minute), Source: ClaudeSource},
			},
		}
		got, ok := MeasureLaneCost(start, end, "claude", "claude-sonnet-5-5", "S", outcome)
		if !ok || len(got.Windows) != 0 {
			t.Errorf("decreasing usage = (%+v, %v), want empty Windows", got, ok)
		}
	})

	t.Run("unchanged reading or mismatched pool", func(t *testing.T) {
		snap := Snapshot{
			Pool: "claude",
			Windows: map[string]Window{
				"seven_day": {Used: 0.20, ResetsAt: weeklyReset, SeenAt: t0, Source: ClaudeSource},
			},
		}
		got, ok := MeasureLaneCost(snap, snap, "claude", "claude-sonnet-5-5", "S", outcome)
		if !ok || len(got.Windows) != 0 {
			t.Errorf("unchanged snapshot = (%+v, %v), want empty Windows", got, ok)
		}
		other := snap
		other.Pool = "agy"
		if _, ok := MeasureLaneCost(snap, other, "claude", "claude-sonnet-5-5", "S", outcome); ok {
			t.Error("mismatched pools should return ok=false")
		}
	})
}

func TestLaneOutcomeFromJournal(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	entries := []journal.Entry{
		// Earlier closed run: must not count in the latest run.
		{Time: t0.Add(-3 * time.Hour), Kind: lanerec.KindClaim},
		{Time: t0.Add(-2 * time.Hour), Kind: lanerec.KindPush, Fields: map[string]any{"sha": "old1"}},
		{Time: t0.Add(-2 * time.Hour), Kind: lanerec.KindWake},
		{Time: t0.Add(-1 * time.Hour), Kind: lanerec.KindClose},
		// Latest run: 2 pushes + 1 deduped ci_seen + 1 new ci_seen = 3 CI attempts;
		// 1 wake + 1 review_wake = 2 wakes; parked/resumed ignored.
		{Time: t0, Kind: lanerec.KindClaim},
		{Time: t0.Add(10 * time.Minute), Kind: lanerec.KindPush, Fields: map[string]any{"sha": "sha1"}},
		{Time: t0.Add(12 * time.Minute), Kind: lanerec.KindCISeen, Fields: map[string]any{"sha": "sha1"}},
		{Time: t0.Add(15 * time.Minute), Kind: lanerec.KindWake, Fields: map[string]any{"failure_kind": "ci_failed"}},
		{Time: t0.Add(20 * time.Minute), Kind: lanerec.KindParked, Fields: map[string]any{"pool": "claude"}},
		{Time: t0.Add(25 * time.Minute), Kind: lanerec.KindResumed, Fields: map[string]any{"pool": "claude"}},
		{Time: t0.Add(30 * time.Minute), Kind: lanerec.KindPush, Fields: map[string]any{"sha": "sha2"}},
		{Time: t0.Add(40 * time.Minute), Kind: lanerec.KindReviewWake, Fields: map[string]any{"review_id": "r1"}},
		{Time: t0.Add(50 * time.Minute), Kind: lanerec.KindCISeen, Fields: map[string]any{"sha": "sha3"}},
	}
	got := LaneOutcomeFromJournal(entries, true)
	want := LaneOutcome{Merged: true, CIAttempts: 3, Wakes: 2}
	if got != want {
		t.Fatalf("LaneOutcomeFromJournal = %+v, want %+v", got, want)
	}
}

func TestPredictPerLaneFromFixtureJournal(t *testing.T) {
	stateRoot := costFixture(t, "state")

	hostCfgBytes, err := os.ReadFile(costFixture(t, "pools-host.toml"))
	if err != nil {
		t.Fatal(err)
	}
	hostCfg, err := ParseConfig(hostCfgBytes, "pools-host.toml")
	if err != nil {
		t.Fatal(err)
	}
	defaultCfgBytes, err := os.ReadFile(costFixture(t, "pools-default.toml"))
	if err != nil {
		t.Fatal(err)
	}
	defaultCfg, err := ParseConfig(defaultCfgBytes, "pools-default.toml")
	if err != nil {
		t.Fatal(err)
	}

	samples, err := ReadLaneCosts(stateRoot)
	if err != nil {
		t.Fatalf("ReadLaneCosts: %v", err)
	}
	// Fixture has 4 S/sonnet + 2 M/sonnet + 3 S/opus + 3 agy S/sonnet = 12 finished lanes
	// (forced close and open claim are excluded).
	if len(samples) != 12 {
		t.Fatalf("len(samples) = %d, want 12", len(samples))
	}

	// Verify PVTI_cost_s4 was derived cleanly from claim+close usage snapshots without a cost field.
	var foundS4 bool
	for _, s := range samples {
		if s.Item == "PVTI_cost_s4" {
			foundS4 = true
			if s.Cost.Windows["seven_day"] != 0.05 || s.Cost.Windows["five_hour"] != 0.10 ||
				!s.Cost.Outcome.Merged || s.Cost.Outcome.CIAttempts != 1 || s.Cost.Outcome.Wakes != 0 {
				t.Errorf("derived s4 cost = %+v", s.Cost)
			}
		}
	}
	if !foundS4 {
		t.Fatal("PVTI_cost_s4 sample not found")
	}

	hostPool := hostCfg.Pools["claude"]       // per_lane = 0.05
	defaultPool := defaultCfg.Pools["claude"] // per_lane = 0.07

	// S + claude-sonnet: 4 seven_day samples (0.02, 0.03, 0.04, 0.05 -> median 0.035),
	// 3 five_hour samples (0.08, 0.10, 0.14 -> median 0.10; s3 reset excluded).
	w, okW := PredictWindowCost(samples, hostPool, "seven_day", CostTarget{Size: "S", Model: "claude-sonnet-5-5"})
	s, okS := PredictWindowCost(samples, hostPool, "five_hour", CostTarget{Size: "S", Model: "claude-sonnet-5-5"})
	if !okW || math.Abs(w-0.035) > 1e-9 || !okS || math.Abs(s-0.10) > 1e-9 {
		t.Errorf("S/claude-sonnet = (weekly=%v %v, short=%v %v), want (0.035 true, 0.10 true)", w, okW, s, okS)
	}

	// S + claude-opus: separate model class (3 samples: weekly 0.12, short 0.25).
	w, okW = PredictWindowCost(samples, hostPool, "seven_day", CostTarget{Size: "S", Model: "claude-opus-5-5"})
	s, okS = PredictWindowCost(samples, hostPool, "five_hour", CostTarget{Size: "S", Model: "claude-opus-5-5"})
	if !okW || math.Abs(w-0.12) > 1e-9 || !okS || math.Abs(s-0.25) > 1e-9 {
		t.Errorf("S/claude-opus = (weekly=%v %v, short=%v %v), want (0.12 true, 0.25 true)", w, okW, s, okS)
	}

	// M + claude-sonnet: only 2 finished lanes (< MinCostSamples=3) -> falls back to host setting (0.05).
	w, okW = PredictWindowCost(samples, hostPool, "seven_day", CostTarget{Size: "M", Model: "claude-sonnet-5-5"})
	if okW || math.Abs(w-0.05) > 1e-9 {
		t.Errorf("M/claude-sonnet with host setting = (%v, %v), want (0.05, false)", w, okW)
	}

	// M + claude-sonnet without host setting -> falls back to DefaultPerLane (0.07).
	w, okW = PredictWindowCost(samples, defaultPool, "seven_day", CostTarget{Size: "M", Model: "claude-sonnet-5-5"})
	if okW || math.Abs(w-DefaultPerLane) > 1e-9 {
		t.Errorf("M/claude-sonnet without host setting = (%v, %v), want (%v, false)", w, okW, DefaultPerLane)
	}

	// Pool isolation: agy pool has its own S/claude-sonnet median (0.41 weekly, 0.46 short).
	agyPool := Pool{Name: "agy", Harness: "agy", WeeklyShare: 0.70, WindowReserve: 0.20}
	w, okW = PredictWindowCost(samples, agyPool, "seven_day", CostTarget{Size: "S", Model: "claude-sonnet-5-5-high"})
	if !okW || math.Abs(w-0.41) > 1e-9 {
		t.Errorf("agy S/claude-sonnet = (%v, %v), want (0.41, true)", w, okW)
	}
}

func TestPredictWindowCostUsesRollingLastLanes(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var samples []CostSample
	// 5 old expensive lanes (0.20), followed by MaxCostSamples (10) recent cheap lanes (0.03).
	for i := 0; i < 5; i++ {
		samples = append(samples, CostSample{
			Project:  "acme-widgets",
			Item:     fmt.Sprintf("PVTI_old_%02d", i),
			ClosedAt: t0.Add(time.Duration(i) * time.Hour),
			Cost:     LaneCost{Pool: "claude", Model: "claude-sonnet-5-5", Size: "M", Windows: map[string]float64{"seven_day": 0.20}},
		})
	}
	for i := 0; i < MaxCostSamples; i++ {
		samples = append(samples, CostSample{
			Project:  "acme-widgets",
			Item:     fmt.Sprintf("PVTI_new_%02d", i),
			ClosedAt: t0.Add(time.Duration(24+i) * time.Hour),
			Cost:     LaneCost{Pool: "claude", Model: "claude-sonnet-5-5", Size: "M", Windows: map[string]float64{"seven_day": 0.03}},
		})
	}
	pool := Pool{Name: "claude", Harness: "claude", WeeklyShare: 0.70, WindowReserve: 0.20}
	got, ok := PredictWindowCost(samples, pool, "seven_day", CostTarget{Size: "M", Model: "claude-sonnet-5-5"})
	if !ok || math.Abs(got-0.03) > 1e-9 {
		t.Errorf("rolling median = (%v, %v), want (0.03, true)", got, ok)
	}
}

func TestCheckPoolForUsesMedianThenHostSettingThenDefault(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	// Halfway through week (84h until reset): pace = 0.70 * 0.50 = 0.35.
	// Window reserve limit = 1 - 0.20 = 0.80.
	weeklyReset := now.Add(84 * time.Hour)
	shortReset := now.Add(2 * time.Hour)
	fresh := now.Add(-1 * time.Minute)

	stateRoot := copyDir(t, costFixture(t, "state"))
	hostPool := Pool{Name: "claude", Harness: "claude", WeeklyShare: 0.70, WindowReserve: 0.20, PerLane: 0.05}
	defaultPool := Pool{Name: "claude", Harness: "claude", WeeklyShare: 0.70, WindowReserve: 0.20}

	// Snapshot at 0.31 weekly used, 0.69 short used (running=0):
	// - S/claude-sonnet (median 0.035 weekly, 0.10 short):
	//     weekly: 0.31 + 0.035 = 0.345 <= 0.35 (ALLOWED; 0.07 or 0.05 would have refused!)
	//     short:  0.69 + 0.10  = 0.79  <= 0.80 (ALLOWED)
	// - With short used = 0.71:
	//     short:  0.71 + 0.10  = 0.81  >  0.80 (REFUSED; 0.07 would have allowed!)
	if err := Write(stateRoot, "claude", map[string]Window{
		"seven_day": {Used: 0.31, ResetsAt: weeklyReset, SeenAt: fresh, Source: ClaudeSource},
		"five_hour": {Used: 0.69, ResetsAt: shortReset, SeenAt: fresh, Source: ClaudeSource},
	}); err != nil {
		t.Fatal(err)
	}
	res := CheckPoolFor(stateRoot, defaultPool, 0, CostTarget{Size: "S", Model: "claude-sonnet-5-5"}, now)
	if !res.Allowed || math.Abs(res.Windows[0].PerLane-0.035) > 1e-9 || math.Abs(res.Windows[1].PerLane-0.10) > 1e-9 {
		t.Fatalf("S/sonnet check = %+v, want allowed with per_lane 0.035 / 0.10", res)
	}

	if err := Write(stateRoot, "claude", map[string]Window{
		"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: fresh, Source: ClaudeSource},
		"five_hour": {Used: 0.71, ResetsAt: shortReset, SeenAt: fresh, Source: ClaudeSource},
	}); err != nil {
		t.Fatal(err)
	}
	res = CheckPoolFor(stateRoot, defaultPool, 0, CostTarget{Size: "S", Model: "claude-sonnet-5-5"}, now)
	if res.Allowed || res.Refusal().Gate != GateWindowReserve {
		t.Fatalf("S/sonnet short check = %+v, want window reserve refusal from 0.10 median", res)
	}

	// M/claude-sonnet has only 2 samples (< 3): falls back to host setting 0.05 (allows at 0.295),
	// whereas without host setting it falls back to 0.07 (refuses at 0.295).
	if err := Write(stateRoot, "claude", map[string]Window{
		"seven_day": {Used: 0.295, ResetsAt: weeklyReset, SeenAt: fresh, Source: ClaudeSource},
		"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: ClaudeSource},
	}); err != nil {
		t.Fatal(err)
	}
	resHost := CheckPoolFor(stateRoot, hostPool, 0, CostTarget{Size: "M", Model: "claude-sonnet-5-5"}, now)
	if !resHost.Allowed || math.Abs(resHost.Windows[0].PerLane-0.05) > 1e-9 {
		t.Fatalf("M/sonnet host fallback = %+v, want allowed at 0.05", resHost)
	}
	resDef := CheckPoolFor(stateRoot, defaultPool, 0, CostTarget{Size: "M", Model: "claude-sonnet-5-5"}, now)
	if resDef.Allowed || math.Abs(resDef.Windows[0].PerLane-DefaultPerLane) > 1e-9 {
		t.Fatalf("M/sonnet default fallback = %+v, want refused at 0.07", resDef)
	}

	// Damaged journal fails closed.
	badState := copyDir(t, costFixture(t, "state"))
	if err := os.WriteFile(filepath.Join(badState, "acme-widgets", "PVTI_corrupt.jsonl"), []byte("{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resBad := CheckPoolFor(badState, defaultPool, 0, CostTarget{Size: "S", Model: "claude-sonnet-5-5"}, now)
	if resBad.Allowed || resBad.Err == nil || !strings.Contains(resBad.Reason, "unreadable usage journal") {
		t.Fatalf("damaged journal check = %+v, want fail-closed refusal", resBad)
	}
}

func TestPollHarnessSinceRefreshesWhenNotSeenAfterClaim(t *testing.T) {
	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	state := t.TempDir()
	cfg := Config{Pools: map[string]Pool{
		"testpoll": {Name: "testpoll", Harness: "testpoll", WeeklyShare: 0.70, WindowReserve: 0.20, MaxAge: 10 * time.Minute},
	}}
	calls := 0
	RegisterPoller("testpoll", func(_ context.Context, _ string, now time.Time) (map[string]Window, error) {
		calls++
		return map[string]Window{
			"seven_day": {Used: 0.30, ResetsAt: t0.Add(84 * time.Hour), SeenAt: now, Source: "test-poll"},
			"five_hour": {Used: 0.20, ResetsAt: t0.Add(2 * time.Hour), SeenAt: now, Source: "test-poll"},
		}, nil
	})
	t.Cleanup(func() { delete(pollers, "testpoll") })

	// Snapshot seen at t0 (within max_age at t0+2m), so since=t0 triggers a refresh.
	if err := Write(state, "testpoll", map[string]Window{
		"seven_day": {Used: 0.25, ResetsAt: t0.Add(84 * time.Hour), SeenAt: t0, Source: "test-poll"},
		"five_hour": {Used: 0.10, ResetsAt: t0.Add(2 * time.Hour), SeenAt: t0, Source: "test-poll"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := PollHarnessSince(context.Background(), state, cfg, "testpoll", "m", t0, t0.Add(2*time.Minute)); err != nil {
		t.Fatalf("PollHarnessSince: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	// Now seen at t0+2m > t0, so calling again with since=t0 at t0+3m skips polling.
	if err := PollHarnessSince(context.Background(), state, cfg, "testpoll", "m", t0, t0.Add(3*time.Minute)); err != nil {
		t.Fatalf("second PollHarnessSince: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls after fresh post-since snapshot = %d, want 1", calls)
	}
}

func copyDir(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil || rel == "." {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}
