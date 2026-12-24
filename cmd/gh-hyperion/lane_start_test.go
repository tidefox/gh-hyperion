//go:build unix

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// TestLaneStartHelper is hyp itself, for a test that needs it as a process.
func TestLaneStartHelper(t *testing.T) {
	if os.Getenv("HYP_TEST_HELPER") != "1" {
		return
	}
	os.Setenv("XDG_CONFIG_HOME", os.Getenv("HYP_TEST_CONFIG")) // TestMain replaced it
	i := slices.Index(os.Args, "--")
	os.Exit(run(os.Args[i+1:], os.Stdout, os.Stderr))
}

const headlessAdapter = baseAdapter

// startEnv is a claim environment whose hyp is a real process, with a fake claude and little
// else on PATH. claude notes what it was given in dir and stays until dir/release exists.
func startEnv(t *testing.T) (e *claimEnv, dir, hypPath string) {
	t.Helper()
	e = effortEnv(t, headlessAdapter)
	dir = t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"git", "sh", "sleep", "env", "ps", "mv"} {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Skip(name, "not installed")
		}
		if err := os.Symlink(p, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	claude := `#!/bin/sh
d='` + dir + `'
printf '%s\n' "$*" >"$d/args"
env >"$d/env"
echo "oops $CLAUDE_CODE_OAUTH_TOKEN" >&2
echo "$PPID" >"$d/tmp" && mv "$d/tmp" "$d/runner"
i=0
while [ ! -e "$d/release" ] && [ $i -lt 600 ]; do sleep 0.05; i=$((i+1)); done
`
	hypPath = filepath.Join(bin, "hyp")
	// The test binary reads testdata as it starts, so it starts in the package's directory.
	pkg, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\ncd '" + pkg + "' && HYP_TEST_HELPER=1 HYP_TEST_CONFIG=\"${HYP_TEST_CONFIG:-$XDG_CONFIG_HOME}\" exec '" +
		os.Args[0] + "' -test.run='^TestLaneStartHelper$' -- \"$@\"\n"
	for path, script := range map[string]string{filepath.Join(bin, "claude"): claude, hypPath: wrapper} {
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("HYPERION_EFFORT", "")
	t.Setenv("GH_TOKEN", "must-not-reach-the-lane")
	hypBinary = func() (string, error) { return hypPath, nil }
	// No runner may outlive the test.
	t.Cleanup(func() { os.WriteFile(filepath.Join(dir, "release"), nil, 0o600) })
	return e, dir, hypPath
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for ", what)
		}
	}
}

// runnerPID waits for claude to run and returns its parent, the runner.
func runnerPID(t *testing.T, dir string) (pid int) {
	t.Helper()
	waitFor(t, "claude", func() bool {
		b, err := os.ReadFile(filepath.Join(dir, "runner"))
		if err == nil {
			pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		return err == nil
	})
	return pid
}

// endTurn lets claude end and waits for the runner to let go of the lane.
func endTurn(t *testing.T, e *claimEnv, dir, item string) {
	t.Helper()
	release := filepath.Join(dir, "release")
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	path, err := e.jr.File("acme-widgets", item, ".turn")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the turn to end", func() bool {
		unlock, ok, err := lane.TryLock(path)
		if ok {
			unlock()
		}
		return err == nil && ok
	})
	os.Remove(release)
	os.Remove(filepath.Join(dir, "runner"))
}

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLaneStartOutlivesItsStarterAndReopens(t *testing.T) {
	e, dir, hypPath := startEnv(t)
	code, out, errb := hyp("lane", "start", "-C", e.root)
	var res started
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
	pid := runnerPID(t, dir)
	if pgid, err := syscall.Getpgid(pid); err != nil || pid != res.PID || pgid != pid {
		t.Errorf("runner %d (started %d) has group %d, %v: want a session of its own", pid, res.PID, pgid, err)
	}
	env := readText(t, filepath.Join(dir, "env"))
	if strings.Contains(env, "must-not-reach-the-lane") || !strings.Contains(env, "HYPERION_HARNESS=claude-code") {
		t.Error("the environment is not the launch's")
	}
	token, err := readClaudeToken()
	if err != nil {
		t.Fatal(err)
	}

	if code, _, errb := hyp("lane", "start", "-C", e.root, "--reopen", res.Item); code != 1 || !strings.Contains(errb, "already running") {
		t.Fatalf("a second turn: code %d, stderr %q", code, errb)
	}
	endTurn(t, e, dir, res.Item)

	// A starter in a shell of its own, whose whole group is then hung up, as a closed
	// terminal does.
	ready := filepath.Join(dir, "started")
	parent := exec.Command("sh", "-c", `"$0" lane start -C "$1" --reopen "$2" --fresh --prompt 'go on' >"$3.tmp" && mv "$3.tmp" "$3"; sleep 60`,
		hypPath, e.root, res.Item, ready)
	parent.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	parent.Env = append(os.Environ(), "HYP_TEST_CONFIG="+os.Getenv("XDG_CONFIG_HOME"))
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Kill(-parent.Process.Pid, syscall.SIGKILL) })
	waitFor(t, "the starter", func() bool { _, err := os.Stat(ready); return err == nil })
	pid = runnerPID(t, dir)
	if err := syscall.Kill(-parent.Process.Pid, syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	parent.Wait()
	time.Sleep(200 * time.Millisecond)
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatal("the runner ended with its starter:", err)
	}
	args := readText(t, filepath.Join(dir, "args"))
	if !strings.Contains(args, "-- go on") || !strings.Contains(args, "--session-id ") || strings.Contains(args, token) {
		t.Errorf("claude's arguments are wrong (token in them: %v)", strings.Contains(args, token))
	}
	endTurn(t, e, dir, res.Item)

	log, err := e.jr.File("acme-widgets", res.Item, lane.RunnerLogExt)
	if err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(e.jr.Root, "acme-widgets", res.Item+".jsonl")
	if !private(t, log) || !strings.Contains(readText(t, log), "oops <redacted>") {
		t.Error("the runner log is not private, or lacks claude's redacted standard error")
	}
	for _, p := range []string{log, journal} {
		if strings.Contains(readText(t, p), token) {
			t.Error("the token is in", p)
		}
	}
}

func TestLaneStartFailureKeepsTheClaim(t *testing.T) {
	e, dir, _ := startEnv(t)
	hypBinary = func() (string, error) { return filepath.Join(dir, "no-such-hyp"), nil }
	code, _, errb := hyp("lane", "start", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "is claimed") || !strings.Contains(errb, "--reopen PVTI_eff01") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if _, err := lane.ReadState(e.jr, "acme-widgets", "PVTI_eff01"); err != nil {
		t.Error("the lane is not claimed:", err)
	}
}

func TestLaneStartRefusesOperatorLanes(t *testing.T) {
	e := effortEnv(t, headlessAdapter)
	t.Setenv("HYPERION_EFFORT", "")
	self := []string{"--self", "--harness", "claude-code"}
	args := append([]string{"lane", "start", "-C", e.root}, self...)
	if code, _, errb := hyp(args...); code != 1 || !strings.Contains(errb, "operator-run") || len(e.writes()) != 0 {
		t.Fatalf("start: code %d, writes %v, stderr %q", code, e.writes(), errb)
	}
	if code, _, errb := hyp(append([]string{"claim", "-C", e.root}, self...)...); code != 0 {
		t.Fatalf("claim: code %d, stderr %q", code, errb)
	}
	if code, _, errb := hyp("lane", "start", "-C", e.root, "--reopen", "PVTI_eff01"); code != 1 || !strings.Contains(errb, "operator-run") {
		t.Errorf("reopen: code %d, stderr %q", code, errb)
	}
}

// A harness with no headless mode (docs/adr/0035) gets no lane from a claim or a start: the
// item stays Ready and the refusal says to work it with --self.
func TestLaneStartRefusesAHarnessWithNoHeadlessMode(t *testing.T) {
	e := effortEnv(t, headlessAdapter+"\n[harness]\norder = [\"agy\"]\n")
	for _, verb := range [][]string{{"lane", "start"}, {"claim"}} {
		code, _, errb := hyp(append(verb, "-C", e.root)...)
		if code != 1 || !strings.Contains(errb, "no headless mode") || !strings.Contains(errb, "hyp claim --self") || len(e.writes()) != 0 {
			t.Errorf("%v: code %d, writes %v, stderr %q", verb, code, e.writes(), errb)
		}
	}
}

// A lane claimed before the pane runner was removed is not reopened.
func TestLaneStartRefusesToReopenAPaneLane(t *testing.T) {
	e := effortEnv(t, headlessAdapter)
	t.Setenv("HYPERION_EFFORT", "")
	info := claimed(t, e)
	info.Runner = ""
	if err := lanerec.WriteState(e.jr, info); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := hyp("lane", "start", "-C", e.root, "--reopen", info.Item); code != 1 || !strings.Contains(errb, "a pane lane") || !strings.Contains(errb, "hyp lane stop") {
		t.Errorf("code %d, stderr %q", code, errb)
	}
}

func TestLaneStartUsage(t *testing.T) {
	for _, args := range [][]string{
		{"--reopen"}, {"--fresh"}, {"--prompt", "x"}, {"--reopen", "--self", "PVTI_a"}, {"a", "b"},
	} {
		if code, _, errb := hyp(append([]string{"lane", "start"}, args...)...); code != 2 {
			t.Errorf("%v: code %d, stderr %q", args, code, errb)
		}
	}
}
