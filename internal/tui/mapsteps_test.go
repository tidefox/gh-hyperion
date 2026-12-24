package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

func titles(steps []laneStep) []string {
	var out []string
	for _, s := range steps {
		out = append(out, s.title)
	}
	return out
}

func TestALanesStreamIsAFewSteps(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	steps := m.stepsOf(m.viewItem("PVTI_41"))
	want := []string{"Wrote total_test.go", "go test ./internal/cart", "Read 6 files", "Edited total.go", "go test ./internal/cart", "Committed", "Local verify"}
	if got := titles(steps); !slices.Equal(got, want) {
		t.Fatalf("the steps are %q", got)
	}
	for i, state := range []stepState{stepDid, stepBroke, stepDid, stepDid, stepDid, stepDid, stepRuns} {
		if steps[i].state != state {
			t.Errorf("%s: state %d, not %d", steps[i].title, steps[i].state, state)
		}
	}
	for i, note := range map[int]string{1: "2 failed, as expected", 3: "+5 −1", 4: "14 passed", 5: "fix(cart): keep a total at zero or above"} {
		if steps[i].note != note {
			t.Errorf("%s: %q, not %q", steps[i].title, steps[i].note, note)
		}
	}
}

func TestStepsOfOneKindInARowAreOne(t *testing.T) {
	read := func(p string) LaneBlock {
		return LaneBlock{Kind: BlockTool, Tool: "Read", Status: ToolOK, path: p, Text: p}
	}
	edit := func(p, status string) LaneBlock {
		return LaneBlock{Kind: BlockTool, Tool: "Edit", Status: status, path: p, Added: 2, Removed: 1}
	}
	bash := func(line, status string) LaneBlock {
		return LaneBlock{Kind: BlockTool, Tool: "Bash", Status: status, Text: line, command: &shell{line, view.ParseCommand(line)}}
	}
	r := newStepReader(NewTheme(PlainGlyphs()), "/w", "make check")
	for _, c := range []struct {
		name   string
		blocks []LaneBlock
		want   []string
	}{
		{"the claim, thoughts and words are none", []LaneBlock{{Kind: BlockTurn, Text: "claim"}, {Kind: BlockThink}, {Kind: BlockText, Text: "Hello"}}, nil},
		{"words do not end a run", []LaneBlock{read("/w/a.go"), {Kind: BlockText, Text: "Now b"}, read("/w/b.go")}, []string{"Read 2 files"}},
		{"edits of one file name it", []LaneBlock{edit("/w/a.go", ToolOK), edit("/w/a.go", ToolOK)}, []string{"Edited a.go"}},
		{"edits of two count them", []LaneBlock{edit("/w/a.go", ToolOK), edit("/w/b.go", ToolOK)}, []string{"Edited 2 files"}},
		{"a refused edit stands alone", []LaneBlock{edit("/w/a.go", ToolOK), edit("/w/b.go", ToolDenied)}, []string{"Edited a.go", "Edit b.go"}},
		{"git add is none", []LaneBlock{bash("git add -A", ToolOK)}, nil},
		{"a woken turn is one", []LaneBlock{{Kind: BlockTurn, Text: "ci_failed"}}, []string{"Woken"}},
		{"the verify is named", []LaneBlock{bash("make check", ToolOK)}, []string{"Local verify"}},
		{"a command's name has no escape sequence", []LaneBlock{bash("go test ./a\x1b[31mb", ToolOK)}, []string{"go test ./ab"}},
	} {
		if got := titles(r.steps(c.blocks)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, not %q", c.name, got, c.want)
		}
	}
}

func TestTheLastStepIsWhatTheLaneWaitsFor(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	last := func(it view.Item) laneStep { s := m.stepsOf(it); return s[len(s)-1] }
	if s := last(m.viewItem("PVTI_42")); s.state != stepAsks || s.title != "Blocked: asked you" || !strings.HasPrefix(s.note, "Which rounding rule") {
		t.Errorf("a lane that asks: %+v", s)
	}
	if s := last(m.viewItem("PVTI_39")); s.state != stepAsks || s.title != "Review" {
		t.Errorf("a lane that waits for the approval: %+v", s)
	}
	it := m.viewItem("PVTI_44")
	it.PR = &foreman.SnapshotPR{Checks: foreman.SnapshotChecks{Counted: 6, Passed: 4}}
	f := m.facts[it.ID]
	f.step, f.pathKnown = stepCI, true
	m.facts[it.ID] = f
	if s := last(it); s.state != stepRuns || s.title != "CI running" || s.note != "4 of 6" {
		t.Errorf("a lane in CI: %+v", s)
	}
	f.failed = true
	it.PR.Checks.Failing = []string{"lint"}
	m.facts[it.ID] = f
	if s := last(it); s.state != stepBroke || s.title != "CI failed" || s.note != "lint" {
		t.Errorf("a lane whose CI failed: %+v", s)
	}
}

func TestALongTrackSaysHowManyStepsCameBefore(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	f := m.facts["PVTI_44"]
	f.steps = nil
	for range 20 {
		f.steps = append(f.steps, laneStep{title: "Read 1 file"})
	}
	m.facts["PVTI_44"] = f
	c := mapCardOf(t, press(m, "+", "+"), "PVTI_44")
	if len(c.steps) != mapSteps || c.steps[0].title != "14 earlier steps" {
		t.Errorf("%d steps, the first %q", len(c.steps), c.steps[0].title)
	}
}

func TestWhatEachLaneDoesNowIsInOneColumn(t *testing.T) {
	m := press(mapOn(t, 160, 44, draftView()), "+", "+")
	ends := map[int]bool{}
	for _, c := range m.mapLaid(m.mainWidth()).cards {
		if c.steps != nil {
			ends[c.x+c.w] = true
		}
	}
	if len(ends) != 1 {
		t.Errorf("the tracks end at %v", ends)
	}
	// A lane with one step has its whole name.
	has(t, plain(m), []string{"Fix empty cart crash", "What each lane did"}, nil)
}

func TestThePanelListsTheLatestSteps(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	m.chart.sel = "PVTI_41"
	it := m.viewItem("PVTI_41")
	got := panel(m)
	has(t, got, []string{"Latest steps", "Edited total.go", "Local verify"}, []string{"Wrote total_test.go"})
	it.Contract = &foreman.SnapshotContract{Goal: "A total is never below zero"}
	m.v.Groups[1].Items[0] = it
	if got = panel(m); !strings.Contains(got, "A total is never below zero") {
		t.Errorf("no goal:\n%s", got)
	}
	// The other panels are as they were.
	if other := press(m, "M"); strings.Contains(plain(other), "Latest steps") {
		t.Error("the lane list's panel has the steps")
	}
}

func TestAStepsTime(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	for want, s := range map[string]laneStep{"": {took: 400 * time.Millisecond}, "2.1s": {took: 2100 * time.Millisecond}, "0:38": {began: draftNow.Add(-38 * time.Second)}} {
		if got := m.stepTime(s); got != want {
			t.Errorf("%+v took %q, not %q", s, got, want)
		}
	}
}
