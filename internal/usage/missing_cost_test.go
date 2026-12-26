package usage

import (
	"strings"
	"testing"
)

func TestDescribeSaysWhatOfALaneCostIsMissing(t *testing.T) {
	for _, c := range []struct {
		name  string
		turns TurnCost
		want  []string
		not   []string
	}{
		{"none measured", TurnCost{Turns: 2}, []string{"unknown", "2 headless turns"}, []string{"$", "in 0"}},
		{"some measured", TurnCost{Turns: 3, Measured: 2, CostUSD: 0.4}, []string{"$0.40", "1 reported no usage"}, []string{"unknown"}},
		{"all measured", TurnCost{Turns: 2, Measured: 2, CostUSD: 0.4}, []string{"$0.40"}, []string{"unknown", "no usage"}},
	} {
		got := LaneCost{Source: CostTurns, Turns: &c.turns}.Describe()
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q lacks %q", c.name, got, want)
			}
		}
		for _, not := range c.not {
			if strings.Contains(got, not) {
				t.Errorf("%s: %q has %q", c.name, got, not)
			}
		}
	}
}
