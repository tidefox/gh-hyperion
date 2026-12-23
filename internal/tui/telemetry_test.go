package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/opbrief"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// overviewView is testView with made-up acme-widgets trends.
func overviewView() view.View {
	v := testView()
	for _, g := range v.Groups {
		v.Columns = append(v.Columns, view.Column{Status: g.Status, Items: g.Items})
	}
	reset := testNow.Add(60 * time.Hour)
	start := reset.Add(-7 * 24 * time.Hour)
	q := view.QuotaTrend{Pool: "claude", Start: start, Reset: reset, MaxAge: time.Hour}
	// Readings every three hours, with a day and a half of none.
	for h := 1; h < 108; h += 3 {
		if h < 40 || h > 76 {
			q.Readings = append(q.Readings, view.Reading{At: start.Add(time.Duration(h) * time.Hour), Used: float64(h) / 150})
		}
	}
	v.Trends.Quota = []view.QuotaTrend{q}
	v.Trends.Since = testNow.Add(-5 * 24 * time.Hour)
	for _, s := range [][2]int{{22, 15}, {20, 14}, {9, 2}, {6, 0}, {3, 1}} {
		v.Trends.Active = append(v.Trends.Active, view.Span{
			Start: testNow.Add(-time.Duration(s[0]) * time.Hour), End: testNow.Add(-time.Duration(s[1]) * time.Hour),
		})
	}
	bar := func(from, to int, state string, n string) view.LaneBar {
		return view.LaneBar{Span: view.Span{Start: testNow.Add(-time.Duration(from) * time.Minute), End: testNow.Add(-time.Duration(to) * time.Minute)},
			Item: "PVTI_" + n, Ref: "acme/widgets#" + n, State: state}
	}
	v.Trends.Lanes = []view.LaneTrack{
		{Slot: "1", Bars: []view.LaneBar{bar(50, 30, view.BarMerged, "11"), bar(40, 36, view.BarFailed, "11"), bar(20, 0, view.BarNeedsYou, "12")}},
		{Slot: "2", Bars: []view.LaneBar{bar(25, 0, view.BarWorking, "13")}},
	}
	today := testNow.Truncate(24 * time.Hour)
	for i, n := range []view.DayNumbers{
		{},
		{},
		{Known: true, Merged: 1, Green: 1, Evaluated: 1, Measured: 3, CostUSD: 1.10},
		{Known: true, Merged: 3, Green: 2, Evaluated: 3, Wakes: 2, Measured: 8, CostUSD: 3.40},
		{Known: true},
		{Known: true, Merged: 2, Green: 1, Evaluated: 2, Wakes: 1, Measured: 5, CostUSD: 2.05},
		{Known: true, Merged: 2, Green: 2, Evaluated: 3, Wakes: 1, Measured: 6, CostUSD: 2.40},
	} {
		n.Day = today.AddDate(0, 0, i-view.TrendDays+1)
		v.Trends.Days = append(v.Trends.Days, n)
	}
	v.Trends.Cost = []view.ItemCost{{Item: "PVTI_w1", Ref: "acme/widgets#13", Title: "feat: widget sizes", CostUSD: 4.10}, {Item: "PVTI_gone", CostUSD: 0.35}}
	v.Events = []view.Event{
		{Event: opbrief.Event{Time: testNow.Add(-4 * time.Minute), Item: "PVTI_w1", Kind: opbrief.InReview, PR: 21}},
		{Event: opbrief.Event{Time: testNow.Add(-3 * time.Hour), Item: "PVTI_w1", Kind: opbrief.Failed, Detail: "lint\x1b[2J\nfailed"}},
	}
	return v
}

func overview(t *testing.T, w, h int, v view.View) Model {
	t.Helper()
	m := start(t, w, h, v)
	m.conductor.getenv = func(string) string { return "" }
	return press(m, "T")
}

func fitsWidth(t *testing.T, m Model, w int) {
	t.Helper()
	for i, line := range strings.Split(m.View().Content, "\n") {
		if got := ansi.StringWidth(line); got != w {
			t.Errorf("line %d is %d cells wide, want %d", i, got, w)
		}
	}
}

func TestOverviewShowsEverySection(t *testing.T) {
	for _, w := range []int{80, 120, 160} {
		m := overview(t, w, 80, overviewView())
		got := plain(m)
		for _, want := range []string{
			"[Telemetry]", "Weekly quota", "71% used", "even pace", "Lanes, last hour", "1 merged", "lane 1", "#13", "11:00",
			"Today", "Merged", "First push green", "2 of 3", "Woken lanes", "$2.40",
			"Cost by lane", "#13 feat: widget si", "$4.10", "PVTI_gone", "What just happened", "#13 passed CI, now in review", "11:56",
			"#13 failed: lint failed",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%d columns lack %q:\n%s", w, want, got)
			}
		}
		if strings.Contains(m.View().Content, "\x1b[2J") {
			t.Error("an escape sequence from the journal reached the screen")
		}
		fitsWidth(t, m, w)
	}
}

func TestOverviewWithNoDataSaysSoInOneLine(t *testing.T) {
	v := testView()
	v.Trends.Quota = []view.QuotaTrend{{Pool: "claude"}}
	for _, w := range []int{80, 160} {
		m := overview(t, w, 40, v)
		got := plain(m)
		for _, want := range []string{
			"no reading of this week's quota", "no lane ran", "no journal yet: no numbers",
			"no headless turn reported a cost", "no events yet",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%d columns lack %q:\n%s", w, want, got)
			}
		}
		if strings.Contains(got, "100%") || strings.Contains(got, "resets") {
			t.Errorf("an empty chart is drawn:\n%s", got)
		}
		fitsWidth(t, m, w)
	}
	if got := plain(overview(t, 80, 40, testView())); !strings.Contains(got, "no quota pool is configured") {
		t.Errorf("no pool is not said:\n%s", got)
	}
}

func TestOverviewDrawsAGapInTheReadings(t *testing.T) {
	m := overview(t, 80, 80, overviewView())
	var bottom string
	for _, l := range strings.Split(plain(m), "\n") {
		if strings.HasPrefix(l, "    0%  ") {
			bottom = strings.TrimRight(l[len("    0%  "):], " ")
		}
	}
	// Bars, then the hole in the readings, then bars again, and nothing ahead of now.
	if !strings.Contains(bottom, "#    ") || !strings.Contains(bottom, "    #") {
		t.Errorf("no gap in %q:\n%s", bottom, plain(m))
	}
}

func TestOverviewLeavesOutWhatWasNotMeasuredAndShowsAges(t *testing.T) {
	v := overviewView()
	last := len(v.Trends.Days) - 1
	v.Trends.Days[last] = view.DayNumbers{Day: v.Trends.Days[last].Day, Known: true}
	v.Trends.Quota[0].Readings = v.Trends.Quota[0].Readings[:2]
	got := plain(overview(t, 80, 80, v))
	for _, not := range []string{"$0.00", "0 of 0"} {
		if strings.Contains(got, not) {
			t.Errorf("shows %q for what was not measured:\n%s", not, got)
		}
	}
	if !strings.Contains(got, "read 4d ago") {
		t.Errorf("an old reading shows no age:\n%s", got)
	}
}

func TestOverviewKeys(t *testing.T) {
	m := overview(t, 160, 20, overviewView())
	if !m.trends.open || m.SidebarVisible() {
		t.Fatalf("T did not open the view alone:\n%s", plain(m))
	}
	top := plain(m)
	if m = press(m, "down"); plain(m) == top {
		t.Error("down did not scroll")
	}
	if m = press(m, "up"); plain(m) != top {
		t.Error("up did not scroll back")
	}
	if p := press(m, "p"); !p.pace.open {
		t.Error("p does not open the pacing panel")
	} else if p = press(p, "p"); !p.trends.open || p.pace.open {
		t.Error("closing the pacing panel does not come back")
	}
	if b := press(m, "b"); !b.board || b.trends.open {
		t.Error("b does not go to the board")
	}
	for _, key := range []string{"T", "esc"} {
		if back := press(m, key); back.trends.open || back.board || !strings.Contains(plain(back), "[Lanes]") {
			t.Errorf("%s does not go back to the lanes", key)
		}
	}
	// From the board, too.
	if o := press(start(t, 160, 20, overviewView()), "b", "T"); !o.trends.open || o.board {
		t.Error("T does not open the view from the board")
	}
	if n := press(m, "n"); n.trends.open {
		t.Error("n stays on the view")
	}
}

func TestGoldenOverview(t *testing.T) {
	for _, w := range []int{160, 80} {
		h := 26
		if w < trendsTwoFrom {
			h = 34
		}
		m := New(Options{Theme: NewTheme(NerdGlyphs()), Now: func() time.Time { return testNow }})
		t.Cleanup(m.Close)
		m.conductor.getenv = func(string) string { return "" }
		m = send(m, tea.WindowSizeMsg{Width: w, Height: h})
		m = press(send(m, viewMsg{v: overviewView(), changed: true}), "T")
		var got strings.Builder
		for _, l := range strings.Split(plain(m), "\n") {
			got.WriteString(strings.TrimRight(l, " ") + "\n")
		}
		path := filepath.Join("testdata", fmt.Sprintf("overview_%d.txt", w))
		if *update {
			if err := os.WriteFile(path, []byte(got.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got.String() != string(want) {
			t.Errorf("%d columns differs from %s (go test -run Golden -update rewrites it):\n%s", w, path, got.String())
		}
	}
}
