package view

import (
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

func unmeasured(tr Trends) (today, yesterday int) {
	return tr.Days[TrendDays-1].Unmeasured, tr.Days[TrendDays-2].Unmeasured
}

func TestTrendsCountTheTurnsThatEndedWithoutUsage(t *testing.T) {
	root := t.TempDir()
	add := func(item string, ago time.Duration, kind string) {
		var fields map[string]any
		if kind == usage.KindTurnUsage {
			fields = usage.TurnUsage{Session: item, CostUSD: 1}.Fields()
		}
		trendsAdd(t, root, item, ago, kind, fields)
	}
	// No measured turn: one killed yesterday and woken today, one the last thing in a closed
	// lane.
	add("PVTI_none", 40*time.Hour, lanerec.KindClaim)
	add("PVTI_none", 30*time.Hour, usage.KindHeadlessTurn)
	add("PVTI_none", 3*time.Hour, lanerec.KindWake)
	add("PVTI_none", 3*time.Hour, usage.KindHeadlessTurn)
	add("PVTI_none", 2*time.Hour, lanerec.KindClose)
	// Some: the first turn was lost yesterday, the next measured.
	add("PVTI_some", 30*time.Hour, lanerec.KindClaim)
	add("PVTI_some", 29*time.Hour, usage.KindHeadlessTurn)
	add("PVTI_some", 28*time.Hour, lanerec.KindWake)
	add("PVTI_some", time.Hour, usage.KindHeadlessTurn)
	add("PVTI_some", time.Hour, usage.KindTurnUsage)
	// All.
	add("PVTI_all", 5*time.Hour, lanerec.KindClaim)
	add("PVTI_all", 4*time.Hour, usage.KindHeadlessTurn)
	add("PVTI_all", 4*time.Hour, usage.KindTurnUsage)
	// A later claim does not hide the turn an earlier run lost.
	add("PVTI_again", 6*time.Hour, lanerec.KindClaim)
	add("PVTI_again", 6*time.Hour, usage.KindHeadlessTurn)
	add("PVTI_again", 5*time.Hour, lanerec.KindClaim)

	today, yesterday := unmeasured(buildTrends(t, root, usage.Config{}))
	if today != 3 || yesterday != 1 {
		t.Errorf("turns without usage: today %d, yesterday %d; want 3 and 1", today, yesterday)
	}
}

func TestTrendsDoNotCountATurnThatStillRuns(t *testing.T) {
	root := t.TempDir()
	trendsAdd(t, root, "PVTI_a", time.Hour, lanerec.KindClaim, nil)
	trendsAdd(t, root, "PVTI_a", time.Hour, usage.KindHeadlessTurn, nil)
	path, err := (&journal.Journal{Root: root}).File("acme-widgets", "PVTI_a", ".turn")
	if err != nil {
		t.Fatal(err)
	}
	release, err := lane.Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if today, _ := unmeasured(buildTrends(t, root, usage.Config{})); today != 0 {
		t.Errorf("a running turn is counted: %d", today)
	}
	release()
	if today, _ := unmeasured(buildTrends(t, root, usage.Config{})); today != 1 {
		t.Errorf("the ended turn: %d, want 1", today)
	}
}
