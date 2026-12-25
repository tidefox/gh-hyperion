package tui

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// stamp is the harness's time of a line, so many seconds before testNow.
func stamp(ago int) string {
	return testNow.Add(-time.Duration(ago) * time.Second).Format(time.RFC3339Nano)
}

func assistantLine(ago int, block map[string]any) string {
	return streamLine("assistant", ago, block)
}

func callLine(ago int, id, tool string, input map[string]any) string {
	return assistantLine(ago, map[string]any{"type": "tool_use", "id": id, "name": tool, "input": input})
}

func answerLine(ago int, id, content string, failed bool) string {
	return streamLine("user", ago, map[string]any{"type": "tool_result", "tool_use_id": id, "content": content, "is_error": failed})
}

func sayLine(ago int, text string) string {
	return assistantLine(ago, map[string]any{"type": "text", "text": text})
}

func streamLine(typ string, ago int, block map[string]any) string {
	b, err := json.Marshal(map[string]any{"type": typ, "message": map[string]any{"content": []any{block}}, "timestamp": stamp(ago)})
	if err != nil {
		panic(err)
	}
	return string(b)
}

// recorded is one turn of a lane on acme-widgets, with a test still running at its end.
func recorded() []string {
	return []string{
		lineTurn,
		sayLine(300, "I'll add sizes to the widget list, then run the tests."),
		assistantLine(290, map[string]any{"type": "thinking", "thinking": "private"}),
		callLine(288, "r1", "Read", map[string]any{"file_path": "/w/widgets/list.go"}),
		answerLine(287, "r1", "package widgets", false),
		callLine(286, "r2", "Read", map[string]any{"file_path": "/w/widgets/size.go"}),
		answerLine(285, "r2", "package widgets", false),
		callLine(284, "s1", "Grep", map[string]any{"pattern": "func List"}),
		answerLine(276, "s1", "widgets/list.go", false),
		callLine(270, "e1", "Edit", map[string]any{"file_path": "/w/widgets/list.go", "old_string": "a\nb\nc", "new_string": "a\nB\nB2\nc"}),
		patchLine(269, "e1", map[string]any{"filePath": "/w/widgets/list.go", "structuredPatch": []any{hunk(12, 12, " a", "-b", "+B", "+B2", " c")}}),
		callLine(260, "c1", "Bash", map[string]any{"command": "go test ./widgets"}),
		answerLine(248, "c1", "--- FAIL: TestList\n    list_test.go:9: want 3 sizes, got 2\nFAIL\tacme/widgets\t0.4s", true),
		callLine(240, "c2", "Bash", map[string]any{"command": "go vet ./..."}),
		answerLine(237, "c2", "", false),
		callLine(230, "d1", "Bash", map[string]any{"command": "git push"}),
		`{"type":"system","subtype":"permission_denied","tool_name":"Bash","tool_use_id":"d1","message":"not allowed"}`,
		answerLine(230, "d1", "Permission to run git push was denied.", true),
		sayLine(100, "One size was missing. Running the tests again."),
		callLine(42, "c3", "Bash", map[string]any{"command": "go test ./..."}),
	}
}

// conversationOn is the UI at w columns with PVTI_w1's conversation entered.
func conversationOn(t *testing.T, w, h int, stream ...string) Model {
	t.Helper()
	jr, _ := streamState(t, lanerec.RunnerHeadless)
	appendStream(t, jr, lines(stream...))
	m := openStream(t, w, jr)
	return send(m, tea.WindowSizeMsg{Width: w, Height: h})
}

func has(t *testing.T, screen string, want, not []string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(screen, s) {
			t.Errorf("lacks %q:\n%s", s, screen)
		}
	}
	for _, s := range not {
		if strings.Contains(screen, s) {
			t.Errorf("shows %q:\n%s", s, screen)
		}
	}
}

func TestRecordedStreamAtEachDetailLevel(t *testing.T) {
	m := conversationOn(t, 80, 40, recorded()...)
	has(t, plain(m), []string{
		"I'll add sizes",
		"> Thought it through",
		"> Explored the widgets   2 files, 1 search",
		"Edited /w/widgets/list.go", "+2 -1",
		"FAIL go test ./widgets   FAIL acme/widgets 0.4s",
		"ok go vet ./...",
		"FAIL git push   refused",
		"running go test ./...",
	}, []string{"private", "want 3 sizes", "size.go", "[ok]", "+--"})
	has(t, plain(conversationOn(t, 160, 40, recorded()...)), []string{"Normal v", "v detail"}, nil)

	m = press(m, "v")
	has(t, plain(m), []string{
		"Verbose", "Thought", "Read /w/widgets/list.go", "Read /w/widgets/size.go", "Searched func List",
		"want 3 sizes, got 2", "(no output)",
	}, []string{"private", "2 files"})

	m = press(m, "v")
	has(t, plain(m), []string{
		"Summary", "Worked on the widgets   2 files, 1 search, 1 edit",
		"FAIL go test ./widgets", "FAIL git push", "running go test ./...",
	}, []string{"go vet", "list.go", "want 3 sizes"})

	if got := plain(press(m, "v")); strings.Contains(got, "Summary") || !strings.Contains(got, "Thought it through") {
		t.Errorf("v does not come round:\n%s", got)
	}
}

func TestTheRunningLineCountsAndHasNoBar(t *testing.T) {
	m := conversationOn(t, 80, 40, recorded()...)
	row := func(m Model) string {
		for _, l := range strings.Split(plain(m), "\n") {
			if strings.Contains(l, "running go test ./...") {
				return strings.TrimRight(l, " ")
			}
		}
		return ""
	}
	if got := row(m); !strings.HasSuffix(got, "0:42") || strings.ContainsAny(got, "#%") {
		t.Errorf("running line %q", got)
	}
	m.now = func() time.Time { return testNow.Add(time.Minute) }
	if got := row(m); !strings.HasSuffix(got, "1:42") {
		t.Errorf("a minute on: %q", got)
	}
}

func TestTheDetailLevelHoldsForEveryLane(t *testing.T) {
	m := press(conversationOn(t, 80, 30, recorded()...), "v")
	m = press(m, "esc", "down")
	next, cmd := m.Update(enterKey())
	m = run(next.(Model), cmd)
	if got := plain(m); !strings.Contains(got, "#14") || !strings.Contains(got, "Verbose") {
		t.Errorf("another lane lost the level:\n%s", got)
	}
}

func TestACommandOpensToItsOutputByKeyAndByClick(t *testing.T) {
	m := conversationOn(t, 80, 40, recorded()...)
	const output = "want 3 sizes, got 2"
	// The lines that open, from the bottom: git push, go vet, go test.
	m = press(m, "up", "up", "up")
	has(t, plain(m), []string{"> FAIL go test ./widgets"}, []string{output})
	m = press(m, "enter")
	has(t, plain(m), []string{"> FAIL go test ./widgets", output}, nil)
	m = press(m, "enter")
	has(t, plain(m), nil, []string{output})

	row := -1
	for i, l := range strings.Split(plain(m), "\n") {
		if strings.Contains(l, "go test ./widgets") {
			row = i
		}
	}
	click := leftClick(5, row)
	m = send(m, click)
	has(t, plain(m), []string{output}, nil)

	// A folded line opens to its calls.
	m = press(m, "up", "up", "enter")
	has(t, plain(m), []string{"Read /w/widgets/size.go", "Searched func List"}, nil)
}

func TestEnterWithNothingSelectedOpensTheLastLineThatOpens(t *testing.T) {
	m := press(conversationOn(t, 80, 40, recorded()...), "enter")
	has(t, plain(m), []string{"Permission to run git push was denied."}, nil)
}

func TestOutputStaysData(t *testing.T) {
	const evil = "\u001b]0;owned\u0007\u001b[2J\u001b[31mred\u009b5m\rover\bwritten"
	m := conversationOn(t, 80, 30,
		lineTurn,
		sayLine(9, "text "+evil),
		callLine(8, "c1", "Bash"+evil, map[string]any{"command": "echo " + evil}),
		answerLine(7, "c1", "out "+evil+"\nlast "+evil, true),
		callLine(6, "c2", "Edit", map[string]any{"file_path": evil, "new_string": evil}),
		`{"type":"result","stop_reason":"\u001b[31mend"}`,
	)
	// Styles with no colour in them, so every escape on the screen but bold came from the data.
	m.theme = Theme{Glyphs: m.theme.Glyphs}
	for _, m := range []Model{m, press(m, "v"), press(m, "v", "v"), press(m, "up", "enter")} {
		view := strings.NewReplacer("\x1b[1m", "", "\x1b[m", "").Replace(m.View().Content)
		for _, r := range view {
			if r != '\n' && (r < ' ' || r >= 0x7f && r < 0xa0) {
				t.Fatalf("control character %U reached the screen:\n%q", r, view)
			}
		}
		has(t, view, nil, []string{"owned", "[31m", "[2J"})
	}
}

func TestScrollingUpStopsFollowingUntilTheBottom(t *testing.T) {
	stream := []string{lineTurn}
	for i := range 40 {
		stream = append(stream, sayLine(100, fmt.Sprintf("note %02d", i)))
	}
	jr, _ := streamState(t, lanerec.RunnerHeadless)
	appendStream(t, jr, lines(stream...))
	m := openStream(t, 80, jr)
	more := func(m Model, text string) Model {
		appendStream(t, jr, lines(sayLine(1, text)))
		return run(m, m.pollStream())
	}
	if m = more(m, "note 40"); !strings.Contains(plain(m), "note 40") {
		t.Fatalf("does not follow:\n%s", plain(m))
	}
	m = press(m, "up", "up", "up")
	body := func(m Model) string {
		l := strings.Split(plain(m), "\n")
		return strings.Join(l[2:len(l)-1], "\n")
	}
	held := body(m)
	m = more(m, "note 41")
	if got := body(m); got != held {
		t.Errorf("scrolled up, the lines moved:\n%s\nfrom\n%s", got, held)
	}
	has(t, plain(m), []string{"scrolled up, G follows"}, []string{"note 41"})
	// Down to the bottom: the two new lines and the three scrolled past.
	m = press(m, "down", "down", "down", "down", "down")
	if m = more(m, "note 42"); !strings.Contains(plain(m), "note 42") {
		t.Errorf("at the bottom it does not follow again:\n%s", plain(m))
	}
	// The wheel does the same.
	m = send(m, tea.MouseWheelMsg{X: 1, Y: 5, Button: tea.MouseWheelUp})
	has(t, plain(m), []string{"scrolled up"}, nil)
	m = send(m, tea.MouseWheelMsg{X: 1, Y: 5, Button: tea.MouseWheelDown})
	has(t, plain(m), nil, []string{"scrolled up"})
}

// longStream is a lane whose stream has that many lines.
func longStream(t *testing.T, n int) *journal.Journal {
	t.Helper()
	var b strings.Builder
	b.WriteString(lineTurn + "\n")
	output := strings.Repeat("ok  acme/widgets  0.4s\n", 5)
	for i := 0; i < n; i += 5 {
		id := fmt.Sprintf("t%d", i)
		b.WriteString(sayLine(9, "## Step\n\n- read **the** parser and run `go test`") + "\n")
		b.WriteString(callLine(8, id, "Read", map[string]any{"file_path": "/w/widgets/list.go"}) + "\n")
		b.WriteString(answerLine(7, id, output, false) + "\n")
		b.WriteString(callLine(6, id+"b", "Bash", map[string]any{"command": "go test ./..."}) + "\n")
		b.WriteString(answerLine(5, id+"b", output, false) + "\n")
	}
	jr, _ := streamState(t, lanerec.RunnerHeadless)
	appendStream(t, jr, b.String())
	return jr
}

// No wall-clock limit holds on a busy machine, so the test compares: one stream against
// several opens of one that many times shorter. At a cost in line with the stream both take as
// long, so load slows them alike; at one that grows with its square the long one takes up to
// that many times longer.
func TestALongStreamOpensFast(t *testing.T) {
	const lines, times = 50_000, 8
	short, long := longStream(t, lines/times), longStream(t, lines)
	open := func(jr *journal.Journal, n int) time.Duration {
		runtime.GC() // so that neither pays for the garbage made before it
		began := time.Now()
		for range n {
			has(t, plain(openStream(t, 160, jr)), []string{"go test ./..."}, nil)
		}
		return time.Since(began)
	}
	// In turns, so that a change in the machine's load reaches both, and the best of each.
	shorts, one := time.Duration(math.MaxInt64), time.Duration(math.MaxInt64)
	for range 3 {
		shorts, one = min(shorts, open(short, times)), min(one, open(long, 1))
	}
	t.Logf("%d opens of %d lines: %s; one of %d: %s", times, lines/times, shorts, lines, one)
	if one > 3*shorts/2 {
		t.Errorf("%d lines took %s to open, %d times %d lines %s: the cost grows faster than the stream",
			lines, one, times, lines/times, shorts)
	}
}

func TestEnterSkipsASelectionScrolledOffTheScreen(t *testing.T) {
	m := press(conversationOn(t, 80, 10, recorded()...), "up")
	if m.pane.sel == "" {
		t.Fatalf("up selected nothing:\n%s", plain(m))
	}
	m = press(m, "g", "enter")
	has(t, plain(m), []string{"Read /w/widgets/size.go"}, nil)
}

// The screens the pull request shows.
func TestGoldenConversation(t *testing.T) {
	local := time.Local // the claim's time is the operator's clock's
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })
	for _, w := range []int{160, 80} {
		var got strings.Builder
		for _, l := range strings.Split(plain(pathOn(t, w, 32, recorded()...)), "\n") {
			got.WriteString(strings.TrimRight(l, " ") + "\n")
		}
		path := filepath.Join("testdata", fmt.Sprintf("conversation_%d.txt", w))
		if *update {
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
