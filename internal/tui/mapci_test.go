package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

func ciChecks(verdict string, c foreman.SnapshotChecks) *foreman.SnapshotPR {
	return &foreman.SnapshotPR{PR: 53, Head: "abc", State: "open", Verdict: verdict, Checks: c, Seen: draftNow}
}

// inCI has the lane of an item idle since it pushed abc four minutes ago, with p read since.
func inCI(m Model, id string, p *foreman.SnapshotPR) Model {
	f := m.facts[id]
	f.step, f.failed, f.pathKnown, f.inTurn, f.latest = stepCI, false, true, false, "Pushed the branch"
	f.head, f.pushed = "abc", m.now().Add(-4*time.Minute)
	if p != nil && (p.Verdict == verdictRed || p.Verdict == verdictNoStart || p.Verdict == verdictDeadline) {
		f.failed = true
	}
	m.facts[id] = f
	for g := range m.v.Groups {
		items := append([]view.Item(nil), m.v.Groups[g].Items...)
		for i := range items {
			if items[i].ID == id {
				items[i].PR = p
			}
		}
		m.v.Groups[g].Items = items
	}
	return m
}

func TestTheCardSaysWhereItsCIIs(t *testing.T) {
	old := ciChecks("pending", foreman.SnapshotChecks{Counted: 6, Passed: 3})
	old.Seen = draftNow.Add(-12 * time.Minute)
	never := ciChecks(verdictRed, foreman.SnapshotChecks{Counted: 6, Failing: []string{"lint"}})
	never.Reason = watch.DidNotRun + "no runner (lint)"
	conflict := ciChecks(verdictRed, foreman.SnapshotChecks{})
	conflict.Reason = "#53 conflicts with main; checks may not run until it is resolved"
	other := ciChecks(verdictGreen, foreman.SnapshotChecks{Counted: 6, Passed: 6})
	other.Head = "before"
	for name, c := range map[string]struct {
		pr   *foreman.SnapshotPR
		want string
		runs bool
	}{
		"a count":            {ciChecks("pending", foreman.SnapshotChecks{Counted: 6, Passed: 3, NotStarted: []string{"e2e"}}), "CI running  3 of 6  4m", true},
		"not read":           {nil, "CI running  4m", true},
		"another commit's":   {other, "CI running  4m", true},
		"an old reading":     {old, "CI running  3 of 6  seen 12m ago", false},
		"no check yet":       {ciChecks("pending", foreman.SnapshotChecks{}), "CI not started yet", false},
		"all queued":         {ciChecks("pending", foreman.SnapshotChecks{Counted: 2, NotStarted: []string{"a", "b"}}), "CI not started yet", false},
		"never started":      {ciChecks(verdictNoStart, foreman.SnapshotChecks{Counted: 2, NotStarted: []string{"a", "b"}}), "CI never started", false},
		"refused by GitHub":  {never, "CI did not run", false},
		"passed":             {ciChecks(verdictGreen, foreman.SnapshotChecks{Counted: 6, Passed: 6}), "CI passed  6 of 6", false},
		"failed":             {ciChecks(verdictRed, foreman.SnapshotChecks{Counted: 6, Passed: 2, Failing: []string{"lint", "test"}}), "CI failed  lint, test", false},
		"in conflict":        {conflict, "#53 conflicts with main", false},
		"past its deadline":  {ciChecks(verdictDeadline, foreman.SnapshotChecks{Counted: 6, Passed: 5}), "CI not done in time  5 of 6", false},
		"an escape sequence": {ciChecks(verdictRed, foreman.SnapshotChecks{Counted: 1, Failing: []string{"li\x1b[31mnt"}}), "CI failed  lint", false},
	} {
		m := inCI(mapOn(t, 200, 50, draftView()), "PVTI_44", c.pr)
		it := m.viewItem("PVTI_44")
		if got := m.cardNow(it, mapChecks, 60, 1).s; got != "☁ "+c.want {
			t.Errorf("%s: %q, not %q", name, got, c.want)
		}
		if got := m.workOn(it) == workCI; got != c.runs {
			t.Errorf("%s: at work is %v", name, got)
		}
	}
}

func TestCIIsOnTheCardAtEveryLevel(t *testing.T) {
	p := ciChecks("pending", foreman.SnapshotChecks{Counted: 6, Passed: 3})
	for _, w := range []int{104, 160, 200} {
		has(t, plain(inCI(mapOn(t, w, 50, draftView()), "PVTI_44", p)), []string{"CI running"}, nil)
	}
	m := inCI(mapOn(t, 200, 50, draftView()), "PVTI_44", p)
	has(t, plain(m), []string{"CI running  3 of 6", "Running the local verify"}, nil)
	large := press(m, "+")
	has(t, cardText(t, large, "PVTI_44"), []string{"CI running  3 of 6  4m", "3 of 6"}, []string{"Waiting for CI"})
	has(t, plain(press(large, "+")), []string{"CI running", "3 of 6"}, nil)

	lines := press(m, "-")
	for lines.chart.zoom != zoomLines {
		lines = press(lines, "-")
	}
	has(t, plain(lines), []string{"\u25d0 #44", "\u25cf #41"}, []string{"CI running"})
}

// The narrowest card holds the count, and a name that does not fit is left out, not cut.
func TestCIFitsItsLines(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	c := ciNow{state: ciRuns, passed: 3, counted: 6, since: draftNow.Add(-4 * time.Minute)}
	failed := ciNow{state: ciFailed, failing: []string{"build on an old system", "lint"}}
	old := c
	old.seen = draftNow.Add(-time.Hour)
	for _, x := range []struct {
		c    ciNow
		w, n int
		want string
	}{
		{c, mapMinCard - 5, 1, "CI running 3 of 6"}, {c, 10, 1, "CI running"}, {c, 22, 1, "CI running  3 of 6  4m"},
		{old, 26, 1, "☁ CI running  seen 1h ago"},
		{failed, 60, 1, "☁ CI failed  build on an old system, lint"}, {failed, 36, 1, "CI failed  build on an old system +1"},
		{failed, 23, 1, "☁ CI failed  2 checks"}, {failed, 10, 1, "CI failed"},
	} {
		if got := x.c.says(m, x.w, x.n).s; got != x.want {
			t.Errorf("%d cells: %q, not %q", x.w, got, x.want)
		}
	}
}

// What asks the operator keeps its words and its orange, and CI has a line of its own.
func TestCIRunsBesideAQuestion(t *testing.T) {
	m := inCI(mapOn(t, 200, 50, draftView()), "PVTI_42", ciChecks("pending", foreman.SnapshotChecks{Counted: 6, Passed: 3}))
	has(t, plain(m), []string{"Blocked: Which", "CI running  3 of 6"}, nil)
	it := m.viewItem("PVTI_42")
	if mark, _ := m.cardMarks(it, mapYou); mark.s != m.theme.Glyphs.NeedsYou {
		t.Errorf("its mark is %q", mark.s)
	}
	if m.workOn(it) != workNone {
		t.Error("it is counted as at work")
	}
	has(t, plain(inCI(mapOn(t, 200, 50, draftView()), "PVTI_42", nil)), nil, []string{"CI running"})
}

// A lane that works on its next commit says so, not what became of the last one.
func TestTheNextCommitsLaneSaysNothingOfTheLastCI(t *testing.T) {
	m := inCI(mapOn(t, 200, 50, draftView()), "PVTI_44", ciChecks(verdictRed, foreman.SnapshotChecks{Counted: 6, Failing: []string{"lint"}}))
	f := m.facts["PVTI_44"]
	f.step, f.failed, f.inTurn = stepBuilding, false, true
	m.facts["PVTI_44"] = f
	if c := m.ciOf(m.viewItem("PVTI_44")); c.state != ciNone {
		t.Errorf("%+v", c)
	}
}

func TestTheBarShowsTheChecksDone(t *testing.T) {
	m := inCI(mapOn(t, 200, 50, draftView()), "PVTI_44", ciChecks("pending", foreman.SnapshotChecks{Counted: 6, Passed: 3}))
	if share, ok := m.footBar(m.viewItem("PVTI_44")); !ok || share != 0.5 {
		t.Errorf("without motion: %v %v", share, ok)
	}
	bar := strings.Repeat("\u2581", mapCardOf(t, m, "PVTI_44").w-1)
	has(t, plain(m), []string{bar}, nil)

	still := inCI(mapOn(t, 200, 50, draftView()), "PVTI_44", ciChecks("pending", foreman.SnapshotChecks{Counted: 6, Passed: 3}))
	still.theme = themeFrom(Palette{}, PlainGlyphs())
	has(t, plain(still), []string{"===___"}, nil) // the share shows without colours

	live, _ := liveMap(t, 200, 50, running(draftView()))
	live = inCI(live, "PVTI_44", nil)
	if share, ok := live.footBar(live.viewItem("PVTI_44")); !ok || share >= 0 {
		t.Errorf("without a count: %v %v, not the light", share, ok)
	}
	live = inCI(live, "PVTI_44", ciChecks("pending", foreman.SnapshotChecks{}))
	if _, ok := live.footBar(live.viewItem("PVTI_44")); ok {
		t.Error("CI that has not started has a bar")
	}
}

func TestTheClockOfCIStartsWithItsPush(t *testing.T) {
	e := func(min int, kind, sha string) journal.Entry {
		return journal.Entry{Time: draftNow.Add(time.Duration(min) * time.Minute), Kind: kind, Fields: map[string]any{"sha": sha}}
	}
	for _, c := range []struct {
		entries []journal.Entry
		head    string
		min     int
	}{
		{[]journal.Entry{e(0, lanerec.KindClaim, ""), e(1, lanerec.KindPush, "a"), e(5, lanerec.KindCISeen, "a")}, "a", 1},
		{[]journal.Entry{e(0, lanerec.KindClaim, ""), e(1, lanerec.KindPush, "a"), e(5, lanerec.KindRebase, "b")}, "b", 5},
	} {
		if head, at := pushedLast(c.entries); head != c.head || !at.Equal(draftNow.Add(time.Duration(c.min)*time.Minute)) {
			t.Errorf("%q at %s, not %q after %d minutes", head, at, c.head, c.min)
		}
	}
	if head, _ := pushedLast([]journal.Entry{e(0, lanerec.KindPush, "a"), e(1, lanerec.KindClaim, "")}); head != "" {
		t.Errorf("a new run has the push %q of the one before", head)
	}
}

func TestAFailedStepSendsARedRing(t *testing.T) {
	m, _ := liveMap(t, 200, 50, running(draftView()))
	facts := rowsMsg{}
	for id, f := range m.facts {
		facts[id] = f
	}
	f := facts["PVTI_44"]
	f.step, f.failed, f.pathKnown = stepCI, true, true
	facts["PVTI_44"] = f
	m = send(m, facts)
	if r := m.chart.motion.rings; len(r) != 1 || r[0].kind != ringBroke {
		t.Fatalf("a step that failed: %v", r)
	}
	if m = send(m, facts); len(m.chart.motion.rings) != 1 {
		t.Error("the same failure sends another")
	}
}

// In flight the card has an outline of its own, also without colours.
func TestARammingCardHasAnOutline(t *testing.T) {
	m, at := liveMap(t, 200, 50, running(draftView()))
	m = send(m, viewMsg{v: merging("PVTI_39"), changed: true})
	*at = at.Add(ramHits - 100*time.Millisecond)
	w := mapCardOf(t, m, "PVTI_39").w
	outline := []string{"\u250f" + strings.Repeat("\u2501", w-2) + "\u2513", "\u2517" + strings.Repeat("\u2501", w-2) + "\u251b"}
	has(t, plain(m), outline, nil)
	*at = at.Add(ramFor)
	has(t, plain(m), nil, outline)
}
