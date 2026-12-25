package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lane"
)

func TestClaimAndDoneOnASandboxHost(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	adapterToml := strings.Replace(claimAdapter, `cleanup = "make clean"`, `cleanup = "true"`, 1)
	e := newClaimEnv(t, adapterToml, "claim-items.json", writeOps)
	overlay := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "hyperion", "acme-widgets.toml")
	if err := os.MkdirAll(filepath.Dir(overlay), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, []byte("[host]\nsandbox = \"bubblewrap\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info := claimed(t, e)
	if !lane.IsClone(info.Worktree) {
		t.Fatalf("%s is not a clone", info.Worktree)
	}
	ctx := context.Background()
	if st, err := lane.Git(ctx, info.Worktree, "status", "--porcelain"); err != nil || st != "" {
		t.Errorf("a fresh lane is not clean: %q, %v", st, err)
	}
	cmd := exec.Command("git", "commit", "-q", "--allow-empty", "-m", "feat: x")
	cmd.Dir = info.Worktree
	cmd.Env = append(os.Environ(), "HYPERION_HARNESS=claude-code", "HYPERION_MODEL=claude-sonnet-5-5", "HYPERION_HYP=true",
		"HYPERION_HUMAN_COAUTHOR=", "HYPERION_BOTS_FILE=", "HYPERION_TRAILER=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	tip, err := lane.Git(ctx, info.Worktree, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if msg, _ := lane.Git(ctx, info.Worktree, "log", "-1", "--format=%B"); !strings.Contains(msg, "Assisted-by: claude-code:claude-sonnet-5-5") {
		t.Errorf("commit message %q", msg)
	}

	e.s.On("Items", "claim-items-running.json")
	code, out, errb := hyp("lane", "done", "-C", e.root, info.Item)
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	if _, err := os.Stat(info.Worktree); !os.IsNotExist(err) {
		t.Errorf("the clone is still there: %v", err)
	}
	if got, err := (lane.Repo{Dir: e.root}).BranchTip(ctx, info.Branch); err != nil || got != tip {
		t.Errorf("branch in the main checkout = %q, %v; want %s", got, err, tip)
	}
}
