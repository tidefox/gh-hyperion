package tui

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

var update = flag.Bool("update", false, "rewrite the golden screens")

func windowPools() []PacePool {
	return []PacePool{{
		Name: "main", Harness: "claude", MaxAge: 15 * time.Minute,
		Readings: []PaceReading{
			{Window: "five_hour", Short: true, Period: 5 * time.Hour, Used: 0.34, Age: time.Minute, ResetsAt: testNow.Add(2 * time.Hour)},
			{Window: "seven_day", Period: 7 * 24 * time.Hour, Used: 0.71, Age: time.Minute, ResetsAt: testNow.Add(84 * time.Hour)},
		},
	}}
}

func windowView() view.View {
	v := sidebarView()
	v.BaseCI = view.BaseCI{Branch: "main", Verdict: foreman.BaseCIPassing, Seen: testNow.Add(-time.Minute)}
	v.Lanes = []view.Lane{v.Lanes[0], {Slot: "1", Item: "PVTI_n1"}, {Slot: "3", Item: "PVTI_w2"}}
	return v
}

// windowOn is a Model at w x h over windowView, with a headless lane's stream and the pools
// read, and PVTI_w1 selected.
func windowOn(t *testing.T, w, h int, pools []PacePool) Model {
	t.Helper()
	jr, _ := streamState(t, lanerec.RunnerHeadless)
	appendStream(t, jr, lines(lineTurn,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"## Plan\n\n- add the sizes to the widget list\n- run the tests"}]}}`,
		lineCall, lineOK,
		`{"type":"result","stop_reason":"end_turn","total_cost_usd":0.5,"usage":{"input_tokens":2,"cache_creation_input_tokens":30,"cache_read_input_tokens":40,"output_tokens":5}}`))
	m := New(Options{
		Theme: NewTheme(PlainGlyphs()), Now: func() time.Time { return testNow },
		Lanes: LaneLogs(jr.Root, "acme-widgets"), Getenv: func(string) string { return "" },
		Pace: func(time.Time) ([]PacePool, error) { return pools, nil },
	})
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: w, Height: h})
	next, cmd := m.Update(viewMsg{v: windowView(), changed: true})
	m = run(next.(Model), cmd) // the conversation and the list's lines
	m = run(m, m.readQuota())
	m = press(m, "g")
	for range 3 { // down to PVTI_w1, delivering what the conversation reads
		next, cmd := m.Update(keyMsg("down"))
		m = run(next.(Model), cmd)
	}
	if got := selectedID(t, m); got != streamItem {
		t.Fatalf("selected %q", got)
	}
	return m
}

func TestGoldenScreens(t *testing.T) {
	for _, w := range []int{160, 120, 80} {
		var got strings.Builder
		for _, l := range strings.Split(plain(windowOn(t, w, 24, windowPools())), "\n") {
			got.WriteString(strings.TrimRight(l, " ") + "\n")
		}
		path := filepath.Join("testdata", fmt.Sprintf("window_%d.txt", w))
		if *update {
			if err := os.MkdirAll("testdata", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(got.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Error(err) // and the screen is printed below
		}
		if got.String() != string(want) {
			t.Errorf("%d columns differ from %s:\n%s", w, path, got.String())
		}
	}
}

func topOf(m Model) string { return strings.Split(plain(m), "\n")[0] }

func footOf(m Model) string {
	l := strings.Split(plain(m), "\n")
	return l[len(l)-1]
}

func escKey() tea.KeyPressMsg   { return keyMsg("esc") }
func enterKey() tea.KeyPressMsg { return keyMsg("enter") }

// act presses k and delivers what the UI then reads.
func deliver(m Model, k tea.KeyPressMsg) Model {
	next, cmd := m.Update(k)
	return run(next.(Model), cmd)
}

// The risk: a figure that is not known, or is old, drawn as if it were current.
func TestTopLineLeavesOutTheUnknownAndAgesTheOld(t *testing.T) {
	pools := windowPools()
	pools[0].Readings[0] = PaceReading{Window: "five_hour", Short: true, Missing: true}
	// An off pool's missing reading loses its flag, not its lack of a reset time.
	pools[0].Readings = append(pools[0].Readings, PaceReading{Window: "seven_day", Used: 0})
	pools[0].Readings[1].Age = time.Hour
	m := windowOn(t, 160, 24, pools)
	top := topOf(m)
	if strings.Contains(top, "5h") || strings.Count(top, "week ") != 1 {
		t.Errorf("an unknown use is drawn: %q", top)
	}
	if !strings.Contains(top, "71% 60m old") && !strings.Contains(top, "71% 1h old") {
		t.Errorf("an old reading has no age: %q", top)
	}

	v := windowView()
	v.BaseCI = view.BaseCI{Verdict: foreman.BaseCIUnknown}
	if top = topOf(send(m, viewMsg{v: v, changed: true})); strings.Contains(top, "main ") {
		t.Errorf("an unknown CI is drawn: %q", top)
	}
	v.BaseCI = view.BaseCI{Branch: "main", Verdict: foreman.BaseCIFailing, Seen: testNow.Add(-20 * time.Minute)}
	if top = topOf(send(m, viewMsg{v: v, changed: true})); !strings.Contains(top, "main FAIL 20m old") {
		t.Errorf("an old CI verdict: %q", top)
	}
	none := send(m, viewMsg{v: view.View{Project: "acme-widgets", Groups: windowView().Groups}, changed: true})
	if top = topOf(none); strings.Contains(top, "lanes") || strings.Contains(top, "need") {
		t.Errorf("counts with no snapshot: %q", top)
	}
}

// The mark stands where an even pace to the pool's target is: half the week gone, for a target of
// 80%, is the fifth and last cell of twelve before it. A narrow line gives the bars up.
func TestQuotaMarkIsAtEvenPace(t *testing.T) {
	pools := windowPools()
	pools[0].Target = 0.8
	m := windowOn(t, 160, 24, pools)
	if top := topOf(m); !strings.Contains(top, "5h ###..... 34%    week #####|###... 71%") {
		t.Errorf("top line %q", top)
	}
	if top := topOf(send(m, tea.WindowSizeMsg{Width: 80, Height: 24})); strings.Contains(top, "week") || !strings.Contains(top, "1 needs you") {
		t.Errorf("a narrow top line has the bars, or lost the count: %q", top)
	}
}

func TestThreeWidths(t *testing.T) {
	// On screen: the list, the conversation, the telemetry.
	shows := func(m Model) [3]bool {
		s := plain(m)
		return [3]bool{hasHeader(s, "Needs you", 1), strings.Contains(s, "tokens 2 in"), strings.Contains(s, "Pull request")}
	}
	for _, c := range []struct {
		w    int
		want [3]bool
	}{
		{160, [3]bool{true, true, true}},
		{159, [3]bool{true, true, false}},
		{120, [3]bool{true, true, false}},
		{119, [3]bool{true, false, false}},
	} {
		if got := shows(windowOn(t, c.w, 30, nil)); got != c.want {
			t.Errorf("%d columns show %v, want %v", c.w, got, c.want)
		}
	}
	m := press(windowOn(t, 120, 30, nil), "t")
	if got := shows(m); got != [3]bool{true, false, true} {
		t.Errorf("t at 120: %v\n%s", got, plain(m))
	}
	// One at a time: into the conversation, the telemetry over it, and esc back twice.
	m = deliver(windowOn(t, 80, 30, nil), enterKey())
	if got := shows(m); got != [3]bool{false, true, false} {
		t.Fatalf("enter at 80: %v\n%s", got, plain(m))
	}
	m = press(m, "t")
	if got := shows(m); got != [3]bool{false, false, true} {
		t.Errorf("t over the conversation: %v\n%s", got, plain(m))
	}
	m = deliver(m, escKey())
	if got := shows(m); got != [3]bool{false, true, false} {
		t.Errorf("first esc: %v\n%s", got, plain(m))
	}
	m = deliver(m, escKey())
	if got := shows(m); got != [3]bool{true, false, false} {
		t.Errorf("second esc: %v\n%s", got, plain(m))
	}
}

// Where no conversation is beside the list: at one column, and with no lanes to read.
func TestUnbuiltKeysDoNothingAndAreNotHinted(t *testing.T) {
	for _, w := range []int{80, 160} {
		m := windowOn(t, w, 30, nil)
		if w == 160 {
			m = selectItem(t, start(t, w, 30, windowView()), "PVTI_w1")
		}
		before := plain(m)
		for _, k := range []string{"v", "d", "o"} {
			next, cmd := m.Update(keyMsg(k))
			if cmd != nil || plain(next.(Model)) != before {
				t.Errorf("%d columns: %q did something:\n%s", w, k, plain(next.(Model)))
			}
		}
		help := press(m, "?")
		for _, b := range help.bindings() {
			switch b.act {
			case actDetail, actDiff, actHarness:
				t.Errorf("%q is hinted", b.keys)
			}
		}
		out := plain(help)
		for _, want := range []string{"keys here", "next needing you", "telemetry", "q ctrl+c", "close"} {
			if !strings.Contains(out, want) {
				t.Errorf("%d columns: ? lacks %q:\n%s", w, want, out)
			}
		}
		for _, not := range []string{"detail", "diff", "harness"} {
			if strings.Contains(out, not) {
				t.Errorf("? offers %q:\n%s", not, out)
			}
		}
		if got := plain(press(help, "?")); got != before {
			t.Errorf("? did not close:\n%s", got)
		}
	}
}

func TestNGoesToTheNextItemThatNeedsYouFromAnyView(t *testing.T) {
	v := boardView()
	second := view.Item{ID: "PVTI_n2", Ref: "acme/widgets#16", Title: "fix: widget lid", Status: "Needs you"}
	v.Groups[0].Items = append(v.Groups[0].Items, second)
	v.Columns[4].Items = v.Groups[0].Items
	m := press(start(t, 80, 24, v), "down", "enter") // fold nothing: an item row
	m = press(m, "g", "enter")                       // fold Needs you
	if got := selectedID(t, press(m, "n")); got != "PVTI_n1" {
		t.Errorf("from a folded group: %q", got)
	}
	m = press(m, "n", "n")
	if got := selectedID(t, m); got != "PVTI_n2" {
		t.Errorf("the second: %q", got)
	}
	if got := selectedID(t, press(m, "n")); got != "PVTI_n1" {
		t.Errorf("after the last: %q", got)
	}
	for name, from := range map[string]Model{
		"board":     press(start(t, 80, 24, v), "b"),
		"telemetry": press(start(t, 80, 24, v), "t"),
		"help":      press(start(t, 80, 24, v), "?"),
		"pacing":    press(start(t, 80, 24, v), "p"),
	} {
		got := press(from, "n")
		if id := selectedID(t, got); id != "PVTI_n1" || got.overlay() != nil || got.swapped() || got.board != (name == "board") {
			t.Errorf("from %s: %q\n%s", name, id, plain(got))
		}
	}
	// In the palette n is typed, or refuses the command: it must not move.
	got := press(send(press(start(t, 80, 24, v), "down"), ctrlP), "n")
	if got.palette.filter != "n" || selectedID(t, got) != "PVTI_n1" {
		t.Errorf("n in the palette: %+v", got.palette)
	}
}

func TestFooterKeepsWholeHints(t *testing.T) {
	m := windowOn(t, 40, 24, nil)
	if foot := strings.TrimRight(footOf(m), " "); strings.HasSuffix(foot, "~") || !strings.HasPrefix(foot, " up/down ") {
		t.Errorf("footer %q", foot)
	}
}
