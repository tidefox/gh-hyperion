package usage

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// journaled writes entries and reads them back, so fields have the types a real journal gives.
func journaled(t *testing.T, entries ...journal.Entry) []journal.Entry {
	t.Helper()
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if _, err := jr.Append("acme-widgets", "PVTI_1", e.Kind, e.Fields); err != nil {
			t.Fatal(err)
		}
	}
	out, err := jr.Read("acme-widgets", "PVTI_1")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func usageEntry(u TurnUsage) journal.Entry {
	return journal.Entry{Kind: KindTurnUsage, Fields: u.Fields()}
}

func TestTurnUsageIsTheSessionTotalsLessThePreviousTurns(t *testing.T) {
	first := NewTurnUsage(nil, "s1", false, Tokens{10, 200, 3000, 40}, 0.50)
	if first.Tokens != (Tokens{10, 200, 3000, 40}) || first.CostUSD != 0.50 {
		t.Fatalf("first turn = %+v", first)
	}
	entries := journaled(t, usageEntry(first))
	second := NewTurnUsage(entries, "s1", true, Tokens{15, 260, 9000, 100}, 0.80)
	if second.Tokens != (Tokens{5, 60, 6000, 60}) || second.CostUSD != 0.30 || second.Total != (Tokens{15, 260, 9000, 100}) || second.TotalCostUSD != 0.80 {
		t.Fatalf("second turn = %+v", second)
	}
	third := NewTurnUsage(journaled(t, usageEntry(first), usageEntry(second)), "s1", true, Tokens{16, 270, 9500, 110}, 0.90)
	if third.Tokens != (Tokens{1, 10, 500, 10}) || third.CostUSD != 0.10 {
		t.Fatalf("third turn = %+v", third)
	}
}

func TestTurnUsageOfAFreshOrRestartedSessionIsItsTotals(t *testing.T) {
	entries := journaled(t, usageEntry(NewTurnUsage(nil, "s1", false, Tokens{10, 200, 3000, 40}, 0.50)))
	for name, u := range map[string]TurnUsage{
		"another session":     NewTurnUsage(entries, "s2", true, Tokens{11, 210, 3100, 50}, 0.60),
		"not resumed":         NewTurnUsage(entries, "s1", false, Tokens{11, 210, 3100, 50}, 0.60),
		"totals started over": NewTurnUsage(entries, "s1", true, Tokens{11, 210, 2000, 50}, 0.60),
	} {
		if u.Tokens != u.Total || u.CostUSD != 0.60 {
			t.Errorf("%s: %+v", name, u)
		}
	}
}

func TestRunTurnCostSumsTheTurnsOfTheCurrentRun(t *testing.T) {
	turn := journal.Entry{Kind: KindHeadlessTurn}
	claim := journal.Entry{Kind: lanerec.KindClaim}
	entries := journaled(t,
		claim, turn, usageEntry(TurnUsage{Session: "old", Tokens: Tokens{1000, 1000, 1000, 1000}, CostUSD: 9}),
		claim,
		turn, usageEntry(TurnUsage{Session: "a", Tokens: Tokens{1, 2, 3, 4}, CostUSD: 0.1}),
		turn, // killed before its result
		turn, usageEntry(TurnUsage{Session: "b", Tokens: Tokens{10, 20, 30, 40}, CostUSD: 0.2}),
	)
	got, headless := RunTurnCost(entries)
	want := TurnCost{Turns: 3, Measured: 2, Tokens: Tokens{11, 22, 33, 44}, CostUSD: 0.3}
	if !headless || got != want {
		t.Fatalf("RunTurnCost = %+v, %t; want %+v", got, headless, want)
	}
	if _, headless := RunTurnCost(journaled(t, claim)); headless {
		t.Fatal("a lane with no headless turn is a pane lane")
	}
}

func TestLaneCostSaysWhereItCameFrom(t *testing.T) {
	pane := LaneCost{Pool: "claude", Source: CostEstimate}
	if s := pane.Describe(); !strings.Contains(s, "estimate") {
		t.Errorf("pane: %s", s)
	}
	headless := LaneCost{Source: CostTurns, Turns: &TurnCost{Turns: 2, Measured: 1, Tokens: Tokens{Output: 1500}, CostUSD: 0.4}}
	for _, want := range []string{"$0.40", "out 1.5k", "2 headless turns", "1 reported no usage"} {
		if s := headless.Describe(); !strings.Contains(s, want) {
			t.Errorf("headless: %q lacks %q", s, want)
		}
	}
	// With no pool the cost still reads back from the close entry.
	entries := journaled(t, journal.Entry{Kind: lanerec.KindClose, Fields: map[string]any{"cost": headless}})
	got, ok := LaneCostFromField(entries[0].Fields["cost"])
	if !ok || got.Turns == nil || *got.Turns != *headless.Turns {
		t.Fatalf("LaneCostFromField = %+v, %t", got, ok)
	}
}
