package stats

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

// modelLane journals one closed lane that pushed once. A negative short means no reading.
func modelLane(t *testing.T, root, item string, claim map[string]any, weekly, short float64, extra ...string) {
	t.Helper()
	jr, err := journal.New(root)
	if err != nil {
		t.Fatal(err)
	}
	at := runnersStart
	jr.Now = func() time.Time { return at }
	add := func(kind string, fields map[string]any) {
		at = at.Add(time.Second)
		if _, err := jr.Append("acme-widgets", item, kind, fields); err != nil {
			t.Fatal(err)
		}
	}
	add(lanerec.KindClaim, claim)
	add(lanerec.KindPush, nil)
	for _, kind := range extra {
		add(kind, map[string]any{"to_model": "claude-opus-6", "failure_kind": "ci_failed"})
	}
	windows := map[string]float64{"week": weekly}
	if short >= 0 {
		windows["hours"] = short
	}
	add(lanerec.KindClose, map[string]any{"cost": usage.LaneCost{Pool: "acme", Windows: windows}})
}

func modelReport(t *testing.T, root string) Report {
	t.Helper()
	until := runnersStart.Add(24 * time.Hour)
	journals, err := ReadJournals(root, "acme-widgets", until)
	if err != nil {
		t.Fatal(err)
	}
	quota := QuotaStats{Pools: []PoolStats{{Pool: "acme", Window: "week", ShortWindow: "hours"}}}
	return Build(Options{Project: "acme-widgets", Since: runnersStart, Until: until}, nil, journals, quota, QuotaSharePair{})
}

func modelClaim(model, effort string) map[string]any {
	f := map[string]any{"harness": "claude", "model": model, "size": "M"}
	if effort != "" {
		f["effort"] = effort
	}
	return f
}

func TestStatsCostByExactModelEffortAndSize(t *testing.T) {
	root := t.TempDir()
	modelLane(t, root, "a1", modelClaim("claude-sonnet-5-5", "high"), 0.01, 0.10)
	modelLane(t, root, "a2", modelClaim("claude-sonnet-5-5", "high"), 0.09, 0.30)
	operator := modelClaim("claude-sonnet-5-5", "high")
	operator["mode"] = lanerec.ModeOperator
	modelLane(t, root, "a3", operator, 0.02, 0.20, lanerec.KindWake, lanerec.KindReviewWake)
	modelLane(t, root, "b1", modelClaim("claude-sonnet-5-6", "high"), 0.04, -1)
	modelLane(t, root, "c1", modelClaim("claude-sonnet-5-6", ""), 0.05, 0.50)

	r := modelReport(t, root)
	rows := r.CostByModel
	if len(rows) != 3 {
		t.Fatalf("rows = %+v", rows)
	}
	a, b, c := rows[0], rows[1], rows[2]
	if a.Model != "claude-sonnet-5-5" || a.Effort != "high" || a.Size != "M" || a.Lanes != 3 || a.TooFew {
		t.Errorf("a = %+v", a)
	}
	if a.Weekly.Lanes != 3 || *a.Weekly.Median != 0.02 || a.Short.Lanes != 3 || *a.Short.Median != 0.20 {
		t.Errorf("a cost = %+v %+v", a.Weekly, a.Short)
	}
	if a.Wakes != 2 || a.WakesPerLane != 2.0/3 || a.FirstPushEvaluated != 3 {
		t.Errorf("a outcome = %+v", a)
	}
	if b.Model != "claude-sonnet-5-6" || b.Effort != "high" || !b.TooFew || b.Short.Lanes != 0 || b.Short.Median != nil {
		t.Errorf("b = %+v", b)
	}
	if c.Effort != "unknown" || !c.TooFew {
		t.Errorf("c = %+v", c)
	}

	var text strings.Builder
	if err := Format(&text, r); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2.0% (3)", "20.0% (3)", "n/a (0)", "unknown", "too few to compare", accountWideNote} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("text lacks %q:\n%s", want, text.String())
		}
	}
	js, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var back Report
	if err := json.Unmarshal(js, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.CostByModel) != 3 || back.CostByModel[0].Weekly.Lanes != 3 || back.CostByModelNote != accountWideNote {
		t.Errorf("json = %s", js)
	}
}

func TestStatsCostByModelKeepsAnEscalatedLaneApart(t *testing.T) {
	root := t.TempDir()
	modelLane(t, root, "e1", modelClaim("claude-sonnet-5-5", "high"), 0.08, 0.4, lanerec.KindEscalate)

	rows := modelReport(t, root).CostByModel
	if len(rows) != 1 || rows[0].Model != "claude-sonnet-5-5>claude-opus-6" {
		t.Fatalf("rows = %+v", rows)
	}
}
