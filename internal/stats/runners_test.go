package stats

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

var runnersStart = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// comparedRun is a lane that pushed delay seconds after its turn passed, closed, and spent
// quota of the weekly window; usd above zero makes it headless.
func comparedRun(t *testing.T, root, item, size string, pr, delay int, quota, usd float64, wakes int) {
	t.Helper()
	at := runnersStart
	jr, err := journal.New(root)
	if err != nil {
		t.Fatal(err)
	}
	jr.Now = func() time.Time { return at }
	add := func(kind string, after int, fields map[string]any) {
		at = at.Add(time.Duration(after) * time.Second)
		if _, err := jr.Append("acme-widgets", item, kind, fields); err != nil {
			t.Fatal(err)
		}
	}
	add(lanerec.KindClaim, 0, map[string]any{"harness": "claude", "model": "claude-sonnet-5-5", "size": size})
	if usd > 0 {
		add(usage.KindHeadlessTurn, 1, nil)
		add(usage.KindTurnUsage, 1, usage.TurnUsage{Session: item, Tokens: usage.Tokens{Input: 100, Output: 2000}, CostUSD: usd}.Fields())
	}
	add(lanerec.KindVerifyPassed, 10, nil)
	add(lanerec.KindPush, delay, map[string]any{"pr": pr})
	for range wakes {
		add(lanerec.KindWake, 5, map[string]any{"failure_kind": "ci_failed"})
	}
	// Hyperion's own verdict after a rebase is no turn's end.
	add(lanerec.KindVerifyPassed, 5, map[string]any{"source": "rebase"})
	add(lanerec.KindPush, 500, map[string]any{"pr": pr})
	add(lanerec.KindClose, 5, map[string]any{"cost": usage.LaneCost{Pool: "claude", Windows: map[string]float64{"seven_day": quota}}})
}

func runnersReport(t *testing.T, root string, by bool) Report {
	t.Helper()
	until := runnersStart.Add(24 * time.Hour)
	journals, err := ReadJournals(root, "acme-widgets", until)
	if err != nil {
		t.Fatal(err)
	}
	merged := runnersStart.Add(time.Hour)
	prs := []PR{{Number: 1, MergedAt: merged}, {Number: 3, MergedAt: merged}}
	return Build(Options{Project: "acme-widgets", Since: runnersStart, Until: until, BySizeModel: by},
		prs, journals, QuotaStats{}, QuotaSharePair{})
}

func TestStatsComparesHeadlessAndPaneLanes(t *testing.T) {
	root := t.TempDir()
	comparedRun(t, root, "h1", "M", 1, 20, 0.02, 1.00, 0)
	comparedRun(t, root, "h2", "M", 2, 40, 0.04, 2.00, 2) // never merged: its cost counts
	comparedRun(t, root, "p1", "M", 3, 90, 0.05, 0, 1)

	r := runnersReport(t, root, false)
	if len(r.Runners) != 2 || r.Cells != nil {
		t.Fatalf("Runners = %+v, Cells = %+v", r.Runners, r.Cells)
	}
	h, p := r.Runners[0], r.Runners[1]
	if h.Runner != RunnerHeadless || h.Lanes != 2 || h.Wakes != 2 || h.FirstPushEvaluated != 2 {
		t.Errorf("headless = %+v", h)
	}
	if h.TurnEndDelaySeconds == nil || *h.TurnEndDelaySeconds != 30 {
		t.Errorf("headless turn-end delay = %v, want the median 30", h.TurnEndDelaySeconds)
	}
	if h.USDPerMerged == nil || *h.USDPerMerged != 3.00 || h.TokensPerMerged.Output != 4000 {
		t.Errorf("headless measured = %v %v", h.USDPerMerged, h.TokensPerMerged)
	}
	if h.QuotaPerMerged == nil || *h.QuotaPerMerged < 0.0599 || *h.QuotaPerMerged > 0.0601 {
		t.Errorf("headless quota = %v", h.QuotaPerMerged)
	}
	if p.Runner != RunnerPane || p.Lanes != 1 || p.Wakes != 1 || p.USDPerMerged != nil || p.QuotaPerMerged == nil || *p.QuotaPerMerged != 0.05 {
		t.Errorf("pane = %+v", p)
	}

	var out strings.Builder
	if err := Format(&out, r); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Headless vs pane lanes", "$3.00", "30s", "1m30s", "estimate"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestStatsBySizeAndModelMarksThinCells(t *testing.T) {
	root := t.TempDir()
	for _, item := range []string{"a", "b", "c", "d", "e"} {
		comparedRun(t, root, item, "S", 1, 10, 0.01, 0.5, 0)
	}
	comparedRun(t, root, "f", "M", 3, 10, 0.01, 0, 0)

	r := runnersReport(t, root, true)
	if len(r.Cells) != 2 {
		t.Fatalf("Cells = %+v", r.Cells)
	}
	s, m := r.Cells[0], r.Cells[1]
	if s.Size != "S" || s.Model != "claude/claude-sonnet-5-5" || s.Lanes != 5 || s.Thin || s.Runners[0].Runner != RunnerHeadless {
		t.Errorf("S cell = %+v", s)
	}
	if m.Size != "M" || m.Lanes != 1 || !m.Thin || m.Runners[0].Runner != RunnerPane {
		t.Errorf("M cell = %+v", m)
	}
	var out strings.Builder
	if err := Format(&out, r); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(out.String(), "  thin\n"); got != 1 {
		t.Errorf("%d rows marked thin, want 1:\n%s", got, out.String())
	}
}
