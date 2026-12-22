package view

import (
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/stats"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

var trendsNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// trendsAdd appends one entry to an acme-widgets journal, ago before trendsNow.
func trendsAdd(t *testing.T, root, item string, ago time.Duration, kind string, fields map[string]any) {
	t.Helper()
	jr := &journal.Journal{Root: root, Now: func() time.Time { return trendsNow.Add(-ago) }}
	if _, err := jr.Append("acme-widgets", item, kind, fields); err != nil {
		t.Fatal(err)
	}
}

func reading(ago time.Duration, used float64, reset time.Time) usage.Snapshot {
	return usage.Snapshot{Pool: "claude", Windows: map[string]usage.Window{
		usage.DefaultWeeklyWindow: {Used: used, ResetsAt: reset, SeenAt: trendsNow.Add(-ago), Source: "test"},
	}}
}

func buildTrends(t *testing.T, root string, cfg usage.Config) Trends {
	t.Helper()
	v, err := Build(Options{Root: root, Project: "acme-widgets", Usage: cfg, Now: trendsNow})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range v.Problems {
		if p != "no board snapshot yet: the foreman has not run for this project" {
			t.Errorf("problem: %s", p)
		}
	}
	return v.Trends
}

var trendsPool = usage.Config{Pools: map[string]usage.Pool{"claude": {Name: "claude", Harness: "claude"}}}

func TestTrendsOfAnEmptyStateDirectory(t *testing.T) {
	tr := buildTrends(t, t.TempDir(), trendsPool)
	if !tr.Since.IsZero() || tr.Days != nil || tr.Active != nil || tr.Cost != nil {
		t.Errorf("an empty directory has trends: %+v", tr)
	}
	if len(tr.Quota) != 1 || !tr.Quota[0].Reset.IsZero() || tr.Quota[0].Readings != nil {
		t.Errorf("a pool never read has readings: %+v", tr.Quota)
	}
}

// The merges, first push green and wakes of each day are what hyp stats computes from the same
// journals: here stats.Build is given the pull requests GitHub would report for them.
func TestTrendsMatchHypStats(t *testing.T) {
	root := t.TempDir()
	const day = 24 * time.Hour
	claim := map[string]any{"harness": "claude"}
	done := map[string]any{"status": "Done"}

	// Merged today on its first push.
	trendsAdd(t, root, "PVTI_a", 5*time.Hour, lanerec.KindClaim, claim)
	trendsAdd(t, root, "PVTI_a", 4*time.Hour, lanerec.KindPush, map[string]any{"pr": 1})
	trendsAdd(t, root, "PVTI_a", 3*time.Hour, lanerec.KindClose, done)
	// Red on its first push, woken twice, merged today.
	trendsAdd(t, root, "PVTI_b", 6*time.Hour, lanerec.KindClaim, claim)
	trendsAdd(t, root, "PVTI_b", 5*time.Hour, lanerec.KindPush, map[string]any{"pr": 2})
	trendsAdd(t, root, "PVTI_b", 4*time.Hour, lanerec.KindWake, map[string]any{"kind": "ci_failed"})
	trendsAdd(t, root, "PVTI_b", 3*time.Hour, lanerec.KindWake, map[string]any{"kind": "ci_failed"})
	trendsAdd(t, root, "PVTI_b", 2*time.Hour, lanerec.KindClose, done)
	// Merged two days ago; the board refused the move to Done.
	trendsAdd(t, root, "PVTI_c", 2*day+2*time.Hour, lanerec.KindClaim, claim)
	trendsAdd(t, root, "PVTI_c", 2*day+time.Hour, lanerec.KindPush, map[string]any{"pr": 3})
	trendsAdd(t, root, "PVTI_c", 2*day, lanerec.KindClose, map[string]any{"status_error": "no"})
	// Closed by force: nothing merged.
	trendsAdd(t, root, "PVTI_d", 2*day+3*time.Hour, lanerec.KindClaim, claim)
	trendsAdd(t, root, "PVTI_d", 2*day+2*time.Hour, lanerec.KindClose, map[string]any{"forced": true})

	tr := buildTrends(t, root, usage.Config{})
	if len(tr.Days) != TrendDays {
		t.Fatalf("%d days, want %d", len(tr.Days), TrendDays)
	}
	prs := []stats.PR{
		{Number: 1, MergedAt: trendsNow.Add(-3 * time.Hour)},
		{Number: 2, MergedAt: trendsNow.Add(-2 * time.Hour)},
		{Number: 3, MergedAt: trendsNow.Add(-2 * day)},
	}
	journals, err := stats.ReadJournals(root, "acme-widgets", trendsNow)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range tr.Days {
		until := d.Day.Add(day - time.Nanosecond)
		if until.After(trendsNow) {
			until = trendsNow
		}
		rep := stats.Build(stats.Options{Project: "acme-widgets", Since: d.Day, Until: until}, prs, journals, stats.QuotaStats{}, stats.QuotaSharePair{})
		got := [4]int{d.Merged, d.Green, d.Evaluated, d.Wakes}
		want := [4]int{rep.Merged.Total, rep.FirstPush.Green, rep.FirstPush.Evaluated, rep.Wakes.Total}
		if got != want {
			t.Errorf("%s: merged, green, evaluated, wakes = %v, hyp stats has %v", d.Day.Format("01-02"), got, want)
		}
	}
	// And they are not all zero.
	today, two := tr.Days[TrendDays-1], tr.Days[TrendDays-3]
	if today.Merged != 2 || today.Green != 1 || today.Evaluated != 2 || today.Wakes != 2 || two.Merged != 1 {
		t.Errorf("today %+v, two days ago %+v", today, two)
	}
	// A day before the first entry is unknown, not zero.
	if tr.Days[0].Known || !two.Known || !today.Known {
		t.Errorf("known days: %+v", tr.Days)
	}
}

func TestTrendsCostAndActiveSpans(t *testing.T) {
	root := t.TempDir()
	turn := func(item string, ago time.Duration, usd float64) {
		trendsAdd(t, root, item, ago, usage.KindHeadlessTurn, nil)
		trendsAdd(t, root, item, ago, usage.KindTurnUsage, usage.TurnUsage{Session: item, CostUSD: usd}.Fields())
	}
	trendsAdd(t, root, "PVTI_a", 26*time.Hour, lanerec.KindClaim, nil)
	turn("PVTI_a", 25*time.Hour, 0.5)
	turn("PVTI_a", 2*time.Hour, 0.25)
	trendsAdd(t, root, "PVTI_b", 3*time.Hour, lanerec.KindClaim, nil)
	turn("PVTI_b", time.Hour, 2)
	trendsAdd(t, root, "PVTI_b", 30*time.Minute, lanerec.KindClose, nil)

	tr := buildTrends(t, root, usage.Config{})
	if len(tr.Cost) != 2 || tr.Cost[0].Item != "PVTI_b" || tr.Cost[0].CostUSD != 2 || tr.Cost[1].CostUSD != 0.75 {
		t.Errorf("cost by item: %+v", tr.Cost)
	}
	today, yesterday := tr.Days[TrendDays-1], tr.Days[TrendDays-2]
	if today.CostUSD != 2.25 || today.Measured != 2 || yesterday.CostUSD != 0.5 {
		t.Errorf("today %+v, yesterday %+v", today, yesterday)
	}
	if len(tr.Active) != 2 {
		t.Fatalf("active spans: %+v", tr.Active)
	}
	if !tr.Since.Equal(trendsNow.Add(-26 * time.Hour)) {
		t.Errorf("since %v", tr.Since)
	}
}

func TestTrendsQuotaReadingsOfTheRunningWindow(t *testing.T) {
	root := t.TempDir()
	reset := trendsNow.Add(48 * time.Hour)
	old := trendsNow.Add(-5 * 24 * time.Hour) // the window before
	trendsAdd(t, root, "PVTI_a", 100*time.Hour, lanerec.KindClaim, map[string]any{"usage": reading(130*time.Hour, 0.9, old)})
	trendsAdd(t, root, "PVTI_a", 90*time.Hour, lanerec.KindClose, map[string]any{"usage": reading(90*time.Hour, 0.2, reset.Add(time.Minute))})
	trendsAdd(t, root, "PVTI_b", 20*time.Hour, lanerec.KindClaim, map[string]any{"usage": reading(20*time.Hour, 0.4, reset)})
	now := reading(time.Hour, 0.5, reset)
	if err := usage.Write(root, "claude", now.Windows); err != nil {
		t.Fatal(err)
	}
	q := buildTrends(t, root, trendsPool).Quota[0]
	var used []float64
	for _, r := range q.Readings {
		used = append(used, r.Used)
	}
	if len(used) != 3 || used[0] != 0.2 || used[1] != 0.4 || used[2] != 0.5 {
		t.Errorf("readings %v", used)
	}
	if !q.Reset.Equal(reset) || !q.Start.Equal(reset.Add(-usage.DefaultWeeklyPeriod)) {
		t.Errorf("window %v to %v", q.Start, q.Reset)
	}
	// Once the window has reset, its readings say nothing about the present one.
	v, err := Build(Options{Root: root, Project: "acme-widgets", Usage: trendsPool, Now: reset.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if q := v.Trends.Quota[0]; !q.Reset.IsZero() || q.Readings != nil {
		t.Errorf("a reset window keeps readings: %+v", q)
	}
}
