package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const streamItem = "PVTI_w1"

const (
	lineTurn   = `{"type":"hyperion","subtype":"turn","session_id":"s","wake":"claim","resume":false}`
	lineText   = `{"type":"assistant","message":{"content":[{"type":"text","text":"## Plan\n\n- read **the** parser\n- run ` + "`go test`" + `\u001b[31m"}]}}`
	lineCall   = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./...\necho done"}}]}}`
	lineRead   = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Read","input":{"file_path":"/w/a.go"}}]}}`
	lineWrite  = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t3","name":"Write","input":{"file_path":"/w/b.go"}}]}}`
	lineOK     = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`
	lineFail   = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"no such file","is_error":true}]}}`
	lineDenied = `{"type":"system","subtype":"permission_denied","tool_name":"Write","tool_use_id":"t3","message":"not allowed"}`
	lineRefuse = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t3","content":"refused","is_error":true}]}}`
	lineResult = `{"type":"result","stop_reason":"end_turn","total_cost_usd":0.5,"usage":{"input_tokens":2,"cache_creation_input_tokens":30,"cache_read_input_tokens":40,"output_tokens":5},"permission_denials":[{"tool_name":"Write","tool_use_id":"t3"}]}`
)

// streamState is a state directory with a lane of the given runner.
func streamState(t *testing.T, runner string) (*journal.Journal, *LaneLog) {
	t.Helper()
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	jr.Now = func() time.Time { return testNow.Add(-time.Minute) }
	rec := lanerec.Info{Project: "acme-widgets", Item: streamItem, Harness: "claude", Runner: runner, Worktree: t.TempDir()}
	if err := lanerec.WriteState(jr, rec); err != nil {
		t.Fatal(err)
	}
	l, err := NewLaneLog(jr.Root, "acme-widgets", streamItem)
	if err != nil {
		t.Fatal(err)
	}
	return jr, l
}

// appendStream adds raw text to the lane's stream file.
func appendStream(t *testing.T, jr *journal.Journal, raw string) {
	t.Helper()
	p, err := jr.File("acme-widgets", streamItem, lane.StreamExt)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(raw); err != nil {
		t.Fatal(err)
	}
}

func lines(l ...string) string { return strings.Join(l, "\n") + "\n" }

func poll(t *testing.T, l *LaneLog) LaneOutput {
	t.Helper()
	o, err := l.Poll()
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func plainOf(o LaneOutput) string {
	var out []string
	for _, b := range o.Blocks {
		out = append(out, b.Plain()...)
	}
	return strings.Join(out, "\n")
}

func TestLaneLogFoldsToolCallsAndEndsWithACard(t *testing.T) {
	jr, l := streamState(t, lanerec.RunnerHeadless)
	appendStream(t, jr, lines(lineTurn, lineText, lineCall, lineRead, lineWrite, lineOK, lineFail, lineDenied, lineRefuse, lineResult))
	o := poll(t, l)
	if !o.Headless {
		t.Fatal("not read as headless")
	}
	got := plainOf(o)
	for _, want := range []string{
		"turn: claim",
		"## Plan", "- run `go test`",
		"> Bash go test ./... echo done [ok]",
		"> Read /w/a.go [error]",
		"> Write /w/b.go [denied]",
		"turn ended: end_turn",
		"2 in, 30 cache write, 40 cache read, 5 out",
		"$0.50",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("a control character of the model's text came through: %q", got)
	}
	if n := strings.Count(got, "Write /w/b.go"); n != 1 {
		t.Errorf("the refused call is listed %d times:\n%s", n, got)
	}
	if o.Settled != len(o.Blocks) {
		t.Errorf("settled %d of %d", o.Settled, len(o.Blocks))
	}
}

func TestLaneLogReadsAGrowingStream(t *testing.T) {
	jr, l := streamState(t, lanerec.RunnerHeadless)
	if o := poll(t, l); len(o.Blocks) != 0 {
		t.Fatalf("blocks with no stream file: %v", o.Blocks)
	}
	appendStream(t, jr, lines(lineTurn, lineCall)+lineOK[:20])
	o := poll(t, l)
	if got := plainOf(o); !strings.Contains(got, "[running]") {
		t.Errorf("an unanswered call is not running:\n%s", got)
	}
	if o.Settled != 1 {
		t.Errorf("settled %d, want the turn marker only", o.Settled)
	}
	appendStream(t, jr, lineOK[20:]+"\nnot json\n"+lines(lineRead, lineTurn))
	got := plainOf(poll(t, l))
	for _, want := range []string{"go test ./... echo done [ok]", "/w/a.go [no result]"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if n := strings.Count(got, "go test"); n != 1 {
		t.Errorf("read a line twice:\n%s", got)
	}
}

func TestLaneLogOfAPaneLane(t *testing.T) {
	jr, l := streamState(t, "")
	if _, err := jr.Append("acme-widgets", streamItem, "failure", map[string]any{"reason": "verify failed"}); err != nil {
		t.Fatal(err)
	}
	if err := hook.WriteBeat(jr, lanerec.Info{Project: "acme-widgets", Item: streamItem}, hook.Beat{Time: testNow.Add(-12 * time.Second), Event: "PostToolUse", Tool: "Bash"}); err != nil {
		t.Fatal(err)
	}
	o := poll(t, l)
	if o.Headless {
		t.Fatal("a pane lane read as headless")
	}
	got := plainOf(o)
	for _, want := range []string{"failure", "verify failed"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if o.Beat == nil || o.Beat.Tool != "Bash" {
		t.Errorf("beat %+v", o.Beat)
	}
}

func TestLaneLogKeepsTheStreamOfAClosedLane(t *testing.T) {
	jr, l := streamState(t, lanerec.RunnerHeadless)
	appendStream(t, jr, lines(lineTurn, lineText))
	if err := lanerec.RemoveState(jr, "acme-widgets", streamItem); err != nil {
		t.Fatal(err)
	}
	if o := poll(t, l); !o.Headless || len(o.Blocks) != 2 {
		t.Fatalf("headless %v, blocks %d", o.Headless, len(o.Blocks))
	}
}

// openStream selects the lane's item, presses enter and delivers what the UI then reads.
func openStream(t *testing.T, w int, jr *journal.Journal) Model {
	t.Helper()
	// Outside a Rex block, so the hint line is the same wherever the test runs.
	m := New(Options{Theme: NewTheme(PlainGlyphs()), Now: func() time.Time { return testNow }, Lanes: LaneLogs(jr.Root, "acme-widgets"),
		Getenv: func(string) string { return "" }})
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: w, Height: 30})
	m = send(m, viewMsg{v: testView(), changed: true})
	m = selectItem(t, m, streamItem)
	next, cmd := m.Update(keyMsg("enter"))
	m = next.(Model)
	if cmd == nil {
		t.Fatalf("enter on a lane read nothing:\n%s", plain(m))
	}
	return send(m, cmd())
}

func TestSelectingAHeadlessLaneShowsItsStream(t *testing.T) {
	jr, _ := streamState(t, lanerec.RunnerHeadless)
	appendStream(t, jr, lines(lineTurn, lineText, lineCall, lineOK, lineResult))
	m := openStream(t, 120, jr)
	got := plain(m)
	for _, want := range []string{"Plan", "read the parser", "ok go test", "Write   refused"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"## Plan", "**the**"} {
		if strings.Contains(got, not) {
			t.Errorf("markdown not rendered, %q is on screen:\n%s", not, got)
		}
	}
	for i, line := range strings.Split(m.View().Content, "\n") {
		if w := ansi.StringWidth(line); w != 120 {
			t.Errorf("line %d is %d cells wide", i, w)
		}
	}
	if m = press(press(m, "esc"), "down"); selectedID(t, m) == streamItem {
		t.Errorf("esc did not give the keys back to the list:\n%s", plain(m))
	}
}

func TestStreamScrollsAndFollows(t *testing.T) {
	jr, _ := streamState(t, lanerec.RunnerHeadless)
	appendStream(t, jr, lines(lineTurn))
	for range 60 {
		appendStream(t, jr, lines(lineText))
	}
	appendStream(t, jr, lines(lineResult))
	m := openStream(t, 60, jr)
	if !strings.Contains(plain(m), "refused") {
		t.Fatalf("does not open at the end:\n%s", plain(m))
	}
	if m = press(m, "v"); !strings.Contains(plain(m), "tokens 2 in") {
		t.Fatalf("more detail does not keep to the end:\n%s", plain(m))
	}
	if m = press(m, "g"); !strings.Contains(plain(m), "Woken by the foreman to begin") {
		t.Errorf("g does not reach the start:\n%s", plain(m))
	}
	if m = press(m, "G"); !strings.Contains(plain(m), "tokens 2 in") {
		t.Errorf("G does not reach the end:\n%s", plain(m))
	}
}

func TestSelectingAPaneLaneSaysItHasNoStream(t *testing.T) {
	jr, _ := streamState(t, "")
	if _, err := jr.Append("acme-widgets", streamItem, "claim", nil); err != nil {
		t.Fatal(err)
	}
	got := plain(openStream(t, 120, jr))
	for _, want := range []string{"no stream", "claim", "no heartbeat"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
}
