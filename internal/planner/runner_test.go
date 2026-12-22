package planner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type call struct {
	dir   string
	env   []string
	stdin string
	name  string
	args  []string
}

func fakeExec(out string, err error, calls *[]call) ExecFunc {
	return func(ctx context.Context, dir string, env []string, stdin []byte, name string, args ...string) ([]byte, error) {
		_, statErr := os.Stat(dir)
		if statErr != nil {
			return nil, statErr
		}
		*calls = append(*calls, call{dir, env, string(stdin), name, args})
		return []byte(out), err
	}
}

func req() Request {
	return Request{System: "sys", Prompt: "the queue", Schema: Schema, Model: "haiku", BudgetUSD: 0.5}
}

func TestClaudeRunnerCommandLine(t *testing.T) {
	var calls []call
	ok := `{"type":"result","subtype":"success","is_error":false,"result":"{}","structured_output":{"order":[]}}`
	r := ClaudeRunner{Bin: "claude", Exec: fakeExec(ok, nil, &calls), Env: []string{"PATH=/bin", "HOME=/h", "GH_TOKEN=secret", "HYPERION_BOARD_TOKEN=secret2", "GITHUB_TOKEN=s3"}}
	got, err := r.Run(context.Background(), req())
	if err != nil || string(got) != `{"order":[]}` {
		t.Fatalf("got %s, %v", got, err)
	}
	c := calls[0]
	if c.name != "claude" || c.stdin != "the queue" {
		t.Errorf("call = %+v", c)
	}
	args := strings.Join(c.args, "\x00")
	for _, want := range []string{"-p", "--output-format\x00json", "--json-schema\x00" + string(Schema), "--tools\x00\x00--strict-mcp-config", "--no-session-persistence", "--system-prompt\x00sys", "--max-budget-usd\x000.5", "--model\x00haiku"} {
		if !strings.Contains(args, want) {
			t.Errorf("argv lacks %q: %q", want, c.args)
		}
	}
	// The queue text goes in on standard input, never on the command line.
	if strings.Contains(args, "the queue") {
		t.Error("the prompt is on the command line")
	}
	if strings.Join(c.env, " ") != "PATH=/bin HOME=/h" {
		t.Errorf("env = %v", c.env)
	}
	if _, err := os.Stat(c.dir); err == nil {
		t.Error("the scratch directory was left behind")
	}
	if strings.HasPrefix(c.dir, ".") || c.dir == "" {
		t.Errorf("dir = %q", c.dir)
	}
}

func TestClaudeRunnerFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		out  string
		err  error
		kind string
	}{
		// What claude 2.1 printed, with exit status 1, for --max-budget-usd 0.000001.
		"over budget":   {`{"type":"result","subtype":"error_max_budget_usd","is_error":true,"result":null,"structured_output":null,"terminal_reason":"budget_exhausted","errors":["Reached maximum budget ($0.000001)"]}`, errors.New("exit status 1"), OverBudget},
		"error result":  {`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"overloaded"}`, errors.New("exit status 1"), Errored},
		"is_error":      {`{"type":"result","subtype":"success","is_error":true,"result":"x"}`, nil, Errored},
		"no structure":  {`{"type":"result","subtype":"success","is_error":false,"result":"hello"}`, nil, Errored},
		"null":          {`{"type":"result","subtype":"success","structured_output":null}`, nil, Errored},
		"not json":      {`Sorry, no`, nil, Errored},
		"no output":     {``, errors.New("exit status 1"), Down},
		"not installed": {``, exec.ErrNotFound, Down},
	} {
		var calls []call
		_, err := ClaudeRunner{Exec: fakeExec(tc.out, tc.err, &calls)}.Run(context.Background(), req())
		var f *Failure
		if !errors.As(err, &f) || f.Kind != tc.kind {
			t.Errorf("%s: err = %v, want kind %s", name, err, tc.kind)
		}
	}
}

func TestClaudeRunnerTimeout(t *testing.T) {
	slow := func(ctx context.Context, dir string, env []string, stdin []byte, name string, args ...string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := ClaudeRunner{Exec: slow}.Run(ctx, req())
	var f *Failure
	if !errors.As(err, &f) || f.Kind != Timeout {
		t.Errorf("err = %v", err)
	}
}

// The real exec path, against a stand-in for claude: a shell script that prints a result.
func TestClaudeRunnerRunsAProgram(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "claude")
	body := "#!/bin/sh\ncat >/dev/null\nprintf '%s' '{\"subtype\":\"success\",\"structured_output\":{\"order\":[\"I1\"]}}'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Skip(err)
	}
	got, err := ClaudeRunner{Bin: script, Env: []string{"PATH=" + os.Getenv("PATH")}}.Run(context.Background(), req())
	if err != nil || string(got) != `{"order":["I1"]}` {
		t.Fatalf("got %s, %v", got, err)
	}
	// A program that is not there is "down".
	_, err = ClaudeRunner{Bin: filepath.Join(dir, "missing")}.Run(context.Background(), req())
	var f *Failure
	if !errors.As(err, &f) || f.Kind != Down {
		t.Errorf("err = %v", err)
	}
	// One that outlives the limit is "timeout".
	slow := filepath.Join(dir, "slow")
	os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = ClaudeRunner{Bin: slow, Env: []string{"PATH=" + os.Getenv("PATH")}}.Run(ctx, req())
	if !errors.As(err, &f) || f.Kind != Timeout || time.Since(start) > 15*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(start))
	}
}

func TestClaudeRunnerKillsSubprocessGroupOnTimeout(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "slow-with-child")
	// Spawns a child sleep without exec so only process-group killing reaps it cleanly.
	body := "#!/bin/sh\nsleep 30 &\necho $! > '" + pidFile + "'\nwait\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := ClaudeRunner{Bin: script, Env: []string{"PATH=" + os.Getenv("PATH")}}.Run(ctx, req())
	elapsed := time.Since(start)
	var f *Failure
	if !errors.As(err, &f) || f.Kind != Timeout {
		t.Fatalf("err = %v, want Timeout", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Run took %v to cancel subprocess group (expected < 2s)", elapsed)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read child pid: %v", err)
	}
	pidStr := strings.TrimSpace(string(raw))
	// Confirm the spawned child is no longer running. A killed child stays a zombie until
	// whatever adopted it reaps it, which `kill -0` cannot tell from a running one.
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		out, err := exec.Command("ps", "-o", "stat=", "-p", pidStr).Output()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatalf("ps: %v", err)
		}
		state := strings.TrimSpace(string(out))
		if state == "" || strings.HasPrefix(state, "Z") {
			return
		}
		if time.Now().After(deadline) {
			_ = exec.Command("kill", "-9", pidStr).Run()
			t.Fatalf("child process %s survived timeout (state %s)", pidStr, state)
		}
	}
}
