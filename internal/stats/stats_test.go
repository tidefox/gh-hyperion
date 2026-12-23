package stats

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

type fakeDoer struct {
	fn func(ctx context.Context, query string, vars map[string]any, out any) error
}

func (f fakeDoer) GraphQL(ctx context.Context, query string, vars map[string]any, out any) error {
	return f.fn(ctx, query, vars, out)
}

func fixtureDoer(t *testing.T) Doer {
	t.Helper()
	return fakeDoer{fn: func(_ context.Context, query string, vars map[string]any, out any) error {
		if strings.Contains(query, "mutation") {
			t.Fatalf("unexpected mutation query: %s", query)
		}
		file := "prs_page1.json"
		if after, _ := vars["after"].(string); after == "cursor-1" {
			file = "prs_page2.json"
		}
		raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "stats", file))
		if err != nil {
			return err
		}
		var env struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			return err
		}
		return json.Unmarshal(env.Data, out)
	}}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		spec string
		want time.Time
	}{
		{"", time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)},
		{"7d", time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)},
		{"2w", time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)},
		{"24h", time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)},
		{"2026-12-14", time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)},
		{"2026-12-15T06:00:00Z", time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)},
	}
	for _, tc := range tests {
		got, err := ParseSince(tc.spec, now)
		if err != nil {
			t.Errorf("ParseSince(%q): unexpected error: %v", tc.spec, err)
			continue
		}
		if !got.Equal(tc.want) {
			t.Errorf("ParseSince(%q) = %s, want %s", tc.spec, got, tc.want)
		}
	}

	for _, bad := range []string{"0d", "-3d", "0w", "-1h", "2026-12-20", "2026-12-18T00:00:00Z", "yesterday"} {
		if _, err := ParseSince(bad, now); err == nil {
			t.Errorf("ParseSince(%q): expected error, got nil", bad)
		}
	}
}

func TestCollectFromFixtures(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	since := now.Add(-7 * 24 * time.Hour)
	root := filepath.Join("..", "..", "testdata", "stats")

	rep, err := Collect(context.Background(), fixtureDoer(t), "acme", "widgets", Options{
		Project:   "acme-widgets",
		Repo:      "acme/widgets",
		StateRoot: filepath.Join(root, "state"),
		ConfigDir: filepath.Join(root, "config"),
		Since:     since,
		Until:     now,
	})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	// Merged changes: #100..#105 = 6 total (4 factory: #100,#101,#102,#103; 2 operator: #104 lane, #105 direct).
	// #99 is before since; #106 is open.
	if rep.Merged.Total != 6 || rep.Merged.Factory != 4 || rep.Merged.Operator != 2 ||
		rep.Merged.OperatorLane != 1 || rep.Merged.OperatorDirect != 1 {
		t.Fatalf("merged = %+v", rep.Merged)
	}

	// Quota window starts 2026-12-14T00:00Z (resets 2026-12-21T00:00Z - 168h).
	// PR #100 merged Dec 12 is outside the current quota week; #101..#105 (5 total, 3 factory) are inside.
	if rep.Merged.InQuotaWindow != 5 || rep.Merged.FactoryInQuotaWin != 3 {
		t.Fatalf("in quota window = (%d, %d), want (5, 3)", rep.Merged.InQuotaWindow, rep.Merged.FactoryInQuotaWin)
	}
	if rep.Merged.PerQuotaWeek == nil || math.Abs(*rep.Merged.PerQuotaWeek-10.0) > 1e-6 {
		t.Fatalf("per_quota_week = %v, want 10.0", rep.Merged.PerQuotaWeek)
	}
	// 4 factory lanes in window * 0.07 = 0.28 factory quota used -> 3 / 0.28 = 10.714285...
	if rep.Merged.FactoryPerQuotaWeek == nil || math.Abs(*rep.Merged.FactoryPerQuotaWeek-(3.0/0.28)) > 1e-6 {
		t.Fatalf("factory_per_quota_week = %v, want %.6f", rep.Merged.FactoryPerQuotaWeek, 3.0/0.28)
	}

	// Operator vs factory share.
	if math.Abs(rep.Share.Changes.FactoryPct-66.666667) > 0.01 || math.Abs(rep.Share.Changes.OperatorPct-33.333333) > 0.01 {
		t.Fatalf("change share = %+v", rep.Share.Changes)
	}
	if !rep.Share.Quota.Available || !rep.Share.Quota.AccountWide {
		t.Fatalf("quota share availability = %+v", rep.Share.Quota)
	}
	if math.Abs(*rep.Share.Quota.FactoryUsed-0.28) > 1e-6 || math.Abs(*rep.Share.Quota.OperatorUsed-0.22) > 1e-6 {
		t.Fatalf("quota share used = %+v, want factory=0.28 operator=0.22", rep.Share.Quota)
	}
	if math.Abs(*rep.Share.Quota.FactoryPct-56.0) > 1e-6 || math.Abs(*rep.Share.Quota.OperatorPct-44.0) > 1e-6 {
		t.Fatalf("quota share pct = %+v, want 56/44", rep.Share.Quota)
	}
	if rep.Share.Quota.TargetFactory == nil || math.Abs(*rep.Share.Quota.TargetFactory-50.0) > 1e-6 {
		t.Fatalf("target factory = %v, want 50", rep.Share.Quota.TargetFactory)
	}
	// Lane hours: factory = 1.25 + 3.0 + 2.5 + 2.0 = 8.75h; operator = 2.0h; total = 10.75h.
	if math.Abs(rep.Share.LaneHours.FactoryHours-8.75) > 1e-6 || math.Abs(rep.Share.LaneHours.OperatorHours-2.0) > 1e-6 {
		t.Fatalf("lane hours = %+v, want factory=8.75 operator=2.0", rep.Share.LaneHours)
	}

	// First-push green rate: 4 evaluated (#101 green, #102 green despite later rework, #103 not green, #104 green); #106 pending.
	if rep.FirstPush.Evaluated != 4 || rep.FirstPush.Green != 3 || rep.FirstPush.NotGreen != 1 || rep.FirstPush.Pending != 1 {
		t.Fatalf("first_push = %+v", rep.FirstPush)
	}
	if rep.FirstPush.RatePct == nil || math.Abs(*rep.FirstPush.RatePct-75.0) > 1e-6 {
		t.Fatalf("first_push.rate_pct = %v, want 75.0", rep.FirstPush.RatePct)
	}
	if rep.FirstPush.FactoryEvaluated != 3 || rep.FirstPush.FactoryGreen != 2 || rep.FirstPush.OperatorEvaluated != 1 || rep.FirstPush.OperatorGreen != 1 {
		t.Fatalf("first_push split = %+v", rep.FirstPush)
	}

	// Rework requests: PRR_rev100 (factory), PRR_rev102 (factory, deduped with review_wake), PRR_rev105 (operator).
	// Bot review PRR_bot103 is ignored.
	if rep.Rework.Requests != 3 || rep.Rework.FactoryRequests != 2 || rep.Rework.OperatorRequests != 1 ||
		rep.Rework.PRsWithRework != 3 || rep.Rework.ReviewWakes != 1 {
		t.Fatalf("rework = %+v", rep.Rework)
	}
	if rep.Rework.PerMergedPR == nil || math.Abs(*rep.Rework.PerMergedPR-0.5) > 1e-6 {
		t.Fatalf("rework.per_merged_pr = %v, want 0.5", rep.Rework.PerMergedPR)
	}
	if rep.Rework.ByAuthor["dana"] != 2 || rep.Rework.ByAuthor["sam"] != 1 {
		t.Fatalf("rework.by_author = %v, want dana=2 sam=1", rep.Rework.ByAuthor)
	}

	// Wakes & friction.
	if rep.Wakes.Total != 1 || rep.Wakes.ByKind["ci_failed"] != 1 || rep.Wakes.VerifyFailed != 1 || rep.Wakes.PrePRFailed != 1 {
		t.Fatalf("wakes = %+v", rep.Wakes)
	}

	// Format smoke check: plain text with every section and no ANSI escapes.
	var buf bytes.Buffer
	if err := Format(&buf, rep); err != nil {
		t.Fatalf("Format: %v", err)
	}
	txt := buf.String()
	if strings.Contains(txt, "\x1b[") {
		t.Errorf("Format output contains ANSI escape codes:\n%s", txt)
	}
	for _, want := range []string{
		"Stats: acme-widgets (acme/widgets;",
		"Merged changes: 6 total (4 factory, 2 operator: 1 lane, 1 direct;",
		"Per week of quota: 10.0 merged/quota-week",
		"Operator vs factory share:",
		"Weekly quota:   operator 22.0% (44.0% of used) vs factory 28.0% (56.0% of used)",
		"Quota pools:",
		"First-push green rate: 75.0% (3/4;",
		"Rework requests: 3 across 3 PRs (2 factory, 1 operator; 0.50/merged PR; 1 review wakes)",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("Format output missing %q:\n%s", want, txt)
		}
	}
}

func TestUnpacedHostAndCountBudgetPool(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	since := now.Add(-7 * 24 * time.Hour)

	// 1. Unpaced host: empty state and config dirs -> exit cleanly with Unpaced=true.
	emptyState := t.TempDir()
	emptyCfg := t.TempDir()
	rep, err := Collect(context.Background(), fixtureDoer(t), "acme", "widgets", Options{
		Project:   "acme-widgets",
		Repo:      "acme/widgets",
		StateRoot: emptyState,
		ConfigDir: emptyCfg,
		Since:     since,
		Until:     now,
	})
	if err != nil {
		t.Fatalf("unpaced Collect: %v", err)
	}
	if !rep.Quota.Unpaced || rep.Share.Quota.Available || rep.Merged.PerQuotaWeek != nil {
		t.Fatalf("unpaced quota = %+v, share = %+v, per_quota = %v", rep.Quota, rep.Share.Quota, rep.Merged.PerQuotaWeek)
	}
	// With no journals, bot-authored PRs (#100..#103) still attribute to factory; human PRs (#104,#105) to operator.
	if rep.Merged.Total != 6 || rep.Merged.Factory != 4 || rep.Merged.Operator != 2 {
		t.Fatalf("unpaced merged = %+v", rep.Merged)
	}

	// 2. Count-budget pool: reads journals read-only, writes nothing to stateRoot.
	stateRoot := t.TempDir()
	cfgDir := t.TempDir()
	poolsToml := `
[pools.custom]
harness = "agy"
weekly_share = 0.60
window_reserve = 0.20

[pools.custom.windows.seven_day]
lane_hours = 20.0
period = "168h"
reset = "2026-12-14T00:00:00Z"
`
	if err := os.WriteFile(filepath.Join(cfgDir, "pools.toml"), []byte(poolsToml), 0o600); err != nil {
		t.Fatal(err)
	}
	jr := &journal.Journal{Root: stateRoot, Now: func() time.Time { return time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC) }}
	if _, err := jr.Append("acme-widgets", "PVTI_c1", lanerec.KindClaim, map[string]any{"harness": "agy", "branch": "feat/clean-first-push"}); err != nil {
		t.Fatal(err)
	}
	jr.Now = func() time.Time { return time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC) }
	if _, err := jr.Append("acme-widgets", "PVTI_c1", lanerec.KindClose, map[string]any{"forced": false}); err != nil {
		t.Fatal(err)
	}
	jr.Now = func() time.Time { return time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC) }
	if _, err := jr.Append("acme-widgets", "PVTI_c2", lanerec.KindClaim, map[string]any{"harness": "agy", "mode": "operator", "branch": "feat/operator-lane"}); err != nil {
		t.Fatal(err)
	}
	jr.Now = func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) }
	if _, err := jr.Append("acme-widgets", "PVTI_c2", lanerec.KindClose, map[string]any{"forced": false}); err != nil {
		t.Fatal(err)
	}

	rep, err = Collect(context.Background(), fixtureDoer(t), "acme", "widgets", Options{
		Project:   "acme-widgets",
		Repo:      "acme/widgets",
		StateRoot: stateRoot,
		ConfigDir: cfgDir,
		Since:     since,
		Until:     now,
	})
	if err != nil {
		t.Fatalf("count-budget Collect: %v", err)
	}
	// Ensure no usage-custom.json was written by stats (strictly read-only).
	if _, err := os.Stat(filepath.Join(stateRoot, "usage-custom.json")); err == nil {
		t.Fatalf("Collect wrote usage-custom.json; stats must be read-only")
	}
	// Factory = 4h / 20h = 0.20, Operator = 2h / 20h = 0.10, Total = 0.30.
	if !rep.Share.Quota.Available || rep.Share.Quota.AccountWide {
		t.Fatalf("count quota share = %+v", rep.Share.Quota)
	}
	if math.Abs(*rep.Quota.FactoryUsed-0.20) > 1e-6 || math.Abs(*rep.Quota.OperatorUsed-0.10) > 1e-6 || math.Abs(rep.Quota.TotalUsed-0.30) > 1e-6 {
		t.Fatalf("count quota = %+v, want 0.20/0.10/0.30", rep.Quota)
	}
	// All 6 merged PRs are inside [since, until], total used = 0.30 -> 6 / 0.30 = 20.0.
	if rep.Merged.PerQuotaWeek == nil || math.Abs(*rep.Merged.PerQuotaWeek-20.0) > 1e-6 {
		t.Fatalf("count per_quota_week = %v, want 20.0", rep.Merged.PerQuotaWeek)
	}
}

func TestEdgeCases(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	since := now.Add(-7 * 24 * time.Hour)

	t.Run("damaged journal returns error", func(t *testing.T) {
		stateRoot := t.TempDir()
		projDir := filepath.Join(stateRoot, "acme-widgets")
		if err := os.MkdirAll(projDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(projDir, "PVTI_bad.jsonl"), []byte("{not json\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadJournals(stateRoot, "acme-widgets", now); err == nil {
			t.Fatal("expected error for damaged journal, got nil")
		}
	})

	t.Run("invalid pools.toml returns error", func(t *testing.T) {
		cfgDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(cfgDir, "pools.toml"), []byte("[pools.bad]\nunknown_key = true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ReadQuota(t.TempDir(), cfgDir, nil, since, now); err == nil {
			t.Fatal("expected error for invalid pools.toml, got nil")
		}
	})

	t.Run("reset-passed snapshot excluded from active quota", func(t *testing.T) {
		stateRoot := t.TempDir()
		snap := `{"pool":"claude","windows":{"seven_day":{"used":0.80,"resets_at":"2026-12-16T00:00:00Z","seen_at":"2026-12-15T23:00:00Z","source":"claude-statusline"}}}`
		if err := os.WriteFile(filepath.Join(stateRoot, "usage-claude.json"), []byte(snap), 0o600); err != nil {
			t.Fatal(err)
		}
		qs, qShare, err := ReadQuota(stateRoot, t.TempDir(), nil, since, now)
		if err != nil {
			t.Fatalf("ReadQuota: %v", err)
		}
		if len(qs.Pools) != 1 || !qs.Pools[0].ResetPassed || qShare.Available || qs.TotalUsed != 0 {
			t.Fatalf("got qs=%+v qShare=%+v", qs, qShare)
		}
	})

	t.Run("second push before review marks first-push not green and review_rounds counted", func(t *testing.T) {
		stateRoot := t.TempDir()
		jr := &journal.Journal{Root: stateRoot, Now: func() time.Time { return time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC) }}
		_, _ = jr.Append("acme-widgets", "PVTI_2p", lanerec.KindClaim, map[string]any{"harness": "claude"})
		jr.Now = func() time.Time { return time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC) }
		_, _ = jr.Append("acme-widgets", "PVTI_2p", lanerec.KindPush, map[string]any{"sha": "s1", "pr": 201})
		jr.Now = func() time.Time { return time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC) }
		_, _ = jr.Append("acme-widgets", "PVTI_2p", lanerec.KindPush, map[string]any{"sha": "s2", "pr": 201})
		jr.Now = func() time.Time { return time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC) }
		_, _ = jr.Append("acme-widgets", "PVTI_2p", lanerec.KindReview, map[string]any{"pr": 201})
		jr.Now = func() time.Time { return time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC) }
		_, _ = jr.Append("acme-widgets", "PVTI_2p", lanerec.KindReviewWake, map[string]any{"review_id": "PRR_jonly", "pr": 201, "author": "dana", "round": 1})
		jr.Now = func() time.Time { return time.Date(2026, 12, 15, 13, 0, 0, 0, time.UTC) }
		_, _ = jr.Append("acme-widgets", "PVTI_2p", lanerec.KindNeedsYou, map[string]any{"failure_kind": "review_rounds", "reason": "three review rounds"})

		jd, err := ReadJournals(stateRoot, "acme-widgets", now)
		if err != nil {
			t.Fatalf("ReadJournals: %v", err)
		}
		rep := Build(Options{Project: "acme-widgets", Repo: "acme/widgets", Since: since, Until: now}, nil, jd, QuotaStats{Unpaced: true}, QuotaSharePair{})
		if rep.FirstPush.Evaluated != 1 || rep.FirstPush.Green != 0 || rep.FirstPush.NotGreen != 1 {
			t.Fatalf("first_push = %+v, want 0/1", rep.FirstPush)
		}
		if rep.Rework.Requests != 1 || rep.Rework.ReviewWakes != 1 || rep.Rework.ThreeRoundStops != 1 {
			t.Fatalf("rework = %+v, want requests=1 wakes=1 three_round=1", rep.Rework)
		}
	})

	t.Run("FetchPRs paginates extra reviews and propagates errors", func(t *testing.T) {
		calls := 0
		d := fakeDoer{fn: func(_ context.Context, query string, vars map[string]any, out any) error {
			calls++
			if strings.Contains(query, "pullRequest(number:") {
				return json.Unmarshal([]byte(`{"repository":{"pullRequest":{"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[{"id":"PRR_2","state":"CHANGES_REQUESTED","submittedAt":"2026-12-16T10:00:00Z","author":{"login":"sam","__typename":"User"}}]}}}}`), out)
			}
			return json.Unmarshal([]byte(`{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[{"number":55,"state":"MERGED","updatedAt":"2026-12-16T12:00:00Z","mergedAt":"2026-12-16T12:00:00Z","author":{"login":"dana","__typename":"User"},"reviews":{"pageInfo":{"hasNextPage":true,"endCursor":"rev-c1"},"nodes":[{"id":"PRR_1","state":"COMMENTED","submittedAt":"2026-12-16T09:00:00Z","author":{"login":"sam","__typename":"User"}}]}}]}}}`), out)
		}}
		prs, err := FetchPRs(context.Background(), d, "acme", "widgets", since)
		if err != nil {
			t.Fatalf("FetchPRs: %v", err)
		}
		if calls != 2 || len(prs) != 1 || len(prs[0].Reviews) != 2 || prs[0].Reviews[1].ID != "PRR_2" {
			t.Fatalf("calls=%d prs=%+v", calls, prs)
		}

		failDoer := fakeDoer{fn: func(context.Context, string, map[string]any, any) error {
			return errors.New("boom")
		}}
		if _, err := FetchPRs(context.Background(), failDoer, "acme", "widgets", since); err == nil {
			t.Fatal("expected error from failing Doer")
		}
	})
}
