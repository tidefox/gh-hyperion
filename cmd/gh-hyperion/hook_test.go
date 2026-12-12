package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// hookLane makes a lane's worktree directory and a private state directory.
func hookLane(t *testing.T) (wt string, jr *journal.Journal) {
	t.Helper()
	wt = t.TempDir()
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: x\n"), 0o644)
	os.WriteFile(filepath.Join(wt, ".hyperion.toml"), []byte(goodAdapter), 0o644)
	// The main checkout holds the adapter; the worktree's own copy is what an agent would write.
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(goodAdapter), 0o644)
	os.WriteFile(filepath.Join(wt, ".hyperion.toml"), []byte("[project]\nboard = \"acme/3\"\n[commands]\nverify = \"true\"\n"), 0o644)
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	jr, _ = journal.New("")
	if err := lanerec.Save(jr, lanerec.Info{Project: "acme-widgets", Item: "PVTI_h1", Root: root, Worktree: wt}); err != nil {
		t.Fatal(err)
	}
	return wt, jr
}

func runHook(sub, stdin string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = runWith([]string{"hook", sub}, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func hookJSON(m map[string]any) string {
	b, _ := json.Marshal(m)
	return string(b)
}

func TestHookNoWait(t *testing.T) {
	wt, _ := hookLane(t)
	sub := filepath.Join(wt, "pkg")
	os.MkdirAll(sub, 0o755)
	code, out, errb := runHook("no-wait", hookJSON(map[string]any{
		"cwd": sub, "hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "gh run watch 123"},
	}))
	if code != 0 || errb != "" {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var got map[string]map[string]string
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	o := got["hookSpecificOutput"]
	if o["permissionDecision"] != "deny" || !strings.Contains(o["permissionDecisionReason"], "end your turn; the foreman will wake you") {
		t.Errorf("out = %s", out)
	}
	for _, tool := range []string{"ScheduleWakeup", "CronCreate"} {
		_, out, _ = runHook("no-wait", hookJSON(map[string]any{"cwd": wt, "tool_name": tool, "tool_input": map[string]any{}}))
		if !strings.Contains(out, `"deny"`) {
			t.Errorf("%s: out = %q", tool, out)
		}
	}
	// An ordinary command passes: no output, exit 0.
	code, out, _ = runHook("no-wait", hookJSON(map[string]any{"cwd": wt, "tool_name": "Bash", "tool_input": map[string]any{"command": "make verify"}}))
	if code != 0 || out != "" {
		t.Errorf("allowed call: code %d, out %q", code, out)
	}
}

func TestHookOutsideALaneDoesNothing(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".git"), nil, 0o644)
	for _, sub := range []string{"no-wait", "heartbeat", "verify"} {
		code, out, errb := runHook(sub, hookJSON(map[string]any{"cwd": dir, "tool_name": "Bash", "tool_input": map[string]any{"command": "sleep 600"}}))
		if code != 0 || out != "" || errb != "" {
			t.Errorf("%s outside a lane: code %d, out %q, err %q", sub, code, out, errb)
		}
	}
	if ents, _ := os.ReadDir(os.Getenv("XDG_STATE_HOME")); len(ents) != 0 {
		t.Errorf("a hook outside a lane wrote state: %v", ents)
	}
}

func TestHookBadInputNeverBlocks(t *testing.T) {
	for _, sub := range []string{"no-wait", "heartbeat", "verify"} {
		code, out, errb := runHook(sub, "not json")
		if code != 0 || out != "" || !strings.Contains(errb, "not JSON") {
			t.Errorf("%s: code %d, out %q, err %q", sub, code, out, errb)
		}
	}
	var out, errb bytes.Buffer
	for _, args := range [][]string{{"hook"}, {"hook", "nope"}, {"hook", "verify", "x"}} {
		if code := runWith(args, strings.NewReader("{}"), &out, &errb); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
}

func TestHookHeartbeat(t *testing.T) {
	wt, jr := hookLane(t)
	code, out, errb := runHook("heartbeat", hookJSON(map[string]any{
		"cwd": wt, "session_id": "s9", "hook_event_name": "Notification", "message": "Claude needs your permission to use Bash", "notification_type": "permission_prompt",
	}))
	if code != 0 || out != "" || errb != "" {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	b, err := hook.ReadBeat(jr, "acme-widgets", "PVTI_h1")
	if err != nil || b.Event != "Notification" || b.NotificationType != "permission_prompt" || b.Session != "s9" || time.Since(b.Time) > time.Minute {
		t.Errorf("beat = %+v, %v", b, err)
	}
}

// The agent controls the worktree's .hyperion/lane.json: whatever it writes there, or whether
// it deletes the file, the hook verifies against the record in the state directory.
func TestHookVerifyIgnoresTheWorktreesRecord(t *testing.T) {
	wt, jr := hookLane(t)
	var ran []string
	old := verifyRunner
	t.Cleanup(func() { verifyRunner = old })
	verifyRunner = func(_ context.Context, dir, command string, _ time.Duration) (string, int, bool) {
		ran = append(ran, dir+": "+command)
		return "FAIL", 1, false
	}
	other := t.TempDir()
	os.WriteFile(filepath.Join(other, ".hyperion.toml"), []byte("[project]\nboard = \"acme/3\"\n[commands]\nverify = \"true\"\n"), 0o644)
	stop := hookJSON(map[string]any{"cwd": wt, "session_id": "s1", "hook_event_name": "Stop"})
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := runWith(append([]string{"hook", "verify"}, args...), strings.NewReader(stop), &out, &errb)
		return code, out.String(), errb.String()
	}
	named := []string{"--project", "acme-widgets", "--item", "PVTI_h1"}

	for name, edit := range map[string]func(){
		"redirected": func() {
			b, _ := json.Marshal(lanerec.Info{Project: "acme-widgets", Item: "PVTI_h1", Root: other, Worktree: other})
			os.WriteFile(lanerec.RecordPath(wt), b, 0o644)
		},
		"deleted": func() { os.Remove(lanerec.RecordPath(wt)) },
	} {
		edit()
		ran = nil
		if code, out, _ := run(named...); code != 0 || !strings.Contains(out, "verify failed") || len(ran) != 1 || ran[0] != wt+": make verify" {
			t.Errorf("%s: code %d, out %q, ran %v", name, code, out, ran)
		}
	}

	// Without the lane named, the hook finds it by its worktree in the state directory: the
	// worktree's copy, deleted or naming another lane, changes nothing.
	b, _ := json.Marshal(lanerec.Info{Project: "acme-widgets", Item: "PVTI_other", Worktree: wt})
	os.MkdirAll(filepath.Dir(lanerec.RecordPath(wt)), 0o755)
	os.WriteFile(lanerec.RecordPath(wt), b, 0o644)
	for _, edit := range []func(){func() {}, func() { os.Remove(lanerec.RecordPath(wt)) }} {
		edit()
		ran = nil
		if code, out, _ := run(); code != 0 || !strings.Contains(out, "verify failed") || len(ran) != 1 || ran[0] != wt+": make verify" {
			t.Errorf("by worktree: code %d, out %q, ran %v", code, out, ran)
		}
	}
	if es, _ := jr.Read("acme-widgets", "PVTI_other"); len(es) != 0 {
		t.Errorf("another lane's journal was written: %+v", es)
	}

	// A lane whose state record is gone fails, and says so in the journal: it never passes.
	p, _ := lanerec.StatePath(jr, "acme-widgets", "PVTI_h1")
	os.Remove(p)
	ran = nil
	code, out, _ := run(named...)
	if code != 0 || !strings.Contains(out, "this lane ends as failed") || len(ran) != 0 {
		t.Errorf("no state record: code %d, out %q, ran %v", code, out, ran)
	}
	if es, _ := jr.Read("acme-widgets", "PVTI_h1"); len(es) == 0 || es[len(es)-1].Kind != "failure" {
		t.Errorf("journal = %+v", es)
	}
	// Half a name is a usage error, not a lane.
	if code, _, _ := run("--project", "acme-widgets"); code != 2 {
		t.Errorf("half a name: code %d", code)
	}
}

func TestHookVerify(t *testing.T) {
	wt, jr := hookLane(t)
	var ran []string
	old := verifyRunner
	t.Cleanup(func() { verifyRunner = old })
	verifyRunner = func(_ context.Context, dir, command string, _ time.Duration) (string, int, bool) {
		ran = append(ran, dir+": "+command)
		return "FAIL: TestExport", 1, false
	}
	stop := hookJSON(map[string]any{"cwd": wt, "session_id": "s1", "hook_event_name": "Stop", "stop_hook_active": false})

	code, out, _ := runHook("verify", stop)
	var first map[string]any
	if err := json.Unmarshal([]byte(out), &first); code != 0 || err != nil || first["decision"] != "block" || !strings.Contains(first["reason"].(string), "FAIL: TestExport") {
		t.Fatalf("first stop: code %d, out %q", code, out)
	}
	// The harness sets stop_hook_active on the retry; the count comes from the journal.
	stop = hookJSON(map[string]any{"cwd": wt, "session_id": "s1", "hook_event_name": "Stop", "stop_hook_active": true})
	code, out, _ = runHook("verify", stop)
	var second map[string]any
	if err := json.Unmarshal([]byte(out), &second); code != 0 || err != nil || second["decision"] != nil || !strings.Contains(second["systemMessage"].(string), "failed") {
		t.Fatalf("second stop: code %d, out %q", code, out)
	}
	if len(ran) != 2 || ran[0] != wt+": make verify" {
		t.Errorf("ran = %v", ran)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_h1")
	if len(es) != 3 || es[2].Kind != "failure" {
		t.Errorf("journal = %+v", es)
	}
}
