package tui

import (
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The risk: a UTC day's numbers are read as the operator's own day, beside a board that counts
// by theirs.
func TestTodayNamesTheDayWhenItIsNotTheOperators(t *testing.T) {
	was := time.Local
	time.Local = time.FixedZone("+07", 7*3600)
	t.Cleanup(func() { time.Local = was })
	day := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	for at, want := range map[time.Time]string{day.Add(14 * time.Hour): "Today", day.Add(23 * time.Hour): "Dec 22, UTC"} {
		v := testView()
		v.Trends.Days = []view.DayNumbers{{Day: day, Known: true, Merged: 3}}
		m := start(t, 160, 44, v)
		m.now = func() time.Time { return at }
		has(t, plain(do(m, "T")), []string{want}, nil)
	}
}
