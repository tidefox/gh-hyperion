package tui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/view"
)

func TestTheCrewSaysAsMuchAsFits(t *testing.T) {
	th := NewTheme(PlainGlyphs())
	c := crew{"Claude Code", "Sonnet 5.6", "medium"}
	for _, x := range []struct {
		w    int
		want string
	}{{40, "Claude Code  Sonnet 5.6  medium"}, {30, "Claude Code  Sonnet 5.6"}, {20, "Sonnet 5.6  medium"}, {12, "Sonnet 5.6"}, {5, ""}} {
		var got strings.Builder
		for _, s := range c.segs(th, x.w) {
			got.WriteString(s.s)
		}
		if got.String() != x.want {
			t.Errorf("%d cells: %q, not %q", x.w, got.String(), x.want)
		}
	}
	if (crew{}).segs(th, 40) != nil {
		t.Error("nobody is somebody")
	}
}

func TestHarnessesAreNamedAsSaid(t *testing.T) {
	for id, want := range map[string]string{"claude": "Claude Code", "claude-code": "Claude Code", "agy": "Antigravity",
		"codex": "Codex", "opencode": "OpenCode", "other\x1b[31m": "other"} {
		if got := harnessName(id); got != want {
			t.Errorf("%q is %q, not %q", id, got, want)
		}
	}
}

func TestALanesCardAndPanelSayWhoWorksOnIt(t *testing.T) {
	m := mapOn(t, 200, 50, draftView())
	if n := len(regexp.MustCompile(`Claude Code( medium)? +Sonnet 5\.6`).FindAllString(plain(m), -1)); n != 4 {
		t.Errorf("%d of the four lanes' cards say who works on them:\n%s", n, plain(m))
	}
	has(t, plain(m), []string{"#41  lane 1"}, nil)
	has(t, cardText(t, press(m, "+"), "PVTI_41"), []string{"Claude Code  medium Sonnet 5.6"}, nil)

	panel := plain(m)
	h, cost := strings.Index(panel, "Harness"), strings.Index(panel, "Tokens out")
	if h < 0 || cost < h || !says(panel, "Harness", "Claude Code") || !says(panel, "Model", "Sonnet 5.6") || !says(panel, "Effort", "medium") {
		t.Errorf("the panel does not start with who works on it:\n%s", panel)
	}
}

// Where the lanes would no longer fit, their cards stay as high as they were.
func TestTheCrewsLineNeverPushesALaneOffTheScreen(t *testing.T) {
	v := draftView()
	for i := range 4 {
		v.Groups[1].Items = append(v.Groups[1].Items, draftItem(60+i, "One more lane", "In progress", "P2", "S"))
	}
	few, many := mapOn(t, 200, 50, draftView()), mapOn(t, 200, 50, v)
	a, b := mapCardOf(t, few, "PVTI_41"), mapCardOf(t, many, "PVTI_41")
	if a.h != b.h+1 {
		t.Errorf("a card is %d lines high among four lanes, %d among eight", a.h, b.h)
	}
}

// A lane whose journal does not say its harness has the one of its record.
func TestTheLanesRecordNamesTheHarness(t *testing.T) {
	m := Model{v: view.View{Lanes: []view.Lane{{Item: "a", Harness: "agy", Model: "gemini"}}}}
	if c := m.crewOf(view.Item{ID: "a", Telemetry: &view.Telemetry{Effort: "high"}}); c != (crew{"Antigravity", "gemini", "high"}) {
		t.Errorf("%+v", c)
	}
}
