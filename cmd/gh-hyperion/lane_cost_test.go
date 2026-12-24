package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

func copyCostFixtureState(t *testing.T, dstRoot string) {
	t.Helper()
	srcRoot := filepath.Join("..", "..", "testdata", "usage", "cost", "state")
	err := filepath.WalkDir(srcRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil || rel == "." {
			return err
		}
		target := filepath.Join(dstRoot, rel)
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
}

func TestClaimAndLaneDoneRecordSnapshotsAndCost(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	weeklyReset := now.Add(84 * time.Hour)
	shortReset := now.Add(2 * time.Hour)
	poolsBody, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "cost", "pools-default.toml"))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("records snapshots and cost with model size and outcome", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		e := newClaimEnv(t, strings.Replace(claimAdapter, `cleanup = "make clean"`, "", 1), "claim-items.json", writeOps)
		startWindows := map[string]quota.Window{
			"seven_day": {Used: 0.15, ResetsAt: weeklyReset, SeenAt: now.Add(-1 * time.Minute), Source: quota.ClaudeSource},
			"five_hour": {Used: 0.20, ResetsAt: shortReset, SeenAt: now.Add(-1 * time.Minute), Source: quota.ClaudeSource},
		}
		if err := quota.Write(e.jr.Root, "claude", startWindows); err != nil {
			t.Fatal(err)
		}

		info := claimed(t, e)
		if info.Size != "S" {
			t.Fatalf("info.Size = %q, want S", info.Size)
		}

		// Verify claim journal line carries size and usage snapshot.
		es, err := e.jr.Read("acme-widgets", info.Item)
		if err != nil || len(es) != 1 || es[0].Kind != lane.KindClaim {
			t.Fatalf("after claim: entries = %+v, err = %v", es, err)
		}
		if es[0].Fields["size"] != "S" {
			t.Errorf("claim size = %v, want S", es[0].Fields["size"])
		}
		claimSnap, ok := quota.SnapshotFromField(es[0].Fields["usage"])
		if !ok || claimSnap.Pool != "claude" || math.Abs(claimSnap.Windows["seven_day"].Used-0.15) > 1e-9 ||
			math.Abs(claimSnap.Windows["five_hour"].Used-0.20) > 1e-9 {
			t.Fatalf("claim usage snapshot = (%+v, %v)", claimSnap, ok)
		}

		// Simulate 2 CI attempts (2 pushes) and 1 wake during the lane.
		if _, err := e.jr.Append("acme-widgets", info.Item, lanerec.KindPush, map[string]any{"sha": "111aaa", "pr": 7}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.jr.Append("acme-widgets", info.Item, lanerec.KindWake, map[string]any{"failure_kind": "ci_failed", "n": 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.jr.Append("acme-widgets", info.Item, lanerec.KindPush, map[string]any{"sha": "222bbb", "pr": 7}); err != nil {
			t.Fatal(err)
		}

		// Update snapshot before lane done.
		doneAt := now.Add(30 * time.Minute)
		setClaimClock(t, doneAt)
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.19, ResetsAt: weeklyReset, SeenAt: doneAt, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.31, ResetsAt: shortReset, SeenAt: doneAt, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}

		e.s.On("Items", "claim-items-running.json")
		code, out, errb := hyp("lane", "done", "-C", e.root, "--json", info.Item)
		if code != 0 {
			t.Fatalf("lane done: code %d, stdout %q, stderr %q", code, out, errb)
		}
		var res doneResult
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("unmarshal doneResult: %v in %q", err, out)
		}
		if res.Cost == nil || math.Abs(res.Cost.Windows["seven_day"]-0.04) > 1e-9 || math.Abs(res.Cost.Windows["five_hour"]-0.11) > 1e-9 {
			t.Fatalf("doneResult.Cost = %+v", res.Cost)
		}

		// Verify close journal line carries end snapshot and measured cost with outcome.
		es, err = e.jr.Read("acme-widgets", info.Item)
		if err != nil {
			t.Fatal(err)
		}
		closeEntry := es[len(es)-1]
		if closeEntry.Kind != lane.KindClose {
			t.Fatalf("last entry kind = %q, want close", closeEntry.Kind)
		}
		closeSnap, ok := quota.SnapshotFromField(closeEntry.Fields["usage"])
		if !ok || closeSnap.Pool != "claude" || math.Abs(closeSnap.Windows["seven_day"].Used-0.19) > 1e-9 ||
			math.Abs(closeSnap.Windows["five_hour"].Used-0.31) > 1e-9 {
			t.Fatalf("close usage snapshot = (%+v, %v)", closeSnap, ok)
		}
		cost, ok := quota.LaneCostFromField(closeEntry.Fields["cost"])
		if !ok {
			t.Fatalf("close cost missing: %+v", closeEntry.Fields)
		}
		if cost.Pool != "claude" || cost.Harness != "claude" || cost.Model != "claude-sonnet-5-5" ||
			cost.ModelClass != "claude-sonnet" || cost.Size != "S" {
			t.Errorf("cost metadata = %+v", cost)
		}
		if math.Abs(cost.Windows["seven_day"]-0.04) > 1e-9 || math.Abs(cost.Windows["five_hour"]-0.11) > 1e-9 {
			t.Errorf("cost windows = %+v, want seven_day=0.04 five_hour=0.11", cost.Windows)
		}
		if cost.Outcome.CIAttempts != 2 || cost.Outcome.Wakes != 1 || cost.Outcome.Merged {
			t.Errorf("cost outcome = %+v, want {Merged:false CIAttempts:2 Wakes:1}", cost.Outcome)
		}
	})

	t.Run("merged pull request sets outcome.merged true", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		env := newClaimEnv(t, strings.Replace(claimAdapter, `cleanup = "make clean"`, "", 1), "claim-items.json", writeOps)
		gh := newFakeGitHub(t)
		gh.pr = "pr_merged.json"
		env.s.On("SetStatus", "set-status-done.json")
		if err := quota.Write(env.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: now.Add(-1 * time.Minute), Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: now.Add(-1 * time.Minute), Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		info := claimed(t, env)
		if _, err := lane.Git(t.Context(), info.Worktree, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-q", "--allow-empty", "-m", "feat: export"); err != nil {
			t.Fatal(err)
		}
		head, err := lane.Git(t.Context(), info.Worktree, "rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		gh.head = head
		if _, err := env.jr.Append("acme-widgets", info.Item, lanerec.KindPush, map[string]any{"sha": head, "branch": info.Branch, "pr": 7}); err != nil {
			t.Fatal(err)
		}

		doneAt := now.Add(20 * time.Minute)
		setClaimClock(t, doneAt)
		if err := quota.Write(env.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.13, ResetsAt: weeklyReset, SeenAt: doneAt, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.19, ResetsAt: shortReset, SeenAt: doneAt, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		env.s.On("Items", "claim-items-running.json")
		if code, _, errb := hyp("lane", "done", "-C", env.root, info.Item); code != 0 {
			t.Fatalf("merged lane done: code %d, stderr %q", code, errb)
		}
		es, err := env.jr.Read("acme-widgets", info.Item)
		if err != nil {
			t.Fatal(err)
		}
		cost, ok := quota.LaneCostFromField(es[len(es)-1].Fields["cost"])
		if !ok {
			t.Fatalf("close cost missing: %+v", es[len(es)-1].Fields)
		}
		if !cost.Outcome.Merged || cost.Outcome.CIAttempts != 1 || cost.Outcome.Wakes != 0 {
			t.Errorf("merged cost outcome = %+v, want {Merged:true CIAttempts:1 Wakes:0}", cost.Outcome)
		}
		if math.Abs(cost.Windows["seven_day"]-0.03) > 1e-9 || math.Abs(cost.Windows["five_hour"]-0.09) > 1e-9 {
			t.Errorf("merged cost windows = %+v, want seven_day=0.03 five_hour=0.09", cost.Windows)
		}
	})

	t.Run("window that reset during lane records no cost while non-reset window does", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		e := newClaimEnv(t, strings.Replace(claimAdapter, `cleanup = "make clean"`, "", 1), "claim-items.json", writeOps)
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.15, ResetsAt: weeklyReset, SeenAt: now.Add(-1 * time.Minute), Source: quota.ClaudeSource},
			"five_hour": {Used: 0.50, ResetsAt: now.Add(20 * time.Minute), SeenAt: now.Add(-1 * time.Minute), Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		info := claimed(t, e)

		// Advance past five_hour reset before lane done.
		doneAt := now.Add(40 * time.Minute)
		setClaimClock(t, doneAt)
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.18, ResetsAt: weeklyReset, SeenAt: doneAt, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.05, ResetsAt: now.Add(5*time.Hour + 20*time.Minute), SeenAt: doneAt, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}

		e.s.On("Items", "claim-items-running.json")
		if code, _, errb := hyp("lane", "done", "-C", e.root, info.Item); code != 0 {
			t.Fatalf("lane done: code %d, stderr %q", code, errb)
		}
		es, err := e.jr.Read("acme-widgets", info.Item)
		if err != nil {
			t.Fatal(err)
		}
		cost, ok := quota.LaneCostFromField(es[len(es)-1].Fields["cost"])
		if !ok {
			t.Fatalf("close cost missing: %+v", es[len(es)-1].Fields)
		}
		if math.Abs(cost.Windows["seven_day"]-0.03) > 1e-9 {
			t.Errorf("seven_day cost = %v, want 0.03", cost.Windows["seven_day"])
		}
		if _, hasFive := cost.Windows["five_hour"]; hasFive {
			t.Errorf("reset five_hour should have no cost, got %+v", cost.Windows)
		}
	})

	t.Run("polled agy lane refreshes snapshot at lane done and records cost", func(t *testing.T) {
		setClaimClock(t, now)
		multiPools, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "multi.toml"))
		if err != nil {
			t.Fatal(err)
		}
		writePoolsConfig(t, string(multiPools))
		withFakeAgyCLI(t)
		e := newClaimEnv(t, strings.Replace(agyClaimAdapter(), `cleanup = "make clean"`, "", 1), "claim-items.json", writeOps)
		t.Setenv("HYPERION_MODEL", "gemini-4-neon-high")

		// Seed initial agy reading seen 1m before claim (within 5m max_age so claim reads it).
		if err := quota.Write(e.jr.Root, "agy", map[string]quota.Window{
			"seven_day": {Used: 0.225, ResetsAt: time.Date(2026, 12, 20, 22, 0, 0, 0, time.UTC), SeenAt: now.Add(-1 * time.Minute), Source: quota.AgySource},
			"five_hour": {Used: 0.04, ResetsAt: time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC), SeenAt: now.Add(-1 * time.Minute), Source: quota.AgySource},
		}); err != nil {
			t.Fatal(err)
		}
		var info lane.Info
		if code, out, errb := claimAgy(e); code != 0 || json.Unmarshal([]byte(out), &info) != nil {
			t.Fatalf("claim: code %d, stderr %q", code, errb)
		}

		// Finish 2 minutes later (still within max_age=5m!): lane done must poll fake agy
		// (testdata/usage/agy/usage.json reports seven_day=0.275, five_hour=0.10 for Gemini).
		setClaimClock(t, now.Add(2*time.Minute))
		e.s.On("Items", "claim-items-running.json")
		if code, _, errb := hyp("lane", "done", "-C", e.root, info.Item); code != 0 {
			t.Fatalf("agy lane done: code %d, stderr %q", code, errb)
		}
		es, err := e.jr.Read("acme-widgets", info.Item)
		if err != nil {
			t.Fatal(err)
		}
		cost, ok := quota.LaneCostFromField(es[len(es)-1].Fields["cost"])
		if !ok {
			t.Fatalf("agy close cost missing: %+v", es[len(es)-1].Fields)
		}
		if cost.Pool != "agy" || cost.ModelClass != "gemini-neon" {
			t.Errorf("agy cost metadata = %+v", cost)
		}
		if math.Abs(cost.Windows["seven_day"]-0.05) > 1e-9 || math.Abs(cost.Windows["five_hour"]-0.06) > 1e-9 {
			t.Errorf("agy cost windows = %+v, want seven_day=0.05 five_hour=0.06", cost.Windows)
		}
	})
}

func TestClaimQuotaGatesUseFixtureJournalMedianAndFallbacks(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	// Halfway through 168h week (84h to reset): weekly pace = 0.70 * 0.50 = 0.35.
	// Short window limit = 1 - 0.20 = 0.80.
	// claim-items.json has 1 running board lane (PVTI_claim0104), so multiplier is (running+1) = 2.
	// PVTI_claim0102 has Size="S"; PVTI_claim0103 has Size="XS".
	weeklyReset := now.Add(84 * time.Hour)
	shortReset := now.Add(2 * time.Hour)
	fresh := now.Add(-1 * time.Minute)

	defaultPools, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "cost", "pools-default.toml"))
	if err != nil {
		t.Fatal(err)
	}
	hostPools, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "cost", "pools-host.toml"))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("median of 3+ finished lanes allows weekly where default 0.07 would refuse", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(defaultPools))
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		copyCostFixtureState(t, e.jr.Root)
		// S/claude-sonnet median: seven_day = 0.035 -> cost = 0.035 * 2 = 0.07.
		// At seven_day used = 0.26: 0.26 + 0.07 = 0.33 <= 0.35 (ALLOWS; default 0.07*2=0.14 -> 0.40 would REFUSE).
		// five_hour median = 0.10 -> cost = 0.20; 0.55 + 0.20 = 0.75 <= 0.80 (ALLOWS).
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.26, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.55, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		if code, _, errb := hyp("claim", "-C", e.root); code != 0 {
			t.Fatalf("claim with 0.035 median failed: code %d, stderr %q", code, errb)
		}
	})

	t.Run("median of 3+ finished lanes refuses short window where default 0.07 would allow", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(defaultPools))
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		copyCostFixtureState(t, e.jr.Root)
		// S/claude-sonnet five_hour median = 0.10 -> cost = 0.10 * 2 = 0.20.
		// At five_hour used = 0.62: 0.62 + 0.20 = 0.82 > 0.80 (REFUSES; default 0.07*2=0.14 -> 0.76 would ALLOW).
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.62, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errb := hyp("claim", "-C", e.root)
		if code != 1 || out != "" || !strings.Contains(errb, "20.0% cost") || !strings.Contains(errb, "window reserve") {
			t.Fatalf("claim = %d, out=%q, stderr=%q; want 20.0%% cost window reserve refusal", code, out, errb)
		}
		if w := e.writes(); len(w) != 0 {
			t.Errorf("refused claim wrote to GitHub: %v", w)
		}
	})

	t.Run("model class separates opus median from sonnet median", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(defaultPools))
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		copyCostFixtureState(t, e.jr.Root)
		// S/claude-opus seven_day median = 0.12 -> cost = 0.12 * 2 = 0.24.
		// At seven_day used = 0.15: 0.15 + 0.24 = 0.39 > 0.35 (REFUSES for opus; sonnet 0.035*2=0.07 -> 0.22 ALLOWS).
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.15, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errb := hyp("claim", "-C", e.root, "--model", "claude-opus-5-5")
		if code != 1 || out != "" || !strings.Contains(errb, "24.0% cost") || !strings.Contains(errb, "weekly pace") {
			t.Fatalf("opus claim = %d, out=%q, stderr=%q; want 24.0%% cost weekly pace refusal", code, out, errb)
		}
		if w := e.writes(); len(w) != 0 {
			t.Errorf("refused claim wrote to GitHub: %v", w)
		}
	})

	t.Run("fewer than 3 matching lanes falls back to host setting then 0.07", func(t *testing.T) {
		// PVTI_claim0103 has Size="XS", which has 0 finished lanes in the fixture.
		// With host per_lane=0.05 (cost = 0.10): used=0.24 -> 0.24 + 0.10 = 0.34 <= 0.35 (ALLOWS).
		setClaimClock(t, now)
		writePoolsConfig(t, string(hostPools))
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		copyCostFixtureState(t, e.jr.Root)
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.24, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		if code, _, errb := hyp("claim", "-C", e.root, "PVTI_claim0103"); code != 0 {
			t.Fatalf("XS claim with host per_lane=0.05 failed: code %d, stderr %q", code, errb)
		}

		// Without host per_lane: falls back to DefaultPerLane=0.07 (cost = 0.14):
		// used=0.24 -> 0.24 + 0.14 = 0.38 > 0.35 (REFUSES with 14.0% cost).
		setClaimClock(t, now)
		writePoolsConfig(t, string(defaultPools))
		e2 := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		copyCostFixtureState(t, e2.jr.Root)
		if err := quota.Write(e2.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.24, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errb := hyp("claim", "-C", e2.root, "PVTI_claim0103")
		if code != 1 || out != "" || !strings.Contains(errb, "14.0% cost") {
			t.Fatalf("XS claim with default 0.07 = %d, out=%q, stderr=%q; want 14.0%% cost refusal", code, out, errb)
		}
		if w := e2.writes(); len(w) != 0 {
			t.Errorf("refused claim wrote to GitHub: %v", w)
		}
	})

	t.Run("damaged journal refuses claim before GitHub writes", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(defaultPools))
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		copyCostFixtureState(t, e.jr.Root)
		if err := os.WriteFile(filepath.Join(e.jr.Root, "acme-widgets", "PVTI_broken.jsonl"), []byte("not-json\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errb := hyp("claim", "-C", e.root)
		if code != 1 || out != "" || !strings.Contains(errb, "not an entry") {
			t.Fatalf("damaged journal claim = %d, out=%q, stderr=%q; want journal refusal", code, out, errb)
		}
		if w := e.writes(); len(w) != 0 {
			t.Errorf("refused claim wrote to GitHub: %v", w)
		}
	})
}
