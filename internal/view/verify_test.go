package view

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

const verifyCmd = "go vet ./... && go test ./..."

const turnLine = `{"type":"hyperion","subtype":"turn","wake":"claim"}`

// at is a stream time, minutes and seconds after 11:00 on the fixture's day.
func at(clock string) string { return "2026-12-20T11:" + clock + "Z" }

func bashCall(clock, id, command string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":%q}}]}}`, at(clock), id, command)
}

func callResult(clock, id string, isError bool) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"content":[{"type":"tool_result","tool_use_id":%q,"is_error":%v}]},"tool_use_result":"x"}`, at(clock), id, isError)
}

func refusedResult(clock, id string) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"content":[{"type":"tool_result","tool_use_id":%q,"is_error":true}]},"tool_use_result":"x","tool_result_meta":[{"id":%q,"non_execution_kind":"user-rejected"}]}`, at(clock), id, id)
}

func stopHook(clock, subtype, output string) string {
	return fmt.Sprintf(`{"type":"system","subtype":%q,"hook_id":"h1","hook_name":"Stop","hook_event":"Stop","output":%q,"exit_code":0,"written_at":%q}`, subtype, output, at(clock))
}

// verifyLane is a headless lane of PVTI_a, claimed at 11:00, with the status and contract given.
type verifyLane struct {
	t    *testing.T
	root string
	jr   *journal.Journal
}

func newVerifyLane(t *testing.T, status, block string) verifyLane {
	t.Helper()
	root := t.TempDir()
	jr, err := journal.New(root)
	if err != nil {
		t.Fatal(err)
	}
	items := []board.Item{{ID: "PVTI_a", Title: "a", Status: status, Lane: "1", Body: "```hyperion\n" + block + "\n```\n"}}
	if err := foreman.WriteSnapshot(jr, foreman.BuildSnapshot("acme-widgets", fixtureNow, items, nil, nil)); err != nil {
		t.Fatal(err)
	}
	l := verifyLane{t, root, jr}
	l.journal("00:00", lanerec.KindClaim, map[string]any{"lane": "1"})
	l.journal("00:01", usage.KindHeadlessTurn, nil)
	l.stream(turnLine)
	return l
}

func (l verifyLane) journal(clock, kind string, fields map[string]any) {
	l.t.Helper()
	when, err := time.Parse(time.RFC3339, at(clock))
	if err != nil {
		l.t.Fatal(err)
	}
	l.jr.Now = func() time.Time { return when }
	if _, err := l.jr.Append("acme-widgets", "PVTI_a", kind, fields); err != nil {
		l.t.Fatal(err)
	}
}

func (l verifyLane) stream(lines ...string) {
	l.t.Helper()
	for _, s := range lines {
		writeStream(l.t, l.root, s+"\n")
	}
}

func (l verifyLane) view() View {
	return build(l.t, Options{Root: l.root, Project: "acme-widgets", Now: fixtureNow, Verify: verifyCmd})
}

const verifyBlock = `acceptance = ["one row per widget", "Full verify passes"]
done_when = "not used"`

func TestChecksFollowTheVerify(t *testing.T) {
	l := newVerifyLane(t, board.InProgress, verifyBlock)
	want := func(when, state string) {
		t.Helper()
		got := factsItem(t, l.view(), "PVTI_a").Checks
		if w := []Check{{"one row per widget", CheckOpen}, {"Full verify passes", state}}; !reflect.DeepEqual(got, w) {
			t.Errorf("%s: checks = %+v, want %+v", when, got, w)
		}
	}
	want("before any verify", CheckOpen)
	l.stream(bashCall("10:00", "t1", "cd widget && "+verifyCmd+" 2>&1 | tail"))
	want("while the lane runs it", CheckNow)
	l.stream(callResult("12:00", "t1", false))
	want("after the lane's own run, which journals nothing", CheckOpen)
	l.stream(stopHook("13:00", "hook_started", ""))
	want("while the Stop hook runs it", CheckNow)
	l.journal("15:00", lanerec.KindVerifyPassed, nil)
	l.stream(stopHook("15:00", "hook_response", ""))
	want("after it passed", CheckMet)
	l.journal("16:00", lanerec.KindVerifyFailed, nil)
	want("after a later one failed", CheckOpen)
	// A turn killed in mid-verify leaves no result in the stream.
	l.stream(bashCall("17:00", "t2", verifyCmd))
	l.journal("30:00", lanerec.KindFailure, map[string]any{"reason": "time limit"})
	want("after the turn was killed", CheckOpen)
	l.journal("31:00", lanerec.KindVerifyPassed, nil)
	want("after a pass", CheckMet)
	l.journal("32:00", lanerec.KindClaim, nil)
	want("in a new run", CheckOpen)
	l.journal("33:00", lanerec.KindVerifyPassed, nil)
	l.journal("34:00", lanerec.KindClose, map[string]any{"stopped": true})
	want("after the lane was stopped", CheckOpen)
}

func TestChecksOfADoneItemAreMet(t *testing.T) {
	got := factsItem(t, newVerifyLane(t, board.Done, `done_when = "one row per widget"`).view(), "PVTI_a").Checks
	if want := []Check{{"one row per widget", CheckMet}}; !reflect.DeepEqual(got, want) {
		t.Errorf("checks = %+v, want %+v", got, want)
	}
}

func TestAboutVerify(t *testing.T) {
	for text, want := range map[string]bool{
		"Full verify passes":            true,
		"the full verify passes.":       true,
		"`" + verifyCmd + "` passes":    true,
		"verify is green":               true,
		"tests pass":                    false,
		"verify that a row is written":  false,
		"export works; verify passes":   false,
		"a failed verify wakes no lane": false,
	} {
		if got := aboutVerify(text, verifyCmd); got != want {
			t.Errorf("aboutVerify(%q) = %v", text, got)
		}
	}
}

func TestRunsVerify(t *testing.T) {
	for command, want := range map[string]bool{
		verifyCmd: true,
		"cd widget; " + verifyCmd + " 2>&1 | tail":    true,
		"(" + verifyCmd + ")":                         true,
		"go vet ./... && go test ./widget":            false,
		verifyCmd + " -run TestExport":                false,
		"echo " + verifyCmd:                           false,
		"cat > check.sh <<'EOF'\n" + verifyCmd + "\n": false,
	} {
		if got := RunsVerify(command, verifyCmd); got != want {
			t.Errorf("RunsVerify(%q) = %v", command, got)
		}
	}
	if RunsVerify("ls", "") {
		t.Error("no verify command matches a call")
	}
}

func TestVerifyTookIsTheLatestPass(t *testing.T) {
	l := newVerifyLane(t, board.InProgress, verifyBlock)
	took := func(when string, want time.Duration) {
		t.Helper()
		if got := l.view().VerifyTook; got != want {
			t.Errorf("%s: took %s, want %s", when, got, want)
		}
	}
	took("no verify", 0)
	l.stream(bashCall("10:00", "t1", verifyCmd), callResult("11:30", "t1", false))
	took("the lane's own", 90*time.Second)
	l.stream(bashCall("12:00", "t2", verifyCmd), callResult("12:05", "t2", true))
	took("a failed one is not a whole one", 90*time.Second)
	l.stream(stopHook("13:00", "hook_started", ""), stopHook("15:00", "hook_response", ""))
	took("the Stop hook's", 2*time.Minute)
	l.stream(stopHook("16:00", "hook_started", ""), stopHook("16:10", "hook_response", `{"decision":"block"}`))
	took("a Stop hook that blocked", 2*time.Minute)
}
