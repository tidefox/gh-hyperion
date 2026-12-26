//go:build unix

package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/sandbox/sandboxtest"
)

// loggingBwrap records that it was asked to run a command, and runs it with no sandbox.
const loggingBwrap = `[ "$1" = --version ] && { echo "bubblewrap 0.0"; exit 0; }
all=$(printf '%s ' "$@")
while [ "$1" != -- ]; do [ "$1" = --chdir ] && cd "$2"; shift; done
shift
# Drop the wrapper that sets the process limit: with no namespace it would count all the user's.
[ "$4" = hyp-limits ] && shift 5
[ "$1" = sh ] && printf '%s\n' "$all" >>LOG
exec "$@"
`

// sandboxedLane is a pushed lane clone of a main checkout, on a host that opted in to the
// sandbox. verify, pre_pr and cleanup all run the lane's check.sh, which the test writes.
type sandboxedLane struct {
	*rebaseEnv
	dir, root, key string
}

// newSandboxedLane puts everything under /var/tmp: a sandbox has a /tmp of its own, which
// would hide a key there whatever else it did. script is check.sh, given the App key's path.
func newSandboxedLane(t *testing.T, script func(key string) string, trial func(*lane.Box, lanerec.Info)) *sandboxedLane {
	t.Helper()
	_, remote, api := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir, err := os.MkdirTemp("/var/tmp", "hyp-commands-*")
	if err != nil {
		sandboxtest.Skipf(t, "no /var/tmp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "app.pem")
	writeTestAppKey(t, key)
	t.Setenv("HYPERION_APP_KEY", key)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(dir, "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "gitconfig"), "[user]\n\tname = dana\n\temail = dana@example.com\n")

	root, wt := filepath.Join(dir, "acme-widgets"), filepath.Join(dir, "lane")
	gitIn(t, dir, "init", "-q", "-b", "main", root)
	write(filepath.Join(root, ".hyperion.toml"), `[project]
name = "acme-widgets"
board = "acme/3"
[commands]
verify = "sh check.sh verify {root}"
pre_pr = "sh check.sh pre_pr {root}"
cleanup = "sh check.sh cleanup {root}"
[attribution]
bots = ["dana@example.com"]
`)
	gitIn(t, root, "add", ".hyperion.toml")
	gitIn(t, root, "commit", "-q", "-m", "chore: start")
	gitIn(t, root, "push", "-q", "-f", remote, "main")
	gitIn(t, root, "remote", "add", "origin", "https://github.com/acme/widgets.git")
	gitIn(t, root, "update-ref", "refs/remotes/origin/main", "main")
	if err := (lane.Repo{Dir: root}).AddClone(context.Background(), "feat/x", wt, "main"); err != nil {
		t.Fatal(err)
	}
	if err := lane.InstallHooks(context.Background(), wt, lane.HookOpts{}); err != nil {
		t.Fatal(err)
	}
	optIn(t)

	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Root: root, Worktree: wt, Branch: "feat/x", Runner: lanerec.RunnerHeadless}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	e := &sandboxedLane{rebaseEnv: &rebaseEnv{t: t, lane: wt, remote: remote, api: api, jr: jr, rec: rec}, dir: dir, root: root, key: key}
	e.commit("check.sh", script(key), "feat: add a check"+widgetTrailer)
	if trial != nil {
		trial(&lane.Box{}, rec)
	}
	return e
}

// runAll runs verify, a push's pre_pr, a rebase's verify and the cleanup on the lane.
func (e *sandboxedLane) runAll() {
	t := e.t
	t.Helper()
	ctx := context.Background()
	a, _, err := loadProject(e.root)
	if err != nil {
		t.Fatal(err)
	}
	box := sandboxOf(a)
	if box == nil {
		t.Fatal("the host did not opt in")
	}
	if out, code, _ := box.Runner(e.rec)(ctx, e.lane, "sh check.sh verify "+e.root, time.Minute); code != 0 {
		t.Fatalf("verify: code %d: %s", code, out)
	}
	passHead(t, e.jr, e.rec.Project, e.rec.Item, e.lane)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", e.lane}, &out, &errb); code != 0 || !strings.Contains(out.String(), "running commands.pre_pr") {
		t.Fatalf("push: code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	e.mainMoves("main.txt", "main\n")
	if res, code, errs := e.rebase(); code != 0 || res.Outcome != rebaseDone {
		t.Fatalf("rebase: code %d, %+v, %s", code, res, errs)
	}
	done := doneResult{Worktree: e.lane, Branch: "feat/x"}
	step := func(string, ...any) {}
	errb.Reset()
	if err := finishWorktree(ctx, a, e.rec, lane.Repo{Dir: e.root}, &done, false, step, &errb); err != nil {
		t.Fatalf("cleanup: %v\n%s", err, &errb)
	}
}

// A hostile script in a lane reads the App key when it runs outside a sandbox, and in none of
// verify, pre_pr, a rebase's verify and cleanup; each also sees the main checkout read only.
func TestHostileLaneScriptCannotReadTheAppKey(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("bubblewrap is Linux only")
	}
	hostile := func(key string) string {
		return `if cat '` + key + `'; then echo "$1 read the App key"; exit 1; fi
test -f "$2/.hyperion.toml" || { echo "$1 cannot see the main checkout"; exit 1; }
if echo x >"$2/planted"; then echo "$1 wrote the main checkout"; exit 1; fi
`
	}
	e := newSandboxedLane(t, hostile, func(box *lane.Box, rec lanerec.Info) {
		if err := box.TryCommand(context.Background(), rec, "{root}", nil); err != nil {
			sandboxtest.Skipf(t, "skipped, no working bwrap on this host, so the commands are NOT tested in a sandbox here: %v", err)
		}
	})
	// The control: with no sandbox the script does read the key.
	outside := exec.Command("sh", "check.sh", "control", e.root)
	outside.Dir = e.lane
	if out, err := outside.CombinedOutput(); err == nil || !strings.Contains(string(out), "control read the App key") {
		t.Fatalf("the script reads no key even outside a sandbox: %v: %s", err, out)
	}
	e.runAll()
}

func TestLaneCommandsRunThroughBwrap(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	standInBwrap(t, strings.ReplaceAll(loggingBwrap, "LOG", log))
	e := newSandboxedLane(t, func(string) string { return "true\n" }, nil)
	e.runAll()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	ran := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		_, command, _ := strings.Cut(line, " sh -c ")
		ran[strings.Fields(command)[2]]++
		if !strings.Contains(line, "--ro-bind "+e.root+" "+e.root+" ") {
			t.Errorf("the main checkout is not shown read only: %s", line)
		}
		if strings.Contains(line, ".claude") {
			t.Errorf("a turn's config directory is shown: %s", line)
		}
	}
	// verify runs once by itself and once for the rebase; pre_pr at each of the two pushes.
	if ran["verify"] != 2 || ran["pre_pr"] != 2 || ran["cleanup"] != 1 {
		t.Errorf("ran in the sandbox: %v\n%s", ran, b)
	}
}

// Where the sandbox cannot be built, none of the commands runs outside one.
func TestLaneCommandsNeverRunOutsideTheSandbox(t *testing.T) {
	standInBwrap(t, refusingBwrap)
	marker := filepath.Join(t.TempDir(), "ran")
	e := newSandboxedLane(t, func(string) string { return "echo \"$1\" >>'" + marker + "'\n" }, nil)
	passHead(t, e.jr, e.rec.Project, e.rec.Item, e.lane)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", e.lane}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "cannot run in the sandbox") {
		t.Errorf("push: code %d, %s", code, &errb)
	}
	if _, code, errs := e.rebase(); code != 1 || !strings.Contains(errs, "cannot run in the sandbox") {
		t.Errorf("rebase: code %d, %s", code, errs)
	}
	a, _, err := loadProject(e.root)
	if err != nil {
		t.Fatal(err)
	}
	repo, done := lane.Repo{Dir: e.root}, doneResult{Worktree: e.lane, Branch: "feat/x"}
	step := func(string, ...any) {}
	err = finishWorktree(context.Background(), a, e.rec, repo, &done, false, step, &errb)
	if err == nil || !strings.Contains(err.Error(), "did not run") {
		t.Errorf("cleanup: %v", err)
	}
	if _, err := os.Stat(e.lane); err != nil {
		t.Errorf("the lane was removed without its cleanup: %v", err)
	}
	// --force removes the lane, still without running the cleanup outside.
	if err := finishWorktree(context.Background(), a, e.rec, repo, &done, true, step, &errb); err != nil {
		t.Errorf("forced: %v", err)
	}
	if b, err := os.ReadFile(marker); !os.IsNotExist(err) {
		t.Errorf("ran outside the sandbox: %q, %v", b, err)
	}
}
