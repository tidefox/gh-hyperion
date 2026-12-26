package stats

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

// turnsRun is a closed headless lane with turns turns, the first measured of which reported
// usage.
func turnsRun(t *testing.T, root, item string, turns, measured int) {
	t.Helper()
	jr := &journal.Journal{Root: root, Now: func() time.Time { return runnersStart }}
	add := func(kind string, fields map[string]any) {
		if _, err := jr.Append("acme-widgets", item, kind, fields); err != nil {
			t.Fatal(err)
		}
	}
	add(lanerec.KindClaim, map[string]any{"harness": "claude"})
	for i := range turns {
		add(usage.KindHeadlessTurn, nil)
		if i < measured {
			add(usage.KindTurnUsage, usage.TurnUsage{Session: item, CostUSD: 1}.Fields())
		}
	}
	add(lanerec.KindClose, nil)
}

func TestStatsCountsTheTurnsWithoutUsageOfEveryClosedLane(t *testing.T) {
	for _, c := range []struct {
		name  string
		lanes [][2]int // turns, measured
		short int
	}{
		{"a lane with no measured turn", [][2]int{{2, 0}}, 2},
		{"a lane with some", [][2]int{{3, 2}}, 1},
		{"a lane with all", [][2]int{{2, 2}}, 0},
		{"all three", [][2]int{{2, 0}, {3, 2}, {2, 2}}, 3},
	} {
		root := t.TempDir()
		for i, l := range c.lanes {
			turnsRun(t, root, string(rune('a'+i)), l[0], l[1])
		}
		r := runnersReport(t, root, false)
		if len(r.Runners) != 1 || r.Runners[0].TurnsWithoutResult != c.short {
			t.Errorf("%s: runners = %+v, want %d turns without a result", c.name, r.Runners, c.short)
			continue
		}
		var out strings.Builder
		if err := Format(&out, r); err != nil {
			t.Fatal(err)
		}
		if said := strings.Contains(out.String(), "reported no usage"); said != (c.short > 0) {
			t.Errorf("%s: says short = %t:\n%s", c.name, said, out.String())
		}
	}
}
