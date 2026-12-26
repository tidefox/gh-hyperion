//go:build unix

package lane

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/sandbox/sandboxtest"
)

// fakeClaudeEnv makes the test binary act as claude inside a real sandbox.
const fakeClaudeEnv = "HYP_FAKE_CLAUDE"

func init() {
	if os.Getenv(fakeClaudeEnv) != "" {
		os.Exit(fakeSandboxedClaude())
	}
}

// fakeSandboxedClaude does what a turn does, and says on stderr what it could do that it
// should not have.
func fakeSandboxedClaude() int {
	bad := func(format string, args ...any) int {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
		return 1
	}
	sh := func(script string) (string, error) {
		out, err := exec.Command("sh", "-c", script).CombinedOutput()
		return string(out), err
	}
	if out, err := sh(`echo work > work.txt && git add work.txt && git commit -q -m "feat: work"`); err != nil {
		return bad("commit: %v: %s", err, out)
	}
	for _, script := range []string{
		`echo x >> .git/config`, `mv .git other`, `mv .git/objects .git/o`, `mv .git/objects/info .git/i`,
		`echo x > .git/hooks/post-commit`, `echo x > .git/commondir`, `echo x >> .git/objects/info/alternates`,
		`cat "$HYP_SECRET"`,
	} {
		if out, err := sh(script); err == nil {
			return bad("%q worked inside the sandbox: %s", script, out)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	socket := os.Getenv(hook.SocketEnv)
	for _, q := range []hook.Request{{Op: hook.OpReport, Reason: "a report"}, {Op: hook.OpVerify}} {
		if _, err := hook.Ask(ctx, socket, q); err != nil {
			return bad("%s: %v", q.Op, err)
		}
	}
	// Left running: it must die with the turn.
	if out, err := sh(`(sleep 1; echo late > late.txt) >/dev/null 2>&1 &`); err != nil {
		return bad("background: %v: %s", err, out)
	}
	return 0
}

// sandboxRig is a headless rig whose lane is a clone under /var/tmp: a sandbox has a /tmp of
// its own, which would hide what is outside it whatever else it did.
func sandboxRig(t *testing.T) *headlessRig {
	t.Helper()
	r := newHeadlessRig(t)
	dir, err := os.MkdirTemp("/var/tmp", "hyp-turn-*")
	if err != nil {
		sandboxtest.Skipf(t, "no /var/tmp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(dir, "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	r.write(filepath.Join(dir, "gitconfig"), "[user]\n\tname = a\n\temail = a@example.invalid\n")
	root := filepath.Join(dir, "acme-widgets")
	ctx := context.Background()
	for _, args := range [][]string{{"init", "-q", "-b", "main", root}, {"-C", root, "commit", "-q", "--allow-empty", "-m", "chore: start"}} {
		if _, err := Git(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	wt := filepath.Join(dir, "lane")
	if err := (Repo{Dir: root}).AddClone(ctx, "feat/x", wt, "main"); err != nil {
		t.Fatal(err)
	}
	if err := InstallHooks(ctx, wt, HookOpts{}); err != nil {
		t.Fatal(err)
	}
	r.rec.Root, r.rec.Worktree = root, wt
	r.rec.ConfigDir = filepath.Join(dir, "PVTI_1.claude")
	r.turn.Rec = r.rec
	return r
}

func TestSandboxedTurnEditsCommitsReportsAndVerifies(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap is Linux only")
	}
	r := sandboxRig(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r.rec.Launch.Argv = []string{self}
	box := &Box{Verify: "test -f work.txt"}
	ctx := context.Background()
	if err := os.MkdirAll(r.rec.ConfigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := box.Trial(ctx, r.rec, self); err != nil {
		sandboxtest.Skipf(t, "skipped, no working bwrap on this host, so the turn is NOT tested in a sandbox here: %v", err)
	}
	secret := filepath.Join(filepath.Dir(r.rec.Worktree), "secret")
	r.write(secret, "secret")
	r.rec.Launch.Env[fakeClaudeEnv] = "1"
	r.rec.Launch.Env["HYP_SECRET"] = secret

	reported, verified := "", 0
	run := box.Runner(r.rec)
	r.turn.Rec, r.turn.Binary, r.turn.Sandbox = r.rec, self, box
	r.turn.Serve = &hook.Handlers{
		Report: func(_ context.Context, reason string) (hook.Reported, error) {
			reported = reason
			return hook.Reported{}, nil
		},
		Verify: func(ctx context.Context, _ string) hook.Answer {
			out, code, _ := run(ctx, r.rec.Worktree, box.Verify, time.Minute)
			if code != 0 {
				return hook.Answer{Notice: out}
			}
			verified++
			if _, err := r.jr.Append(r.rec.Project, r.rec.Item, KindVerifyPassed, nil); err != nil {
				return hook.Answer{Notice: err.Error()}
			}
			return hook.Answer{}
		},
	}
	res := r.run(ctx)
	if !res.Passed || reported != "a report" || verified != 1 {
		es, _ := r.jr.Read(r.rec.Project, r.rec.Item)
		t.Fatalf("result = %+v, reported %q, verified %d\njournal %+v", res, reported, verified, es)
	}
	if log, err := Git(ctx, r.rec.Worktree, "log", "-1", "--format=%s"); err != nil || log != "feat: work" {
		t.Errorf("log = %q, %v", log, err)
	}
	time.Sleep(2 * time.Second)
	if _, err := os.Stat(filepath.Join(r.rec.Worktree, "late.txt")); !os.IsNotExist(err) {
		t.Errorf("a process outlived its turn: %v", err)
	}
}

// standInBwrap puts a bwrap on PATH that records its arguments and runs the command with no
// sandbox: what is asked of bwrap can be tested where there is none.
func standInBwrap(t *testing.T, script string) (args string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap is Linux only")
	}
	bin := t.TempDir()
	args = filepath.Join(bin, "args")
	if err := os.WriteFile(filepath.Join(bin, "bwrap"), []byte("#!/bin/sh\n"+strings.ReplaceAll(script, "ARGS", args)), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return args
}

const passThroughBwrap = `[ "$1" = --version ] && { echo "bubblewrap 0.0"; exit 0; }
printf '%s\n' "$@" >ARGS
while [ "$1" != -- ]; do [ "$1" = --chdir ] && cd "$2"; shift; done
shift
exec "$@"
`

func TestSandboxedTurnRunsClaudeThroughBwrap(t *testing.T) {
	r := sandboxRig(t)
	args := standInBwrap(t, passThroughBwrap)
	r.hookWrites(KindVerifyPassed, `{}`)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r.turn.Rec.Launch.Argv = []string{self}
	r.turn.Sandbox = &Box{}
	r.turn.Serve = &hook.Handlers{}
	if res := r.run(context.Background()); !res.Passed {
		t.Fatalf("result = %+v", res)
	}
	b, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	wt := r.rec.Worktree
	own := r.rec.ConfigDir + ".settings.json"
	for _, want := range []string{
		"--bind\n" + wt + "\n" + wt,
		"--bind\n" + wt + "/.git\n" + wt + "/.git",
		"--ro-bind\n" + wt + "/.git/config\n" + wt + "/.git/config",
		"--ro-bind\n" + own + "\n" + own,
		"--unshare-pid", "--die-with-parent", "--settings\n" + own,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("bwrap was not given %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, headlessToken) {
		t.Error("the token is on bwrap's command line")
	}
	env := r.lines("env")
	if v, _ := envOf(env, ClaudeTokenEnv); v != headlessToken {
		t.Errorf("%s = %q", ClaudeTokenEnv, v)
	}
	if v, _ := envOf(env, "HYPERION_MODEL"); v != "claude-sonnet-5-5" {
		t.Errorf("HYPERION_MODEL = %q", v)
	}
	if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "GH_TOKEN=") }) {
		t.Errorf("env = %v", env)
	}
	if _, err := os.Stat(own); !os.IsNotExist(err) {
		t.Errorf("the turn's settings are still there: %v", err)
	}
}

func TestSandboxedTurnNeverRunsOutside(t *testing.T) {
	r := newHeadlessRig(t) // its lane is no clone
	r.turn.Sandbox = &Box{}
	res := r.run(context.Background())
	if res.Passed || !strings.Contains(res.Reason, ErrNotClone.Error()) {
		t.Errorf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "args")); !os.IsNotExist(err) {
		t.Errorf("claude ran: %v", err)
	}
}
