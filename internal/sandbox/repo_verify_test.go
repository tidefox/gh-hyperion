package sandbox_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/gittest"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/sandbox"
)

func TestMain(m *testing.M) {
	gittest.ClearEnv() // an inherited GIT_DIR would point the test at a real repository
	os.Exit(m.Run())
}

// This repository's own commands.verify must pass in a sandboxed lane's clone, or no lane of
// it can deliver on a host that sandboxes. It runs the whole of verify on the commit at HEAD.
func TestThisRepositoryVerifiesInASandbox(t *testing.T) {
	if os.Getenv(sandbox.Env) != "" {
		t.Skip("skipped: already inside a sandbox, and verify would run itself without end")
	}
	if testing.Short() {
		t.Skip("skipped with -short: it runs the whole of commands.verify")
	}
	if runtime.GOOS != "linux" {
		t.Skip("skipped, bubblewrap is Linux only: verify is NOT tested in a sandbox here")
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		t.Skip("skipped, no bwrap on this host: verify is NOT tested in a sandbox here")
	}
	if out, err := exec.Command(bwrap, "--unshare-pid", "--ro-bind", "/", "/", "true").CombinedOutput(); err != nil {
		t.Skipf("skipped, bwrap does not work on this host: verify is NOT tested in a sandbox here: %v: %s", err, out)
	}
	ctx := context.Background()

	output := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.Command(name, args...).Output()
		if err != nil {
			t.Fatalf("%s %v: %v", name, args, err)
		}
		return strings.TrimSpace(string(out))
	}
	source := output("git", "rev-parse", "--show-toplevel")
	modules, goroot := output("go", "env", "GOMODCACHE"), output("go", "env", "GOROOT")
	gitleaks, err := exec.LookPath("gitleaks")
	if err != nil {
		t.Skip("skipped, no gitleaks on this host, which verify needs")
	}

	// Under /var/tmp: a sandbox has a /tmp of its own.
	dir, err := os.MkdirTemp("/var/tmp", "hyp-verify-*")
	if err != nil {
		t.Skipf("skipped, no /var/tmp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	root, wt := filepath.Join(dir, "main"), filepath.Join(dir, "lane")
	output("git", "clone", "-q", "--no-local", source, root)
	output("git", "-C", root, "checkout", "-q", "-B", "main", output("git", "-C", source, "rev-parse", "HEAD"))
	output("git", "-C", root, "remote", "set-url", "origin", "https://github.com/acme/widgets.git")
	output("git", "-C", root, "update-ref", "refs/remotes/origin/main", "HEAD")
	if err := (lane.Repo{Dir: root}).AddClone(ctx, "feat/x", wt, "main"); err != nil {
		t.Fatal(err)
	}
	if err := lane.InstallHooks(ctx, wt, lane.HookOpts{}); err != nil {
		t.Fatal(err)
	}
	a, _, err := adapter.Load(root)
	if err != nil {
		t.Fatal(err)
	}

	// What a host names in host.sandbox_read_only: the toolchain, and the modules, so that
	// nothing is downloaded.
	box := lane.Box{ReadOnly: []string{modules}}
	for _, p := range []string{goroot, filepath.Dir(gitleaks)} {
		if !strings.HasPrefix(p, "/usr/") && !strings.HasPrefix(p, "/nix/") && !strings.HasPrefix(p, "/opt/") && p != "/bin" {
			box.ReadOnly = append(box.ReadOnly, p)
		}
	}
	env := map[string]string{"GOMODCACHE": modules, "GOPROXY": "off", "GOTOOLCHAIN": "local"}
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Root: root, Worktree: wt}
	if err := box.TryCommand(ctx, rec, a.Commands.Verify, env); err != nil {
		t.Skipf("skipped, no sandbox can be built on this host: verify is NOT tested in one here: %v", err)
	}
	out, code, timedOut := box.CommandRunner(rec, a.Commands.Verify, env)(ctx, wt, a.Commands.Verify, 8*time.Minute)
	if code != 0 || timedOut {
		if len(out) > 8000 {
			out = out[len(out)-8000:]
		}
		t.Fatalf("verify in a sandbox: code %d, timed out %v:\n%s", code, timedOut, out)
	}
	if !strings.Contains(out, "left to hyp push") {
		t.Errorf("scrub did not say the deny list is left to hyp push:\n%s", out)
	}
}
