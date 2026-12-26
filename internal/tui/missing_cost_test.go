package tui

import (
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/view"
)

func TestSpentSaysWhenATurnReportedNoUsage(t *testing.T) {
	day := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name      string
		today     view.DayNumbers
		want, not []string
	}{
		{"none measured", view.DayNumbers{Unmeasured: 2}, []string{"Spent", "unknown", "2 turns reported no usage"}, []string{"$0.00"}},
		{"some measured", view.DayNumbers{Measured: 2, CostUSD: 4.1, Unmeasured: 1}, []string{"$4.10", "1 turn reported no usage"}, []string{"unknown"}},
		{"all measured", view.DayNumbers{Measured: 2, CostUSD: 4.1}, []string{"$4.10"}, []string{"reported no usage", "unknown"}},
	} {
		v := testView()
		c.today.Day, c.today.Known = day, true
		v.Trends.Days = []view.DayNumbers{c.today}
		v.Trends.Cost = nil
		m := start(t, 160, 44, v)
		m.now = func() time.Time { return day.Add(12 * time.Hour) }
		t.Run(c.name, func(t *testing.T) { has(t, plain(do(m, "T")), c.want, c.not) })
	}
}
