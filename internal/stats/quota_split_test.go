package stats

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

// splitReport builds a report for a host whose account used `used` of the week, with two
// factory lanes of size S this week. When cost > 0, three finished size-S lanes of last week
// each cost that much.
func splitReport(t *testing.T, used string, cost float64) (Report, string) {
	t.Helper()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	at := now
	jr := &journal.Journal{Root: root, Now: func() time.Time { return at }}
	add := func(item, kind string, fields map[string]any) {
		t.Helper()
		if _, err := jr.Append("acme-widgets", item, kind, fields); err != nil {
			t.Fatal(err)
		}
	}
	claim := map[string]any{"harness": "claude", "model": "claude-sonnet", "size": "S"}
	if cost > 0 {
		for _, item := range []string{"PVTI_old1", "PVTI_old2", "PVTI_old3"} {
			at = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
			add(item, lanerec.KindClaim, claim)
			at = at.Add(time.Hour)
			add(item, lanerec.KindClose, map[string]any{"cost": usage.LaneCost{
				Pool: "claude", Size: "S", ModelClass: "claude-sonnet",
				Windows: map[string]float64{"seven_day": cost},
			}})
		}
	}
	at = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	add("PVTI_new1", lanerec.KindClaim, claim)
	add("PVTI_new2", lanerec.KindClaim, claim)
	snap := `{"pool":"claude","windows":{"seven_day":{"used":` + used + `,"resets_at":"2026-12-21T00:00:00Z","seen_at":"2026-12-17T11:55:00Z","source":"claude-statusline"}}}`
	if err := os.WriteFile(filepath.Join(root, "usage-claude.json"), []byte(snap), 0o600); err != nil {
		t.Fatal(err)
	}

	since := now.Add(-7 * 24 * time.Hour)
	jd, err := ReadJournals(root, "acme-widgets", now)
	if err != nil {
		t.Fatal(err)
	}
	qs, share, err := ReadQuota(root, t.TempDir(), jd.HostRuns, since, now)
	if err != nil {
		t.Fatal(err)
	}
	prs := []PR{{Number: 1, AuthorIsBot: true, MergedAt: time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)}}
	rep := Build(Options{Project: "acme-widgets", Since: since, Until: now}, prs, jd, qs, share)
	var buf bytes.Buffer
	if err := Format(&buf, rep); err != nil {
		t.Fatal(err)
	}
	return rep, buf.String()
}

func TestQuotaSplitUsesMeasuredOrPerLane(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cost  float64
		want  float64
		basis string
	}{
		{"measured", 0.02, 0.04, "measured median weekly cost for 2 lanes"},
		{"fallback", 0, 0.14, "per_lane 0.07 for 2 lanes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep, text := splitReport(t, "0.5", tc.cost)
			q := rep.Share.Quota
			if q.FactoryUsed == nil || math.Abs(*q.FactoryUsed-tc.want) > 1e-9 || math.Abs(*q.OperatorUsed-(0.5-tc.want)) > 1e-9 {
				t.Fatalf("quota = %+v, want factory %v", q, tc.want)
			}
			if !strings.Contains(q.Basis, tc.basis) || !strings.Contains(text, "The split is an estimate. Basis: claude: "+tc.basis) {
				t.Errorf("basis %q not named:\n%s", tc.basis, text)
			}
		})
	}
}

func TestQuotaSplitUnknownWhenEstimateExceedsUse(t *testing.T) {
	rep, text := splitReport(t, "0.1", 0)
	q := rep.Share.Quota
	if q.SplitUnknown == "" || q.FactoryUsed != nil || q.OperatorUsed != nil || q.FactoryPct != nil || q.OperatorPct != nil {
		t.Fatalf("share = %+v, want unknown split", q)
	}
	if p := rep.Quota.Pools[0]; p.FactoryUsed != nil || p.OperatorUsed != nil || p.SplitUnknown == "" {
		t.Errorf("pool = %+v, want unknown split", p)
	}
	if rep.Merged.FactoryPerQuotaWeek != nil || rep.Merged.FactoryPerQuotaWeekUnknown == "" || rep.Merged.PerQuotaWeek == nil {
		t.Errorf("merged = %+v", rep.Merged)
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{`"factory_used"`, `"operator_used"`, `"factory_per_quota_week":`} {
		if strings.Contains(string(raw), gone) {
			t.Errorf("JSON still has %s: %s", gone, raw)
		}
	}
	for _, want := range []string{
		"split unknown: claude: the factory estimate (14.0%) is larger than the account used (10.0%)",
		"factory per factory-quota-week unknown",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text missing %q:\n%s", want, text)
		}
	}
}
