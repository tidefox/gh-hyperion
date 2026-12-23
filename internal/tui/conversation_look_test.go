package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

const lookVerify = "go vet ./... && go test ./..."

// look is a lane's conversation as a test sets it up.
type look struct {
	runner  string // "" is headless
	stream  []string
	journal []journal.Entry
	item    view.Item // its ID and lane are filled in
	took    time.Duration
	theme   Theme
}

func (l look) open(t *testing.T, w, h int) Model {
	t.Helper()
	jr, _ := streamState(t, orElse(l.runner, lanerec.RunnerHeadless))
	appendStream(t, jr, lines(l.stream...))
	for _, e := range l.journal {
		jr.Now = func() time.Time { return e.Time }
		if _, err := jr.Append("acme-widgets", streamItem, e.Kind, e.Fields); err != nil {
			t.Fatal(err)
		}
	}
	if l.theme.Glyphs.Name == "" {
		l.theme = NewTheme(PlainGlyphs())
	}
	m := New(Options{Theme: l.theme, Now: func() time.Time { return testNow }, Lanes: LaneLogs(jr.Root, "acme-widgets"),
		Verify: lookVerify, Getenv: func(string) string { return "" }})
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: w, Height: h})
	it := l.item
	it.ID, it.Lane = streamItem, "2"
	it.Ref, it.Title, it.Status = orElse(it.Ref, "acme/widgets#13"), orElse(it.Title, "feat: widget sizes"), orElse(it.Status, "In progress")
	v := testView()
	v.VerifyTook = l.took
	v.Groups = []view.Group{{Name: view.GroupWorking, Items: []view.Item{it}}}
	if it.Status == view.GroupNeedsYou {
		v.Groups[0].Name = view.GroupNeedsYou
	}
	m = send(m, viewMsg{v: v, changed: true})
	return deliver(selectItem(t, m, streamItem), enterKey())
}

func entryAt(ago time.Duration, kind string, kv ...any) journal.Entry {
	f := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		f[kv[i].(string)] = kv[i+1]
	}
	return journal.Entry{Time: testNow.Add(-ago), Kind: kind, Fields: f}
}

func bash(ago int, id, command string) string {
	return callLine(ago, id, "Bash", map[string]any{"command": command})
}

func hookLine(subtype string, ago int, kv map[string]any) string {
	m := map[string]any{"type": "system", "subtype": subtype, "hook_event": "Stop", "hook_id": "h1", "written_at": stamp(ago)}
	for k, v := range kv {
		m[k] = v
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestCallsSayWhatTheyDidAndWhatCameOfIt(t *testing.T) {
	m := look{stream: []string{lineTurn,
		bash(100, "a", "go test ./widgets | tail -3"), answerLine(98, "a", "--- FAIL: TestSizes (0.00s)\nFAIL\nFAIL\tacme/widgets\t0.4s\nFAIL", false),
		bash(90, "b", "git add -A && git commit -qm \"fix(widgets): keep \\\"small\\\" first\""), answerLine(89, "b", "(Bash completed with no output)", false),
		bash(80, "c", "git commit -F msg.txt"), answerLine(79, "c", "[feat/sizes 1a2b3c4] feat(widgets): add sizes\n 2 files changed", false),
		bash(70, "d", "git commit -m \"$(cat <<'EOF'\nfeat(widgets): sort by size\n\nBody.\nEOF\n)\""), answerLine(69, "d", "", false),
		bash(60, "e", "go test ./..."), answerLine(50, "e", "ok  \tacme\t(cached)\nCommand did not complete within its 120s timeout and was moved to the background (ID: b1)", false),
		callLine(40, "f", "Bash", map[string]any{"command": "scripts/seed.sh", "description": "Seed the widget store"}), answerLine(38, "f", "12 widgets", false),
		editCall(30, "g", "/w/list.go"), answerLine(29, "g", "<tool_use_error>String not found.\nString: one</tool_use_error>", true),
	}}.open(t, 100, 40)
	has(t, plain(m), []string{
		// A pipe ends as its last command does: what the test said decides.
		"FAIL go test ./widgets | tail -3   FAIL acme/widgets 0.4s",
		`ok Committed fix(widgets): keep "small" first`,
		"ok Committed feat(widgets): add sizes",
		"ok Committed feat(widgets): sort by size",
		"> go test ./...   goes on in the background",
		"> Seed the widget store   12 widgets",
		"FAIL Edit /w/list.go   String not found.",
	}, []string{"no output", "ok go test", "tool_use_error"})
	// The level that folds commands leaves the failed test out of the fold.
	has(t, plain(press(m, "v", "v")), []string{"FAIL go test ./widgets | tail -3"}, nil)
}

func TestPathsAreRelativeToTheLanesWorktree(t *testing.T) {
	m := look{stream: []string{lineTurn}}.open(t, 100, 20)
	wt := m.pane.out.Worktree
	if wt == "" {
		t.Fatal("no worktree from the lane's record")
	}
	for in, want := range map[string]string{wt + "/internal/a.go": "internal/a.go", wt: ".", wt + "x/a.go": wt + "x/a.go", "/etc/hosts": "/etc/hosts"} {
		if got := m.inTree(in); got != want {
			t.Errorf("%s is shown as %s, want %s", in, got, want)
		}
	}
}

func TestAFoldNamesWhatItTouched(t *testing.T) {
	read := func(p string) LaneBlock {
		return LaneBlock{Kind: BlockTool, Tool: "Read", Text: p, path: p, Status: ToolOK}
	}
	run := func(line string) LaneBlock {
		return LaneBlock{Kind: BlockTool, Tool: "Bash", Text: line, command: &shell{line, view.ParseCommand(line)}, Status: ToolOK}
	}
	grep := LaneBlock{Kind: BlockTool, Tool: "Grep", Text: "Size", seek: "Size", Status: ToolOK}
	for _, c := range []struct {
		name          string
		conductor     bool
		blocks        []LaneBlock
		what, counted string
	}{
		{"one folder", false, []LaneBlock{read("internal/cart/a.go"), read("internal/cart/a.go"), grep}, "Explored the cart", "1 file, 1 search"},
		{"two folders", false, []LaneBlock{read("internal/tax/a.go"), read("internal/receipts/b.go")}, "Explored tax and receipts", "2 files"},
		{"more", false, []LaneBlock{read("a/a.go"), read("b/b.go"), read("c/c.go")}, "Explored 3 folders", "3 files"},
		{"the root", false, []LaneBlock{read("go.mod")}, "Explored the project", "1 file"},
		{"by command", false, []LaneBlock{run("cat internal/cart/a.go internal/cart/b.go"), run("grep -rn Size internal/cart | head")}, "Explored the cart", "2 files, 1 search"},
		{"one command", false, []LaneBlock{run("git status --short")}, "git status --short", ""},
		{"board and code", true, []LaneBlock{run("hyp board --json"), read("internal/payment/a.go")}, "Read the board and the payment code", "1 file"},
		{"board alone", true, []LaneBlock{run("hyp brief")}, "Read the board", ""},
	} {
		m := New(Options{Theme: NewTheme(PlainGlyphs())})
		t.Cleanup(m.Close)
		if !c.conductor {
			m.pane.log = &LaneLog{}
		}
		m.pane.out.Blocks = c.blocks
		for _, b := range c.blocks {
			if !folds(b, detailNormal) {
				t.Errorf("%s: %s does not fold", c.name, b.Text)
			}
		}
		what, counts, _ := m.foldParts(entry{to: len(c.blocks), fold: true})
		if what != c.what || strings.TrimSpace(counts) != c.counted {
			t.Errorf("%s: %q %q, want %q %q", c.name, what, counts, c.what, c.counted)
		}
	}
	// What changes the board, or anything else, is never folded away as reading.
	for _, line := range []string{"hyp board apply -", "hyp board && hyp push", "rm -r internal/cart", "go test ./..."} {
		if folds(run(line), detailNormal) {
			t.Errorf("%q is folded as reading", line)
		}
	}
}

func TestTheFullVerifyIsDrawnTheSameWhoeverRunsIt(t *testing.T) {
	claim := []journal.Entry{entryAt(20*time.Minute, "claim"), entryAt(20*time.Minute, "headless_turn")}
	const meter = "####"
	for name, stream := range map[string][]string{
		"the lane": {lineTurn, callLine(30, "v", "Bash", map[string]any{"command": lookVerify, "description": "both checks"})},
		"its hook": {lineTurn, hookLine("hook_started", 30, nil)},
	} {
		t.Run(name, func(t *testing.T) {
			s := plain(look{stream: stream, journal: claim, took: time.Minute}.open(t, 100, 30))
			has(t, s, []string{"running Full verify   ", "0:30", meter, "+ * Verify oooo"}, nil)
			// How long it takes is not known: no meter.
			has(t, plain(look{stream: stream, journal: claim}.open(t, 100, 30)), []string{"running Full verify", "0:30"}, []string{meter})
			// Longer than ever before: full, and inside its line.
			m := look{stream: stream, journal: claim, took: time.Second}.open(t, 100, 30)
			for _, l := range strings.Split(plain(m), "\n") {
				if n := strings.Count(l, "#"); strings.Contains(l, meter) && n != m.mainWidth()-2 {
					t.Errorf("%d cells of the meter in %d", n, m.mainWidth())
				}
			}
		})
	}
	ended := func(exit int, output string) string {
		return plain(look{journal: claim, stream: []string{lineTurn, hookLine("hook_started", 30, nil),
			hookLine("hook_response", 10, map[string]any{"exit_code": exit, "output": output})}}.open(t, 100, 30))
	}
	has(t, ended(0, ""), []string{"ok Full verify   passed", "20s"}, nil)
	has(t, ended(0, `{"decision":"block","reason":"verify failed (try 1 of 2): go vet\nwidgets/list.go:4: oops"}`),
		[]string{"FAIL Full verify   widgets/list.go:4: oops"}, []string{"passed"})
}

func TestTheFirstLineSaysWhoClaimedIt(t *testing.T) {
	at := localTime(testNow.Add(-time.Hour), testNow)
	l := look{stream: []string{lineTurn, sayLine(9, "hello")}, journal: []journal.Entry{entryAt(time.Hour, "claim")}}
	has(t, plain(l.open(t, 100, 30)), []string{"Claimed by the foreman, " + at}, nil)
	l.journal[0] = entryAt(time.Hour, "claim", "mode", lanerec.ModeOperator)
	has(t, plain(l.open(t, 100, 30)), []string{"Claimed by you, " + at}, nil)
	l.item.Status = view.GroupNeedsYou
	has(t, plain(l.open(t, 100, 30)), nil, []string{"Claimed by"})
}

func TestTheEndSaysWhatAnIdleLaneWaitsFor(t *testing.T) {
	claim, push := entryAt(time.Hour, "claim"), entryAt(time.Hour, "push", "sha", "aaa")
	pr := func(verdict string, passed int) view.Item {
		return view.Item{PR: &foreman.SnapshotPR{PR: 21, Head: "aaa", Verdict: verdict, Checks: foreman.SnapshotChecks{Counted: 4, Passed: passed}}}
	}
	for name, c := range map[string]struct {
		entries []journal.Entry
		item    view.Item
		stream  []string
		want    string
	}{
		"ci":       {[]journal.Entry{claim, push}, pr("wait", 1), nil, "o Waiting for CI, 1 of 4 checks passed. Nothing is being spent while this waits."},
		"red":      {[]journal.Entry{claim, push}, pr("red", 3), nil, "FAIL CI failed. The foreman takes it from here."},
		"approval": {[]journal.Entry{claim, push}, pr("green", 4), nil, "o Waiting for approval, on GitHub."},
		"merged":   {[]journal.Entry{claim, push, entryAt(time.Minute, "close", "status", "Done")}, view.Item{}, nil, "ok Merged."},
		"held":     {[]journal.Entry{claim, entryAt(time.Minute, foreman.KindHold)}, view.Item{}, nil, "o Held by you, until you release it."},
		"working":  {[]journal.Entry{claim}, view.Item{}, nil, ""},
		// It works on after its push: nothing says that it waits.
		"a call runs": {[]journal.Entry{claim, push}, pr("wait", 1), []string{bash(5, "r", "go build ./...")}, ""},
	} {
		s := plain(look{journal: c.entries, item: c.item, stream: append([]string{lineTurn, sayLine(20, "hello")}, c.stream...)}.open(t, 100, 30))
		if c.want == "" {
			has(t, s, nil, []string{"Waiting for", "is being spent", "Held"})
			continue
		}
		if !strings.Contains(s, c.want) {
			t.Errorf("%s lacks %q:\n%s", name, c.want, s)
		}
	}
}

func TestTheHeadSaysWhenALaneGoesQuiet(t *testing.T) {
	claim := []journal.Entry{entryAt(time.Hour, "claim"), entryAt(time.Hour, "headless_turn")}
	quiet := look{journal: claim, stream: []string{lineTurn, sayLine(20*60, "hello")}}
	has(t, plain(quiet.open(t, 100, 30)), []string{"no sign of life for 20m"}, nil)
	quiet.stream = append(quiet.stream, sayLine(60, "still here"))
	has(t, plain(quiet.open(t, 100, 30)), nil, []string{"no sign of life"})
	// A lane that waits is quiet by right.
	waits := look{stream: []string{lineTurn, sayLine(20*60, "hello")}, journal: append(claim, entryAt(time.Hour, "push", "sha", "aaa"))}
	has(t, plain(waits.open(t, 100, 30)), []string{"Waiting for CI."}, []string{"no sign of life"})
}

func TestAReadThatFailsIsSaidAndTriedOnlyByTheClock(t *testing.T) {
	m := look{stream: []string{lineTurn}}.open(t, 100, 30)
	m.pane.read = false
	next, cmd := m.Update(laneMsg{log: m.pane.log, err: fmt.Errorf("disk gone")})
	if cmd != nil {
		t.Error("a failed read is tried again at once")
	}
	has(t, plain(next.(Model)), []string{"cannot read the lane: disk gone"}, nil)
	// One read at a time: a second does nothing.
	m.pane.log.busy.Store(true)
	if msg := m.pollStream()(); msg != nil {
		t.Errorf("read beside another: %v", msg)
	}
}

func TestTheNarrowHeadGivesTheWayBackAndTheRunsFigures(t *testing.T) {
	l := look{stream: []string{lineTurn}, journal: []journal.Entry{entryAt(12*time.Minute, "claim")}, item: view.Item{
		Checks:    []view.Check{{Text: "a", State: view.CheckMet}, {Text: "b", State: view.CheckOpen}},
		Telemetry: &view.Telemetry{CostUSD: 0.31, MeasuredAt: testNow.Add(-20 * time.Minute), Claimed: testNow.Add(-12 * time.Minute)},
	}}
	has(t, plain(l.open(t, 80, 30)), []string{"< Lanes   feat: widget sizes #13", "$0.31, 20m old   12m", "1 of 2 done"}, nil)
	m := l.open(t, 80, 30)
	m.View()
	for n := 0; n < 200 && m.zone.Get(zoneBack) == nil; n++ {
		time.Sleep(time.Millisecond)
	}
	z := m.zone.Get(zoneBack)
	if z == nil {
		t.Fatal("the way back takes no click")
	}
	if m = send(m, leftClick(z.StartX, z.StartY)); m.pane.focus {
		t.Error("a click on the way back stays")
	}
}

func TestSplitQuestionAndChoiceWords(t *testing.T) {
	for in, want := range map[string][2]string{
		"Which rule? They differ.":   {"Which rule?", "They differ."},
		"Use a?b as the key? Or c?":  {"Use a?b as the key?", "Or c?"},
		"The lane asks for a ruling": {"The lane asks for a ruling", ""},
	} {
		if q, more := splitQuestion(in); q != want[0] || more != want[1] {
			t.Errorf("%q: %q, %q", in, q, more)
		}
	}
	for _, c := range []struct {
		in    choice
		title string
		means string
	}{
		{choice{text: "Each line: matches the receipt", recommended: true}, "Each line", "matches the receipt. Recommended."},
		{choice{text: "Each line", recommended: true}, "Each line", "Recommended."},
		{choice{text: "See http://x"}, "See http://x", ""},
	} {
		if title, means := c.in.words(); title != c.title || means != c.means {
			t.Errorf("%+v: %q, %q", c.in, title, means)
		}
	}
}

func TestTheNotesBoxGivesWayToAQuestion(t *testing.T) {
	m, s := noteOn(t, true, 130, lanerec.RunnerHeadless)
	ask(t, s.jr, question)
	m = send(m, viewMsg{v: statusView(view.GroupNeedsYou, nil), changed: true})
	m = repoll(m)
	m = deliver(press(m, "esc"), enterKey())
	if !m.asking() {
		t.Fatalf("the question has not the focus:\n%s", plain(m))
	}
	has(t, plain(m), nil, []string{"Say something to this lane"})
}

// No screen may be wider or longer than the terminal, whatever is in it.
func TestEveryStateFitsEveryTerminal(t *testing.T) {
	long := strings.Repeat("วิดเจ็ตขนาดใหญ่ 大きなウィジェット widget-", 9)
	claim := entryAt(time.Hour, "claim")
	stream := append(recorded(),
		sayLine(20, long),
		callLine(19, "x1", "Bash", map[string]any{"command": "echo '" + long + "'", "description": long}), answerLine(18, "x1", long, false),
		editCall(17, "x2", "/w/"+strings.ReplaceAll(long, " ", "/")+".go"),
		patchLine(16, "x2", map[string]any{"structuredPatch": []any{hunk(99998, 99998, " "+long, "-"+long, "+"+long)}}),
	)
	looks := map[string]look{
		"running":   {stream: append(stream, callLine(9, "x3", "Bash", map[string]any{"command": lookVerify, "description": long})), took: time.Minute, journal: []journal.Entry{claim}},
		"question":  {stream: stream, item: view.Item{Status: view.GroupNeedsYou}, journal: []journal.Entry{claim, entryAt(time.Minute, lanerec.KindNeedsYou, "failure_kind", "ruling", "reason", long+"? "+long+" a) "+long+": "+long+" b) no (recommended)")}},
		"approval":  {stream: stream, item: view.Item{Status: view.GroupInReview, PR: approvalPR()}, journal: []journal.Entry{claim}},
		"stopped":   {stream: stream, item: view.Item{Status: view.GroupNeedsYou}, journal: []journal.Entry{claim, entryAt(time.Minute, lanerec.KindNeedsYou, "failure_kind", "blocked", "reason", long)}},
		"empty":     {},
		"no stream": {runner: "pane", journal: []journal.Entry{claim, entryAt(time.Minute, "failure", "reason", long)}},
	}
	for name, l := range looks {
		for title, th := range map[string]Theme{"": NewTheme(PlainGlyphs()), long: themeFrom(tidefoxBlue(), NerdGlyphs())} {
			l.item.Title, l.theme = title, th
			m := l.open(t, 160, 44)
			for _, size := range [][2]int{{160, 44}, {159, 24}, {120, 24}, {119, 24}, {80, 24}, {60, 24}, {40, 12}, {10, 4}} {
				m = send(m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				for _, keys := range [][]string{nil, {"v"}, {"v"}, {"v", "up", "enter"}, {"G"}} {
					m = press(m, keys...)
					rows := strings.Split(m.View().Content, "\n")
					if len(rows) > size[1] {
						t.Fatalf("%s, %v: %d lines", name, size, len(rows))
					}
					for i, r := range rows {
						if w := ansi.StringWidth(r); w > size[0] {
							t.Fatalf("%s, %v, %v: line %d is %d cells: %q", name, size, keys, i, w, ansi.Strip(r))
						}
					}
				}
			}
		}
	}
}

func TestThePlainConversationIsASCII(t *testing.T) {
	pr := approvalPR()
	for name, l := range map[string]look{
		"working":  {stream: recorded(), took: time.Minute, journal: []journal.Entry{entryAt(time.Hour, "claim")}},
		"approval": {stream: recorded()[:2], item: view.Item{Status: view.GroupInReview, PR: pr}, journal: []journal.Entry{entryAt(time.Hour, "claim"), entryAt(time.Hour, "push", "sha", "aaa")}},
		"question": {stream: recorded()[:11], item: view.Item{Status: view.GroupNeedsYou}, journal: []journal.Entry{entryAt(time.Hour, "claim"), entryAt(time.Hour, lanerec.KindNeedsYou, "failure_kind", "ruling", "reason", question)}},
	} {
		for _, w := range []int{160, 80} {
			for _, r := range plain(l.open(t, w, 40)) {
				if r > 126 {
					t.Errorf("%s at %d columns shows %q", name, w, r)
				}
			}
		}
	}
}
