package driver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func parseFixture(t *testing.T, d Driver, path string) []StreamEvent {
	t.Helper()
	p, ok := d.(StreamParser)
	if !ok {
		t.Fatalf("%s reports Headless but has no stream parser", d.Name())
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	evs, err := p.ParseStream(f)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return evs
}

func kinds(evs []StreamEvent) []StreamKind {
	var ks []StreamKind
	for _, e := range evs {
		ks = append(ks, e.Kind)
	}
	return ks
}

func ofKind(evs []StreamEvent, k StreamKind) []StreamEvent {
	var out []StreamEvent
	for _, e := range evs {
		if e.Kind == k {
			out = append(out, e)
		}
	}
	return out
}

func TestClaudeCapsReportHeadless(t *testing.T) {
	if !(Claude{}).Caps().Headless {
		t.Error("the Claude Code driver must declare Headless")
	}
	if (Agy{}).Caps().Headless {
		t.Error("agy has no headless stream and must not declare Headless")
	}
}

// TestConformanceStream runs the parser of every driver that declares Headless on the recorded
// streams: a headless driver with no parser, or none that reads the fixtures, fails.
func TestConformanceStream(t *testing.T) {
	var ran int
	for _, name := range Names() {
		d, err := Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if !d.Caps().Headless {
			if _, ok := d.(StreamParser); ok {
				t.Errorf("%s has a stream parser but does not declare Headless", name)
			}
			continue
		}
		paths, _ := filepath.Glob(filepath.Join("testdata", d.Name()+"-headless-*.jsonl"))
		if len(paths) == 0 {
			t.Fatalf("%s declares Headless and has no recorded stream", name)
		}
		for _, p := range paths {
			t.Run(name+"/"+filepath.Base(p), func(t *testing.T) {
				evs := parseFixture(t, d, p)
				ks := kinds(evs)
				if len(ks) == 0 || ks[0] != StreamSession || ks[len(ks)-1] != StreamTurnEnd {
					t.Fatalf("a turn opens with its session and ends with turn_end, got %v", ks)
				}
				for _, k := range []StreamKind{StreamSession, StreamText, StreamToolCall, StreamToolResult, StreamUsage} {
					if len(ofKind(evs, k)) == 0 {
						t.Errorf("no %s event in %s", k, p)
					}
				}
				if got := len(ofKind(evs, StreamTurnEnd)); got != 1 {
					t.Errorf("want one turn_end, got %d", got)
				}
			})
			ran++
		}
	}
	if ran == 0 {
		t.Fatal("no driver declares Headless")
	}
}

func TestClaudeStreamRetryFixture(t *testing.T) {
	evs := parseFixture(t, Claude{}, filepath.Join("testdata", "claude-headless-retry.jsonl"))

	if s := ofKind(evs, StreamSession); len(s) != 1 || s[0].Session != "00000000-0000-0000-0000-000000000001" || s[0].Model != "claude-sonnet-5-5" {
		t.Errorf("session event: %+v", s)
	}

	calls := ofKind(evs, StreamToolCall)
	if len(calls) != 3 || calls[0].Tool != "Write" || calls[0].ToolID != "toolu_01" || calls[1].Tool != "Bash" || calls[2].ToolID != "toolu_03" {
		t.Fatalf("tool calls: %+v", calls)
	}
	var in struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(calls[1].Input, &in); err != nil || in.Command != "git push origin HEAD" {
		t.Errorf("the tool call keeps its input: %q %v", calls[1].Input, err)
	}

	res := ofKind(evs, StreamToolResult)
	if len(res) != 3 {
		t.Fatalf("tool results: %+v", res)
	}
	if res[0].ToolID != "toolu_01" || res[0].IsError || !strings.HasPrefix(res[0].Text, "File created successfully") {
		t.Errorf("first result: %+v", res[0])
	}
	if res[1].ToolID != "toolu_02" || !res[1].IsError || !strings.Contains(res[1].Text, "git push origin HEAD") {
		t.Errorf("a refused call's result is an error: %+v", res[1])
	}

	if txt := ofKind(evs, StreamText); len(txt) != 3 || !strings.Contains(txt[0].Text, "hello.txt") {
		t.Errorf("text events: %+v", txt)
	}
	// Thinking blocks and the Stop hook's feedback message are not text the lane said.
	for _, e := range ofKind(evs, StreamText) {
		if strings.Contains(e.Text, "Stop hook feedback") {
			t.Errorf("a user message was reported as text: %q", e.Text)
		}
	}

	// Each refusal comes out once, though the stream says it twice (an event and the result's list).
	den := ofKind(evs, StreamPermissionDenied)
	if len(den) != 2 || den[0].Tool != "Bash" || den[0].ToolID != "toolu_02" || den[1].ToolID != "toolu_03" ||
		!strings.Contains(den[0].Text, "git push origin HEAD") {
		t.Errorf("permission denials: %+v", den)
	}

	u := ofKind(evs, StreamUsage)
	if len(u) != 1 || u[0].Usage == nil {
		t.Fatalf("usage events: %+v", u)
	}
	if *u[0].Usage != (TokenUsage{Input: 8, CacheWrite: 16089, CacheRead: 91373, Output: 820}) {
		t.Errorf("usage: %+v", *u[0].Usage)
	}
	if u[0].CostUSD != 0.08170930000000001 {
		t.Errorf("cost: %v", u[0].CostUSD)
	}

	if end := ofKind(evs, StreamTurnEnd); len(end) != 1 || end[0].Reason != "end_turn" {
		t.Errorf("turn end: %+v", end)
	}
}

func TestClaudeStreamFailFixture(t *testing.T) {
	evs := parseFixture(t, Claude{}, filepath.Join("testdata", "claude-headless-fail.jsonl"))
	if len(ofKind(evs, StreamPermissionDenied)) != 0 {
		t.Errorf("the failed-verify turn has no refusal: %+v", ofKind(evs, StreamPermissionDenied))
	}
	u := ofKind(evs, StreamUsage)
	if len(u) != 1 || *u[0].Usage != (TokenUsage{Input: 6, CacheWrite: 15282, CacheRead: 62362, Output: 215}) || u[0].CostUSD != 0.06952620000000001 {
		t.Errorf("usage: %+v", u)
	}
}

// The result event reads `success` after a failed verify, so the parser must give a runner
// nothing to read a verdict from: the same stream with the result's subtype and is_error changed
// parses to the same events, and a turn end has no field a runner could mistake for one.
func TestClaudeStreamNeverReadsAVerdictFromTheResult(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "claude-headless-fail.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		if string(m["type"]) == `"result"` {
			if string(m["subtype"]) != `"success"` {
				t.Fatalf("the fixture's result should read success, got %s", m["subtype"])
			}
			m["subtype"] = json.RawMessage(`"error_during_execution"`)
			m["is_error"] = json.RawMessage(`true`)
			if l2, err := json.Marshal(m); err != nil {
				t.Fatal(err)
			} else {
				l = string(l2)
			}
		}
		lines = append(lines, l)
	}
	got, err := Claude{}.ParseStream(strings.NewReader(strings.Join(lines, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	want := parseFixture(t, Claude{}, filepath.Join("testdata", "claude-headless-fail.jsonl"))
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the result's subtype changed what the parser reports:\n got %+v\nwant %+v", got, want)
	}
	for _, f := range []string{"Success", "Failed", "Failure", "OK", "Subtype", "Verdict", "Status"} {
		if _, ok := reflect.TypeOf(StreamEvent{}).FieldByName(f); ok {
			t.Errorf("StreamEvent has a %s field: a turn end must not carry a verdict", f)
		}
	}
}

func TestClaudeStreamEdges(t *testing.T) {
	// A refusal that only the result lists is still reported, once.
	in := `{"type":"result","stop_reason":"end_turn","permission_denials":[{"tool_name":"Bash","tool_use_id":"toolu_09","tool_input":{"command":"x"}}]}`
	evs, err := Claude{}.ParseStream(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(evs); !reflect.DeepEqual(got, []StreamKind{StreamPermissionDenied, StreamTurnEnd}) || evs[0].ToolID != "toolu_09" {
		t.Errorf("events: %+v", evs)
	}

	// A tool result's content may be a list of text blocks; blank lines and unknown types pass.
	in = "\n" + `{"type":"rate_limit_event"}` + "\n" +
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"a"},{"type":"text","text":"b"}]}]}}` + "\n" +
		`{"type":"user","message":{"role":"user","content":"plain"}}` + "\n"
	evs, err = Claude{}.ParseStream(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Text != "a\nb" {
		t.Errorf("events: %+v", evs)
	}

	// A line that is not JSON is an error naming its line, and the events before it are kept.
	evs, err = Claude{}.ParseStream(strings.NewReader(`{"type":"system","subtype":"init","session_id":"s"}` + "\n" + "not json\n"))
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("want an error naming line 2, got %v", err)
	}
	if len(evs) != 1 {
		t.Errorf("events before the bad line: %+v", evs)
	}
}
