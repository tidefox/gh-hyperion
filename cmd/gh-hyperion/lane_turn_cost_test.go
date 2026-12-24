package main

import (
	"io"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

func TestRecordTurnCost(t *testing.T) {
	claim := journal.Entry{Kind: lanerec.KindClaim, Fields: map[string]any{"harness": "claude", "model": "claude-sonnet-5-5", "size": "M"}}
	turns := []journal.Entry{
		claim,
		{Kind: quota.KindHeadlessTurn},
		{Kind: quota.KindTurnUsage, Fields: quota.TurnUsage{Session: "s", CostUSD: 0.5}.Fields()},
	}

	// With no usage pool there is no estimate: the turns are the whole cost.
	fields, res := map[string]any{}, doneResult{}
	recordTurnCost(claim, turns, "", true, fields, &res)
	if res.Cost == nil || res.Cost.Source != quota.CostTurns || res.Cost.Turns.CostUSD != 0.5 || res.Cost.Size != "M" || fields["cost"] == nil {
		t.Fatalf("no pool: cost = %+v, fields = %v", res.Cost, fields)
	}
	// The estimate's windows are kept: quota pacing predicts from them.
	res = doneResult{Cost: &quota.LaneCost{Pool: "claude", Source: quota.CostEstimate, Windows: map[string]float64{"seven_day": 0.04}}}
	recordTurnCost(claim, turns, "", true, fields, &res)
	if res.Cost.Source != quota.CostTurns || res.Cost.Windows["seven_day"] != 0.04 {
		t.Fatalf("with a pool: cost = %+v", res.Cost)
	}
	// A lane with no turn on record keeps its estimate.
	fields, res = map[string]any{}, doneResult{}
	recordTurnCost(claim, []journal.Entry{claim}, "", true, fields, &res)
	if res.Cost != nil || len(fields) != 0 {
		t.Fatalf("no turns: cost = %+v, fields = %v", res.Cost, fields)
	}
}

func TestStatsRefusesAnUnknownBy(t *testing.T) {
	if code := statsCmd([]string{"--by", "size"}, io.Discard, io.Discard); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
}
