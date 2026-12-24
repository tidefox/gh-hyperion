package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// inkAt is the first cell of the nth place on screen where the text stands, from 1.
func inkAt(t *testing.T, m Model, text string, nth int) cell {
	t.Helper()
	rows := screenCells(t, screenOf(m), m.w, m.h)
	for _, row := range rows {
		for x := range row {
			var b strings.Builder
			for i := x; i < len(row) && b.Len() < len(text); i++ {
				b.WriteString(row[i].ch)
			}
			if b.String() != text {
				continue
			}
			if nth--; nth == 0 {
				return row[x]
			}
		}
	}
	t.Fatalf("no %q on screen:\n%s", text, plain(m))
	return cell{}
}

// wantInk checks the colour, weight and surface of a text; an empty surface is any.
func wantInk(t *testing.T, m Model, text, fg string, bold bool, bg string) {
	t.Helper()
	if c := inkAt(t, m, text, 1); c.fg != fg || c.bold != bold || bg != "" && c.bg != bg {
		t.Errorf("%q is %s, want %s, bold %v, on %q", text, c, fg, bold, bg)
	}
}

func textOf(segs []seg) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteString(s.s)
	}
	return b.String()
}

func TestWhatAnItemWantsOfTheOperator(t *testing.T) {
	green := &foreman.SnapshotPR{PR: 7, State: "open", Verdict: verdictGreen, Checks: foreman.SnapshotChecks{Counted: 2, Passed: 2}}
	running := &foreman.SnapshotPR{PR: 7, State: "open", Verdict: "pending", Checks: foreman.SnapshotChecks{Counted: 2, Passed: 1}}
	for name, c := range map[string]struct {
		it   view.Item
		f    laneFacts
		want need
	}{
		"a question":                {view.Item{Status: "Needs you", Waits: "ruling: a or b?"}, laneFacts{}, needBlocked},
		"a failure":                 {view.Item{Status: "Needs you", Waits: "verify_failed: no disk"}, laneFacts{}, needBlocked},
		"no reason known":           {view.Item{Status: "Needs you"}, laneFacts{}, needBlocked},
		"a gate":                    {view.Item{Status: "Needs you", Waits: "gate: a human gate holds it"}, laneFacts{}, needReview},
		"moved there at the review": {view.Item{Status: "Needs you"}, laneFacts{pathKnown: true, step: stepApproval}, needReview},
		"a question at the review":  {view.Item{Status: "Needs you", Waits: "ruling: a?"}, laneFacts{pathKnown: true, step: stepApproval}, needBlocked},
		"green, in review":          {view.Item{Status: "In review", PR: green}, laneFacts{}, needReview},
		"green, not moved yet":      {view.Item{Status: "In progress", PR: green}, laneFacts{pathKnown: true, step: stepApproval}, needReview},
		"CI still runs":             {view.Item{Status: "In review", PR: running}, laneFacts{pathKnown: true, step: stepCI}, needNone},
		"at work":                   {view.Item{Status: "In progress"}, laneFacts{pathKnown: true, step: stepBuilding}, needNone},
		"merged":                    {view.Item{Status: "Done", PR: green}, laneFacts{pathKnown: true, step: stepApproval}, needNone},
	} {
		m := mapOn(t, 160, 44, draftView())
		c.it.ID = "PVTI_x"
		m.facts[c.it.ID] = c.f
		if got := m.needOf(c.it); got != c.want {
			t.Errorf("%s: %q, want %q", name, got.word(), c.want.word())
		}
	}
}

// One word and one look for each, on every view: Blocked bold on its surface, Review quiet.
func TestBlockedAndReviewAreSaidOnEveryView(t *testing.T) {
	m := surfaced(t, 160, 44)
	views := map[string]Model{"map": press(m, "M"), "lanes": m, "board": press(m, "b")}
	reviews := map[string]string{"map": "Review PR #52", "lanes": "Review: approve PR #52", "board": "Review: approve PR #52"}
	for name, m := range views {
		has(t, plain(m), []string{"◆ 1 blocked", "◇ 1 review", "Blocked: Which", reviews[name]}, []string{"need you", "Asks:"})
		wantInk(t, m, reviews[name], "orange", false, "")
		// In the top line it is a filled chip.
		wantInk(t, m, "1 blocked", "background", true, "orange")
	}
	// On the map and the board only the blocked card has the loud surface.
	for _, name := range []string{"map", "board"} {
		wantInk(t, press(views[name], "right"), "Blocked: Which", "orange", true, "needs-you-surface")
		if c := inkAt(t, views[name], reviews[name], 1); c.bg == "needs-you-surface" {
			t.Errorf("%s: a review is as loud as a block", name)
		}
	}
	has(t, plain(views["map"]), []string{"1 blocked, 1 to review"}, nil)
}

func TestAConversationsCardSaysWhichNeedItIs(t *testing.T) {
	m := draftOpen(t, surfaced(t, 160, 44), "PVTI_42")
	has(t, plain(m), []string{"◆ Blocked  Which rounding rule"}, nil)
	m = draftOpen(t, surfaced(t, 160, 44), "PVTI_39")
	has(t, plain(m), []string{"◇ Review"}, nil)
}

func TestNeedsAreToldWithoutColour(t *testing.T) {
	has(t, plain(press(start(t, 160, 44, draftView()), "b")), []string{"! 1 blocked", "? 1 review", "! Blocked: Which", "? Review: approve PR #52"}, nil)
}

// A green pull request is to review, also before the board has it in Needs you. It is not an alarm:
// that stays the View's group.
func TestAGreenLaneIsToReviewButNoAlarm(t *testing.T) {
	v := draftView()
	crash := v.Groups[0].Items[1]
	crash.Status, crash.Waits, crash.From = "In review", "", ""
	v.Groups[0].Items, v.Groups[2].Items = v.Groups[0].Items[:1], []view.Item{crash}
	m := start(t, 160, 44, v)
	ids := func(items []view.Item) (out []string) {
		for _, it := range items {
			out = append(out, it.ID)
		}
		return out
	}
	if got := ids(m.needing()); !slices.Equal(got, []string{"PVTI_42", "PVTI_39"}) {
		t.Errorf("to answer: %v", got)
	}
	if got := ids(m.needsYou()); !slices.Equal(got, []string{"PVTI_42"}) {
		t.Errorf("the alarms: %v", got)
	}
	out := plain(m)
	has(t, out, []string{"Review: approve PR #52"}, nil)
	if strings.Index(out, "Fix empty cart crash") > strings.Index(out, "Working ") {
		t.Errorf("the review is not among what needs the operator:\n%s", out)
	}
	// n goes to the blocked one first, then to the review.
	m = press(m, "M")
	var seen []string
	for range 2 {
		m = press(m, "n")
		seen = append(seen, selectedID(t, m))
	}
	slices.Sort(seen)
	if !slices.Equal(seen, []string{"PVTI_39", "PVTI_42"}) {
		t.Errorf("n went to %v", seen)
	}
}

func TestTheCountsFitTheirColumn(t *testing.T) {
	th := NewTheme(PlainGlyphs())
	for w, want := range map[int]string{30: "! 1 blocked  ? 2 review", 12: "! 1  ? 2"} {
		if got := textOf(th.needCounts(1, 2, w)); got != want {
			t.Errorf("%d cells: %q, want %q", w, got, want)
		}
	}
	if got := th.needCounts(0, 0, 30); got != nil {
		t.Errorf("nothing waits, and it says %q", textOf(got))
	}
}
