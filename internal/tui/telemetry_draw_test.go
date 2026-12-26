package tui

import (
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/opbrief"
	"github.com/tidefox/gh-hyperion/internal/view"
)

func trendsOn(t *testing.T, w, h int, change func(*view.View)) Model {
	t.Helper()
	v := draftView()
	draftTrends(&v)
	if change != nil {
		change(&v)
	}
	return press(draftModel(t, w, h, v, draftOptions(t)), "T")
}

func TestQuotaHeadComparesWithThePaceToTheTarget(t *testing.T) {
	set := func(used float64) func(*view.View) {
		return func(v *view.View) {
			r := v.Trends.Quota[0].Readings
			r[len(r)-1].Used = used
		}
	}
	for used, want := range map[float64]string{0.42: "42% used, 8 points ahead of pace", 0.34: "34% used, on pace", 0.33: "33% used, 1 point behind pace"} {
		if s := plain(trendsOn(t, 160, 44, set(used))); !strings.Contains(s, want) {
			t.Errorf("%v used lacks %q:\n%s", used, want, s)
		}
	}
	// An old reading says nothing about the pace now.
	s := plain(trendsOn(t, 160, 44, func(v *view.View) { v.Trends.Quota[0].MaxAge = time.Minute }))
	if !strings.Contains(s, "42% used  read ") || strings.Contains(s, "of pace") {
		t.Errorf("a stale reading:\n%s", s)
	}
}

func TestEachPoolHasItsOwnChart(t *testing.T) {
	s := plain(trendsOn(t, 160, 80, func(v *view.View) {
		v.Trends.Quota = append(v.Trends.Quota, view.QuotaTrend{Pool: "spare"}, v.Trends.Quota[0])
		v.Trends.Quota[2].Pool = "third"
	}))
	for _, want := range []string{"Weekly quota, claude", "Weekly quota, spare", "Weekly quota, third", "no reading of this week's quota"} {
		if !strings.Contains(s, want) {
			t.Errorf("lacks %q:\n%s", want, s)
		}
	}
	if n := strings.Count(s, "resets Sat 22:00"); n != 2 {
		t.Errorf("%d charts, want 2:\n%s", n, s)
	}
}

func TestLateInTheWeekTheResetIsStillSaid(t *testing.T) {
	for _, w := range []int{160, 80, 60} {
		s := plain(trendsOn(t, w, 60, func(v *view.View) {
			q := &v.Trends.Quota[0]
			q.Start, q.Reset = q.Start.AddDate(0, 0, -4), q.Reset.AddDate(0, 0, -4).Add(2*time.Hour)
		}))
		if !strings.Contains(s, "resets ") || !strings.Contains(s, "now") {
			t.Errorf("%d columns:\n%s", w, s)
		}
	}
}

func TestDaysKeyCutsTheTrends(t *testing.T) {
	m := trendsOn(t, 160, 44, func(v *view.View) { v.Trends.Cost[7].Last = draftNow.AddDate(0, 0, -3) })
	if s := plain(m); !strings.Contains(s, "Search by colour") || strings.Contains(s, "last 7 days") {
		t.Fatalf("seven days:\n%s", s)
	}
	m = press(m, "2")
	s := plain(m)
	if strings.Contains(s, "#44 Search by colour") || !strings.Contains(s, "last 2 days") {
		t.Errorf("two days:\n%s", s)
	}
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, "Merged  ") && !strings.Contains(l, "█ ▅     ") {
			t.Errorf("the trend is not two cells: %q", l)
		}
	}
	if s := plain(press(m, "1")); !strings.Contains(s, "last 1 day") {
		t.Errorf("one day:\n%s", s)
	}
	if s := plain(press(m, "7")); !strings.Contains(s, "Search by colour") || regexp.MustCompile(`last \d day`).MatchString(s) {
		t.Errorf("back to seven:\n%s", s)
	}
}

func TestEnterOpensTheLaneOfTheChosenEvent(t *testing.T) {
	m := trendsOn(t, 160, 44, nil)
	// With none chosen it is the newest event's.
	if o := press(m, "enter"); o.trends.open || o.pane.log == nil || o.pane.log.item != "PVTI_41" || !o.pane.focus {
		t.Errorf("enter opened something else:\n%s", plain(o))
	}
	third := press(m, "down", "down", "down")
	if o := press(third, "enter"); o.pane.log == nil || o.pane.log.item != "PVTI_44" {
		t.Errorf("the third event opened something else:\n%s", plain(o))
	}
	// A new event comes in above: the choice stays on the event, not on its place.
	v := third.v
	v.Events = append([]view.Event{{Event: opbrief.Event{Time: draftNow, Item: "PVTI_39", Kind: view.EventPushed}}}, v.Events...)
	if o := press(send(third, viewMsg{v: v, changed: true}), "enter"); o.pane.log == nil || o.pane.log.item != "PVTI_44" {
		t.Errorf("a new event moved the choice:\n%s", plain(o))
	}
	// A merged item is on the board only.
	if o := press(m, "down", "down", "down", "down", "down", "down", "enter"); !o.board || selectedID(t, o) != "PVTI_38" {
		t.Errorf("the merged item:\n%s", plain(o))
	}
	gone := trendsOn(t, 160, 44, func(v *view.View) { v.Events[0].Item = "PVTI_gone" })
	if o := press(gone, "enter"); !o.trends.open || !strings.Contains(plain(o), "no card on the board") {
		t.Errorf("an item that is gone:\n%s", plain(o))
	}
}

func TestClickOnAnEventOpensIt(t *testing.T) {
	m := trendsOn(t, 160, 44, nil)
	m.View()
	for n := 0; n < 200 && m.zone.Get(eventID(4)).IsZero(); n++ {
		time.Sleep(time.Millisecond)
	}
	z := m.zone.Get(eventID(4))
	if z.IsZero() {
		t.Fatal("no zone for the fourth event")
	}
	if m = send(m, leftClick(z.StartX+2, z.StartY)); m.trends.open || m.pane.log == nil || m.pane.log.item != "PVTI_42" {
		t.Errorf("the click opened something else:\n%s", plain(m))
	}
}

func TestAShortScreenScrollsToTheEvents(t *testing.T) {
	t.Parallel()
	m := trendsOn(t, 80, 24, nil)
	for range 200 {
		m = press(m, "down")
	}
	if n := m.chosen(); n != len(m.v.Events) || !strings.Contains(plain(m), "#37 merged") {
		t.Errorf("chose event %d of %d:\n%s", n, len(m.v.Events), plain(m))
	}
	for range 200 {
		m = press(m, "up")
	}
	if m.chosen() != 0 || m.trends.top != 0 {
		t.Errorf("up did not go back: event %d, line %d", m.chosen(), m.trends.top)
	}
	if m = send(m, tea.MouseWheelMsg{X: 3, Y: 5, Button: tea.MouseWheelDown}); m.trends.top != 1 {
		t.Errorf("the wheel scrolled to line %d", m.trends.top)
	}
}

func TestEveryEventIsASentence(t *testing.T) {
	m := trendsOn(t, 160, 44, nil)
	say := func(e opbrief.Event) string {
		e.Item = "PVTI_44"
		m.v.Events = []view.Event{{Event: e}}
		_, s := m.eventWords(0)
		return s
	}
	for _, c := range []struct {
		e    opbrief.Event
		want string
	}{
		{opbrief.Event{Kind: opbrief.Claimed}, "claimed by lane 2"},
		{opbrief.Event{Kind: opbrief.Claimed, Detail: "operator-run"}, "claimed by you"},
		{opbrief.Event{Kind: view.EventWoken, Detail: "ci_failed", Wake: 2}, "failed CI, woken twice"},
		{opbrief.Event{Kind: view.EventWoken, Detail: "conflict", Wake: 1}, "conflicts with its base, woken once"},
		{opbrief.Event{Kind: view.EventWoken, Detail: "pre_pr_failed", Wake: 3}, "had pre pr failed, woken 3 times"},
		{opbrief.Event{Kind: view.EventPushed, PR: 52}, "pushed to PR #52"},
		{opbrief.Event{Kind: view.EventStopped, Detail: "Ready"}, "stopped by you, back to Ready"},
		{opbrief.Event{Kind: opbrief.Failed, Detail: "push: no\x1b[2J\nroute"}, "failed: push: no route"},
		{opbrief.Event{Kind: "new-kind", Detail: "why"}, "new kind: why"},
	} {
		if got := say(c.e); got != c.want {
			t.Errorf("%+v says %q, want %q", c.e, got, c.want)
		}
	}
	// An item claimed again: the slot is only known of the claim that holds it.
	m.v.Events = []view.Event{{Event: opbrief.Event{Item: "PVTI_44", Kind: opbrief.Claimed}}, {Event: opbrief.Event{Item: "PVTI_44", Kind: opbrief.Claimed}}}
	if _, s := m.eventWords(1); s != "claimed by a lane" {
		t.Errorf("an earlier claim says %q", s)
	}
}

// The risk: a failure that only its colour tells from the work around it.
func TestLaneBarsReadWithoutColour(t *testing.T) {
	v := draftView()
	draftTrends(&v)
	o := draftOptions(t)
	o.Theme = themeFrom(Palette{}, NerdGlyphs())
	s := plain(press(draftModel(t, 160, 44, v, o), "T"))
	for _, want := range []string{"+++++++++++xx+++++", "====!!!!"} {
		if !strings.Contains(s, want) {
			t.Errorf("lacks %q:\n%s", want, s)
		}
	}
}
