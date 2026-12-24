package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The lane list and the side panel, beyond what the drawings show.

func TestShortModel(t *testing.T) {
	for id, want := range map[string]string{
		"claude-sonnet-5-6":         "Sonnet 5.6",
		"claude-opus-5":             "Opus 5",
		"claude-haiku-4-5-20251001": "Haiku 4.5",
		"claude-sonnet-5-20260101":  "Sonnet 5",
		"sonnet":                    "sonnet",
		"gpt-9":                     "gpt-9",
	} {
		if got := shortModel(id); got != want {
			t.Errorf("shortModel(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestPanelFigures(t *testing.T) {
	for n, want := range map[int]string{999: "999", 5200: "5.2k", 13800: "13.8k", 78000: "78k", 99_999: "99k", 200_000: "200k", 2_500_000: "2.5M"} {
		if got := formatTokens(n); got != want {
			t.Errorf("formatTokens(%d) = %q, want %q", n, got, want)
		}
	}
	for d, want := range map[time.Duration]string{40 * time.Second: "40s", 500 * time.Second: "8m 20s", 724 * time.Second: "12m 04s",
		125 * time.Minute: "2h 05m", 72 * time.Hour: "3d"} {
		if got := clock(d); got != want {
			t.Errorf("clock(%v) = %q, want %q", d, got, want)
		}
	}
}

// A path keeps its name, or most of it, whatever has to be cut.
func TestAPathIsCutWhereItsNameSurvives(t *testing.T) {
	th := NewTheme(NerdGlyphs())
	for _, c := range []struct {
		path string
		room int
		want string
	}{
		{"internal/cart/total.go", 26, "internal/cart/total.go"},
		{"internal/cart/total_test.go", 26, "internal/cart/total_test.\u2026"},
		{"internal/widgets/a/very/deeply/nested/package/size_test.go", 24, "\u2026sted/package/size_test.go"},
	} {
		got := th.cutPath(c.path, c.room)
		if ansi.StringWidth(got) > c.room || !strings.HasSuffix(got, c.want[len(c.want)-6:]) {
			t.Errorf("cutPath(%q, %d) = %q, want %q", c.path, c.room, got, c.want)
		}
	}
}

// A cell with a call never looks like one with none.
func TestActivityStripTellsNoCallsFromOne(t *testing.T) {
	for _, th := range []Theme{NewTheme(PlainGlyphs()), NewTheme(NerdGlyphs())} {
		segs := th.activity([]int{9, 0, 1}, nil)
		var s string
		for _, x := range segs {
			s += x.s
		}
		r := []rune(s)
		if len(r) != 3 || (r[1] == r[2] && segs[1].fg == segs[len(segs)-1].fg) {
			t.Errorf("%s: %q", th.Glyphs.Name, s)
		}
	}
}

func TestVAndDWorkFromTheListOnTheConversationBesideIt(t *testing.T) {
	m := windowOn(t, 160, 30, nil)
	foot := func(m Model) string { l := strings.Split(plain(m), "\n"); return l[len(l)-1] }
	if !strings.Contains(foot(m), "v detail") || m.reading() {
		t.Fatalf("no detail hint on the list: %q", foot(m))
	}
	before := m.level
	if got := press(m, "v"); got.level == before || got.reading() {
		t.Errorf("v from the list: level %v, reading %v", got.level, got.reading())
	}
	// With no conversation beside the list there is nothing to set.
	narrow := windowOn(t, 80, 30, nil)
	if strings.Contains(foot(narrow), "detail") || press(narrow, "v").level != before {
		t.Errorf("v with no conversation on screen: %q", foot(narrow))
	}
}

// What the second line says of an item, by the rule, and that nothing overflows.
func TestTheSecondLine(t *testing.T) {
	long := strings.Repeat("a very long title ", 8) + "\u0e2a\u0e27\u0e31\u0e2a\u0e14\u0e35 \u6f22\u5b57\u6f22\u5b57\u6f22\u5b57"
	v := testView()
	v.Groups[0].Items = []view.Item{
		{ID: "a", Title: long, Status: "Needs you", Waits: foreman.KindRuling + ": which of them? a) one b) two"},
		{ID: "b", Title: "an approval", Status: "Needs you", Waits: foreman.KindGate + ": a human gate holds it"},
		{ID: "c", Title: "a failure", Status: "Needs you", Waits: "ci: the same failure twice \x1b[2J"},
	}
	v.Groups[3].Items = []view.Item{{ID: "d", Title: "waits", Status: "Ready", WaitsOn: []string{"#41", "#42"}}, {ID: "e", Title: "free", Status: "Ready"}}
	for _, size := range [][2]int{{160, 44}, {159, 24}, {120, 24}, {119, 24}, {80, 24}, {60, 24}} {
		m := start(t, size[0], size[1], v)
		out := plain(m)
		for i, l := range strings.Split(out, "\n") {
			if w := ansi.StringWidth(l); w != size[0] {
				t.Errorf("%v: line %d is %d cells: %q", size, i, w, l)
			}
		}
		if size[1] < 44 {
			continue
		}
		for _, want := range []string{"Blocked: which of them?", "Review: ready to approve", "Blocked: the same failure twice", "Waits on #41, #42", "Ready for a free lane"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v: no %q:\n%s", size, want, out)
			}
		}
		if strings.Contains(m.View().Content, "\x1b[2J") {
			t.Error("an escape sequence from a reason reached the screen")
		}
	}
}

func TestWhatALaneDoesNow(t *testing.T) {
	call := func(tool, text, about string) LaneBlock {
		return LaneBlock{Kind: BlockTool, Tool: tool, Text: text, desc: about, Status: ToolRunning}
	}
	said := LaneBlock{Kind: BlockText, Text: "Looking at the cart."}
	j := rowJob{worktree: "/work/acme-widgets-1", verify: "go vet ./... && go test ./..."}
	for _, c := range []struct {
		block LaneBlock
		want  string
	}{
		{call("Read", j.worktree+"/internal/cart", ""), "Reading internal/cart"},
		{call("Grep", "Coupon", ""), "Searching for Coupon"},
		{call("Edit", j.worktree+"/total.go", ""), "Editing total.go"},
		{call("Bash", "go test ./internal/cart", "Run the cart tests"), "Running go test ./internal/cart"},
		{call("Bash", "make seed", "Seed the sample data"), "Seed the sample data"},
		{call("Bash", "make seed", ""), "Running make seed"},
		{call("Bash", "cd /x && "+j.verify, "all of it"), "Running the local verify"},
		{LaneBlock{Kind: BlockTool, Tool: "Read", Text: "x", Status: ToolOK}, "Looking at the cart."},
	} {
		if got := doingNow([]LaneBlock{said, c.block}, j); got != c.want {
			t.Errorf("%s %q: %q, want %q", c.block.Tool, c.block.Text, got, c.want)
		}
	}
	j.verifying = true // the Stop hook's run, which is no call
	if got := doingNow([]LaneBlock{said}, j); got != "Running the local verify" {
		t.Errorf("the hook's verify: %q", got)
	}
}

// The conversations are listed only while they are wanted, and leaving one keeps it on screen.
func TestConversationsAreListedWhenThereIsSomethingToGoBackTo(t *testing.T) {
	f := &fakeTalker{results: []TalkResult{{Session: "s-1", Proposals: []TalkProposal{proposalOf("aaaa")}}}}
	m := talking(t, 160, 44, f, nil, Options{})
	m = do(m, "c", "widget sizes", "enter")
	// The one running conversation needs no row: the Conductor's is selected, and says what waits.
	if r, ok := m.cursorRow(); !ok || r.talk != rowConductor || len(m.rows) < 2 || m.rows[1].talk != rowLane {
		t.Fatalf("rows %+v, cursor %d", m.rows, m.cursor)
	}
	has(t, plain(m), []string{"2 changes wait for your yes"}, nil)
	// Out of the box and out of the conversation: it has its row, and stays on screen.
	for range 3 {
		if m.talk.focus {
			m = do(m, "esc")
		}
	}
	if r, ok := m.cursorRow(); !ok || r.talk != rowTalk || m.talk.cur.session != "s-1" {
		t.Fatalf("after esc: %+v, on %q\n%s", r, m.talk.cur.session, plain(m))
	}
	// Away from the conductor's rows they are folded away.
	m = do(m, "down")
	if _, ok := m.Selected(); ok || m.rows[m.cursor].talk != rowLane || m.rows[1].talk != rowLane {
		t.Errorf("after down: cursor %d, rows %+v", m.cursor, m.rows)
	}
}

func TestPanelOfAWaitingLaneHasNoMeter(t *testing.T) {
	at := testNow.Add(-time.Minute)
	v := testView()
	r := &view.Telemetry{Claimed: at, Turns: 1, StreamFacts: view.StreamFacts{Context: 50_000, Window: 200_000, ContextAt: at}}
	v.Groups[0].Items[0].Telemetry, v.Groups[1].Items[0].Telemetry = r, r
	bar := PlainGlyphs().BarFull + PlainGlyphs().BarFull + PlainGlyphs().BarFull
	m := start(t, 160, 44, v)
	for id, want := range map[string]bool{"PVTI_n1": false, "PVTI_w1": true} {
		got := plain(selectItem(t, m, id))
		if !says(got, "Context", "50k of 200k") || strings.Contains(got, bar) != want {
			t.Errorf("%s: meter %v wanted:\n%s", id, want, got)
		}
	}
	m = send(m, tea.WindowSizeMsg{Width: 160, Height: 10}) // cut, not wrapped
	if n := len(strings.Split(plain(m), "\n")); n != 10 {
		t.Errorf("%d lines", n)
	}
}
