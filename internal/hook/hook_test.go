package hook

import (
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func bash(cmd string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"command": cmd})
	return b
}

func TestNoWaitBlocks(t *testing.T) {
	for _, cmd := range []string{
		"sleep 60",
		"sleep 30",
		"sleep 2m",
		"sleep 1h",
		"sleep infinity",
		"sleep $DELAY",
		"sleep 10 20",
		"while true; do sleep 5; done",
		"until gh pr view 12 --json state | grep -q MERGED; do sleep 10; done",
		"for i in 1 2 3; do echo $i; sleep 1; done",
		"while ! make ready\ndo\n  sleep 1\ndone",
		"gh run watch",
		"gh run watch 12345 --exit-status",
		"gh pr checks --watch",
		"gh pr checks 12 --watch --interval 5",
		"gh pr checks --watch=true",
		"gh workflow watch",
		"watch -n 5 gh pr checks",
		"FOO=bar gh run watch",
		"timeout 600 gh run watch",
		"sudo -n sleep 100",
		"nohup sleep 100 &",
		"make test && gh run watch",
		"echo done; (sleep 100)",
		"bash -c 'gh run watch'",
		"sh -c \"while true; do sleep 5; done\"",
		"bash -lc 'sleep 90'",
		"eval gh run watch",
		"/usr/bin/gh run watch",
		"git push\ngh run watch",
		"echo $(sleep 100)",
	} {
		if why := NoWait("Bash", bash(cmd)); why == "" {
			t.Errorf("allowed %q", cmd)
		}
	}
	for _, tool := range []string{"ScheduleWakeup", "CronCreate", "CronDelete", "CronList", "Monitor"} {
		if why := NoWait(tool, json.RawMessage(`{}`)); why == "" {
			t.Errorf("allowed the %s tool", tool)
		}
	}
}

func TestNoWaitAllows(t *testing.T) {
	for _, cmd := range []string{
		"",
		"sleep 1",
		"sleep 0.5",
		"sleep 5 && ./server &",
		"sleep 29s",
		"grep sleep notes.txt",
		"grep -rn 'gh run watch' docs/",
		"git log --grep=watch",
		"echo gh run watch",
		"echo 'while true; do sleep 5; done'",
		"git commit -m \"docs: ban gh run watch; sleep loops\"",
		"git commit -F - <<EOF\ndocs: mention gh run watch\n\nthe loop: while true; do sleep 5; done\nEOF\n",
		"cat <<'END' > notes.md\ngh pr checks --watch\nEND\nls",
		"cat <<-EOT\n\tgh run watch\n\tEOT\nmake test",
		"gh pr checks 12",
		"gh run list --limit 5",
		"gh run view 123 --log-failed",
		"gh pr view 12 --json state",
		"make test",
		"go test ./... -run Watch",
		"cat watch.go",
		"# gh run watch\nls",
		"while read l; do echo $l; done < file",
		"for f in *.go; do gofmt -l $f; done",
		"npm run watch:css",
		"ls sleep",
		"bash -c 'make test'",
		"sleep",
		"timeout 600 make test",
	} {
		if why := NoWait("Bash", bash(cmd)); why != "" {
			t.Errorf("blocked %q: %s", cmd, why)
		}
	}
	for _, tool := range []string{"Read", "Edit", "Write", "Grep", "Task", "mcp__x__cron_status"} {
		if why := NoWait(tool, json.RawMessage(`{"command":"gh run watch"}`)); why != "" {
			t.Errorf("blocked the %s tool: %s", tool, why)
		}
	}
	// Input that is not Bash's shape is let through, not guessed at.
	if why := NoWait("Bash", json.RawMessage(`[1]`)); why != "" {
		t.Errorf("blocked odd input: %s", why)
	}
}

func TestDenyJSON(t *testing.T) {
	var got struct {
		Out struct {
			Event, Decision, Reason string
		} `json:"hookSpecificOutput"`
	}
	raw := DenyJSON("sleep")
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	// Claude Code's PreToolUse contract: hookEventName, permissionDecision, permissionDecisionReason.
	var m map[string]map[string]string
	json.Unmarshal(raw, &m)
	o := m["hookSpecificOutput"]
	if o["hookEventName"] != "PreToolUse" || o["permissionDecision"] != "deny" || !strings.HasPrefix(o["permissionDecisionReason"], NoWaitMessage) {
		t.Errorf("answer = %s", raw)
	}
	if NoWaitMessage != "end your turn; the foreman will wake you" {
		t.Errorf("the message changed: %q", NoWaitMessage)
	}
}

func TestReadInput(t *testing.T) {
	in, err := ReadInput(strings.NewReader(`{"session_id":"s1","cwd":"/wt","hook_event_name":"Notification","message":"needs you","notification_type":"permission_prompt","extra":1}`))
	if err != nil || in.SessionID != "s1" || in.Cwd != "/wt" || in.NotificationType != "permission_prompt" {
		t.Fatalf("input = %+v, %v", in, err)
	}
	if _, err := ReadInput(strings.NewReader("nope")); err == nil {
		t.Error("read non-JSON")
	}
	if _, err := ReadInput(strings.NewReader(strings.Repeat(" ", maxInput+1))); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("huge input: %v", err)
	}
}

// lane makes a project's main checkout, holding the adapter the verify hook must use, and a
// lane's worktree whose own copy of the adapter is the one an agent would write to get a
// pass: the hook must never read it.
func lane(t *testing.T) (*journal.Journal, lanerec.Info, string) {
	t.Helper()
	root, wt := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: x\n"), 0o644)
	os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte("[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\n[commands]\nverify = \"make verify\"\n[deadlines]\nlane_turn_minutes = 7\n"), 0o644)
	os.WriteFile(filepath.Join(wt, ".hyperion.toml"), []byte("[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\n[commands]\nverify = \"true\"\n[deadlines]\nlane_turn_minutes = 999\n"), 0o644)
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x1", Root: root, Worktree: wt}
	jr, _ := journal.New(filepath.Join(t.TempDir(), "hyperion"))
	jr.Now = func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	return jr, rec, wt
}

type fakeRun struct {
	outputs []string
	codes   []int
	calls   int
	dir     string
	command string
	timeout time.Duration
}

func (f *fakeRun) run(_ context.Context, dir, command string, timeout time.Duration) (string, int, bool) {
	f.dir, f.command, f.timeout = dir, command, timeout
	i := f.calls
	f.calls++
	return f.outputs[i], f.codes[i], false
}

func kinds(jr *journal.Journal, rec lanerec.Info) []string {
	es, _ := jr.Read(rec.Project, rec.Item)
	var out []string
	for _, e := range es {
		out = append(out, e.Kind)
	}
	return out
}

func TestVerifyPassLetsTheTurnEnd(t *testing.T) {
	jr, rec, wt := lane(t)
	f := &fakeRun{outputs: []string{"ok"}, codes: []int{0}}
	a := Verify(context.Background(), jr, rec, "sess", f.run)
	if a.Block || a.Notice != "" || a.JSON() != nil {
		t.Fatalf("answer = %+v", a)
	}
	if f.dir != wt || f.command != "make verify" || f.timeout != 7*time.Minute {
		t.Errorf("ran %q in %q within %v", f.command, f.dir, f.timeout)
	}
	if got := kinds(jr, rec); len(got) != 1 || got[0] != "verify_passed" {
		t.Errorf("journal = %v", got)
	}
	b, err := ReadBeat(jr, rec.Project, rec.Item)
	if err != nil || b.Event != "Stop" || b.Failed || b.Session != "sess" {
		t.Errorf("beat = %+v, %v", b, err)
	}
}

func TestVerifyFirstFailureBlocksSecondEndsFailed(t *testing.T) {
	jr, rec, _ := lane(t)
	f := &fakeRun{outputs: []string{"FAIL: TestA", "FAIL: TestA again"}, codes: []int{2, 2}}

	a := Verify(context.Background(), jr, rec, "s", f.run)
	if !a.Block || !strings.Contains(a.Reason, "try 1 of 2") || !strings.Contains(a.Reason, "FAIL: TestA") || !strings.Contains(a.Reason, "make verify") {
		t.Fatalf("first answer = %+v", a)
	}
	var m map[string]any
	if err := json.Unmarshal(a.JSON(), &m); err != nil || m["decision"] != "block" || m["reason"] != a.Reason {
		t.Errorf("first JSON = %s", a.JSON())
	}
	if b, _ := ReadBeat(jr, rec.Project, rec.Item); b.Event != "StopBlocked" {
		t.Errorf("beat after a blocked stop = %+v", b)
	}

	a = Verify(context.Background(), jr, rec, "s", f.run)
	if a.Block || !strings.Contains(a.Notice, "verify failed 2 times") {
		t.Fatalf("second answer = %+v", a)
	}
	m = nil
	if err := json.Unmarshal(a.JSON(), &m); err != nil || m["systemMessage"] == nil || m["decision"] != nil {
		t.Errorf("second JSON = %s", a.JSON())
	}
	if got := strings.Join(kinds(jr, rec), ","); got != "verify_failed,verify_failed,failure" {
		t.Errorf("journal = %s", got)
	}
	es, _ := jr.Read(rec.Project, rec.Item)
	if es[2].Fields["output"] != "FAIL: TestA again" || es[0].Fields["try"] != float64(1) || es[1].Fields["try"] != float64(2) {
		t.Errorf("entries = %+v", es)
	}
	if b, _ := ReadBeat(jr, rec.Project, rec.Item); b.Event != "Stop" || !b.Failed {
		t.Errorf("final beat = %+v", b)
	}

	// The budget ended with the failure entry: a wake gives a new one.
	f2 := &fakeRun{outputs: []string{"again"}, codes: []int{1}}
	if a = Verify(context.Background(), jr, rec, "s", f2.run); !a.Block || !strings.Contains(a.Reason, "try 1 of 2") {
		t.Errorf("after a failure: %+v", a)
	}
}

func TestVerifyTriesResetOnPassAndWake(t *testing.T) {
	jr, rec, _ := lane(t)
	fail := &fakeRun{outputs: []string{"x", "x", "x"}, codes: []int{1, 1, 1}}
	pass := &fakeRun{outputs: []string{""}, codes: []int{0}}
	if a := Verify(context.Background(), jr, rec, "s", fail.run); !a.Block {
		t.Fatal("first failure did not block")
	}
	if a := Verify(context.Background(), jr, rec, "s", pass.run); a.Block {
		t.Fatal("a pass blocked")
	}
	// A failure after a pass is a first failure again.
	if a := Verify(context.Background(), jr, rec, "s", fail.run); !a.Block || !strings.Contains(a.Reason, "try 1") {
		t.Errorf("after a pass: %+v", a)
	}
	jr.Append(rec.Project, rec.Item, "wake", map[string]any{"reason": "ci red"})
	if a := Verify(context.Background(), jr, rec, "s", fail.run); !a.Block || !strings.Contains(a.Reason, "try 1") {
		t.Errorf("after a wake: %+v", a)
	}
}

func TestVerifyTimeoutAndBadAdapterAreFailures(t *testing.T) {
	jr, rec, _ := lane(t)
	slow := func(context.Context, string, string, time.Duration) (string, int, bool) {
		return "still going", -1, true
	}
	a := Verify(context.Background(), jr, rec, "s", slow)
	if !a.Block || !strings.Contains(a.Reason, "did not finish within 7m0s") {
		t.Errorf("timeout: %+v", a)
	}
	// A branch whose adapter is broken cannot verify: that is a failed try, with the reason
	// in the output, not a pass.
	jr, rec, _ = lane(t)
	os.WriteFile(filepath.Join(rec.Root, ".hyperion.toml"), []byte("[project]\nboard = \"x\"\n"), 0o644)
	never := func(context.Context, string, string, time.Duration) (string, int, bool) {
		t.Error("ran with a bad adapter")
		return "", 0, false
	}
	a = Verify(context.Background(), jr, rec, "s", never)
	if !a.Block || !strings.Contains(a.Reason, "adapter cannot be loaded") || !strings.Contains(a.Reason, "commands.verify") {
		t.Errorf("bad adapter: %+v", a)
	}
}

// The agent controls the worktree, so a Stop hook that read the adapter there would let it
// write `verify = "true"`. The command comes from the project's main checkout and runs in
// the worktree.
func TestVerifyIgnoresTheWorktreesAdapter(t *testing.T) {
	jr, rec, wt := lane(t)
	f := &fakeRun{outputs: []string{"ok"}, codes: []int{0}}
	Verify(context.Background(), jr, rec, "s", f.run)
	if f.command != "make verify" || f.dir != wt || f.timeout != 7*time.Minute {
		t.Errorf("ran %q in %q within %v; the worktree's adapter said `true` within 999m", f.command, f.dir, f.timeout)
	}
}

// A record with no project root cannot name an adapter, and must not fall back to looking in
// the worktree.
func TestVerifyWithoutARootFails(t *testing.T) {
	jr, rec, _ := lane(t)
	rec.Root = ""
	never := func(context.Context, string, string, time.Duration) (string, int, bool) {
		t.Error("ran without a project root")
		return "", 0, false
	}
	a := Verify(context.Background(), jr, rec, "s", never)
	if !a.Block || !strings.Contains(a.Reason, "no project root") {
		t.Errorf("answer = %+v", a)
	}
}

func TestVerifyDamagedJournalDoesNotLoop(t *testing.T) {
	jr, rec, _ := lane(t)
	jr.Append(rec.Project, rec.Item, "claim", nil)
	os.WriteFile(filepath.Join(jr.Root, rec.Project, rec.Item+".jsonl"), []byte("not json\n"), 0o600) // damage
	never := func(context.Context, string, string, time.Duration) (string, int, bool) {
		t.Error("ran")
		return "", 0, false
	}
	a := Verify(context.Background(), jr, rec, "s", never)
	if a.Block || !strings.Contains(a.Notice, "journal") {
		t.Errorf("answer = %+v", a)
	}
}

func TestShellRunner(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	out, code, to := ShellRunner(context.Background(), dir, "pwd; echo err >&2; exit 3", time.Minute)
	if code != 3 || to || !strings.Contains(out, "err") || !strings.Contains(out, filepath.Base(dir)) {
		t.Errorf("out %q code %d timedOut %v", out, code, to)
	}
	out, code, to = ShellRunner(context.Background(), dir, "echo before; sleep 30", 200*time.Millisecond)
	if !to || !strings.Contains(out, "before") {
		t.Errorf("timeout: out %q code %d timedOut %v", out, code, to)
	}
	// Only the end of a great deal of output is kept.
	out, _, _ = ShellRunner(context.Background(), dir, "i=0; while [ $i -lt 40000 ]; do echo 0123456789012345678901234567890123456789; i=$((i+1)); done; echo THE-END", time.Minute)
	if len(out) > captureLimit || !strings.HasSuffix(strings.TrimSpace(out), "THE-END") {
		t.Errorf("kept %d bytes, ends %q", len(out), out[len(out)-20:])
	}
	if _, code, _ = ShellRunner(context.Background(), dir, "exit 0", time.Minute); code != 0 {
		t.Error("exit 0")
	}
}

// ShellEnv gives the command exactly the environment it is handed: a variable hyp has and the
// caller left out is not there.
func TestShellEnvIsExact(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	t.Setenv("HYP_TEST_SECRET", "s3cret")
	dir := t.TempDir()
	out, code, _ := ShellEnv(context.Background(), dir, `echo "[$HYP_TEST_SECRET][$KEPT]"`, []string{"PATH=" + os.Getenv("PATH"), "KEPT=yes"}, time.Minute)
	if code != 0 || strings.TrimSpace(out) != "[][yes]" {
		t.Errorf("out %q code %d", out, code)
	}
	if out, _, _ = Shell(context.Background(), dir, `echo "[$HYP_TEST_SECRET][$KEPT]"`, []string{"KEPT=yes"}, time.Minute); strings.TrimSpace(out) != "[s3cret][yes]" {
		t.Errorf("Shell adds to hyp's environment: %q", out)
	}
}

func TestHeartbeat(t *testing.T) {
	jr, rec, _ := lane(t)
	if _, err := ReadBeat(jr, rec.Project, rec.Item); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("before any beat: %v", err)
	}
	long := strings.Repeat("word ", 100)
	err := Heartbeat(jr, rec, Input{SessionID: "s1", Event: "Notification", Message: long, NotificationType: "permission_prompt"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := ReadBeat(jr, rec.Project, rec.Item)
	if err != nil || b.Event != "Notification" || b.NotificationType != "permission_prompt" || b.Session != "s1" || len(b.Message) > 210 ||
		!b.Time.Equal(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("beat = %+v, %v", b, err)
	}
	// Only the latest is kept, and it is private.
	Heartbeat(jr, rec, Input{Event: "PostToolUse", ToolName: "Edit"})
	b, _ = ReadBeat(jr, rec.Project, rec.Item)
	if b.Event != "PostToolUse" || b.Tool != "Edit" || b.Message != "" {
		t.Errorf("second beat = %+v", b)
	}
	p, _ := jr.File(rec.Project, rec.Item, ".heartbeat")
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", st.Mode())
	}
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 2 { // the heartbeat, and the lane's record
		t.Errorf("leftover files: %v", ents)
	}
	if err := Heartbeat(jr, lanerec.Info{Project: "../x", Item: "y"}, Input{}); err == nil {
		t.Error("a bad project name was accepted")
	}
}

// The hooks run in the lane, which holds no credential: nothing they import may reach the
// board, the App or a push.
func TestHooksImportNoCredentialedPackage(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Skip("go list:", err)
	}
	for _, bad := range []string{"internal/board", "internal/ghapp", "internal/push", "internal/lane\n"} {
		if strings.Contains(string(out)+"\n", "gh-hyperion/"+bad) || strings.Contains(string(out), "gh-hyperion/"+strings.TrimSpace(bad)+"\n") {
			t.Errorf("internal/hook depends on %s", strings.TrimSpace(bad))
		}
	}
	// And no file of the package reads a token variable.
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, _ := os.ReadFile(f)
		if _, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly); err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"HYPERION_BOARD_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "HYPERION_APP"} {
			if strings.Contains(string(src), s) {
				t.Errorf("%s mentions %s", f, s)
			}
		}
	}
}

// An idle_prompt notification comes after a turn has ended. It is no sign of life, and it must
// not replace the Stop the foreman has yet to answer.
func TestHeartbeatIgnoresAnIdlePrompt(t *testing.T) {
	jr, rec, _ := lane(t)
	if err := WriteBeat(jr, rec, Beat{Event: "Stop"}); err != nil {
		t.Fatal(err)
	}
	if err := Heartbeat(jr, rec, Input{Event: "Notification", Message: "Claude is waiting for your input", NotificationType: "idle_prompt"}); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadBeat(jr, rec.Project, rec.Item); err != nil || b.Event != "Stop" {
		t.Fatalf("beat = %+v, %v", b, err)
	}
	// Any other notification still counts.
	Heartbeat(jr, rec, Input{Event: "Notification", NotificationType: "permission_prompt"})
	if b, _ := ReadBeat(jr, rec.Project, rec.Item); b.NotificationType != "permission_prompt" {
		t.Errorf("beat = %+v", b)
	}
}
