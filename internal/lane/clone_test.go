package lane

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// cloneFixture is a main checkout with a remote-tracking base and a pre-commit hook.
func cloneFixture(t *testing.T) (Repo, string, func(dir string, args ...string) string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// A lane this test runs in must not stamp the fixture's commits.
	t.Setenv("HYPERION_HARNESS", "")
	t.Setenv("HYPERION_MODEL", "")
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	tmp := t.TempDir()
	root := filepath.Join(tmp, "acme-widgets")
	git(tmp, "init", "--quiet", "-b", "main", root)
	git(root, "config", "user.name", "Dev")
	git(root, "config", "user.email", "dev@example.com")
	git(root, "remote", "add", "origin", "https://github.com/acme/widgets.git")
	git(root, "commit", "--quiet", "--allow-empty", "-m", "chore: start")
	git(root, "update-ref", "refs/remotes/origin/main", "HEAD")
	git(root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	// The main checkout is on a branch of its own, which a lane must not take over.
	git(root, "checkout", "--quiet", "-b", "scratch")
	return Repo{Dir: root}, filepath.Join(tmp, "lane"), git
}

func TestCloneLeavesMainCheckoutAlone(t *testing.T) {
	repo, wt, git := cloneFixture(t)
	ctx := context.Background()
	if err := repo.AddClone(ctx, "feat/x", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if !IsClone(wt) || IsClone(repo.Dir) {
		t.Fatal("only the lane's directory is a clone")
	}
	for got, want := range map[string]string{
		git(wt, "remote", "get-url", "origin"):                 "https://github.com/acme/widgets.git",
		git(wt, "rev-parse", "origin/main"):                    git(repo.Dir, "rev-parse", "origin/main"),
		git(wt, "symbolic-ref", "refs/remotes/origin/HEAD"):    "refs/remotes/origin/main",
		git(wt, "for-each-ref", "--format=%(refname)", "refs"): "refs/heads/feat/x\nrefs/remotes/origin/HEAD\nrefs/remotes/origin/main",
		git(wt, "config", "--local", "user.email"):             "dev@example.com",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	before := git(repo.Dir, "for-each-ref")
	git(wt, "commit", "--quiet", "--allow-empty", "-m", "feat: work")
	tip := git(wt, "rev-parse", "HEAD")
	if after := git(repo.Dir, "for-each-ref"); after != before {
		t.Errorf("a commit in the lane changed the main checkout:\n%s", after)
	}
	if err := repo.RemoveWorktree(ctx, wt, false); err != nil {
		t.Fatal(err)
	}
	if got := git(repo.Dir, "rev-parse", "refs/heads/feat/x"); got != tip {
		t.Errorf("branch in main = %s, want %s", got, tip)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the clone is still there: %v", err)
	}
}

func TestPruneKeepsWhatALaneBorrows(t *testing.T) {
	repo, wt, git := cloneFixture(t)
	ctx := context.Background()
	git(repo.Dir, "commit", "--quiet", "--allow-empty", "-m", "chore: later dropped")
	git(repo.Dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	if err := repo.AddClone(ctx, "feat/x", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	borrowed := git(wt, "rev-parse", "HEAD")
	// The main checkout forgets the commit and prunes as hard as it can.
	git(repo.Dir, "reset", "--quiet", "--hard", "HEAD~1")
	git(repo.Dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	git(repo.Dir, "reflog", "expire", "--expire=now", "--all")
	git(repo.Dir, "gc", "--quiet", "--prune=now")
	prune := exec.Command("git", "prune", "--expire=now")
	prune.Dir = repo.Dir
	if prune.Run() == nil {
		t.Error("git prune ran while a lane borrows")
	}
	git(wt, "cat-file", "-e", borrowed+"^{commit}")
	git(wt, "fsck", "--connectivity-only")

	if err := repo.RemoveWorktree(ctx, wt, false); err != nil {
		t.Fatal(err)
	}
	if v, _ := Git(ctx, repo.Dir, "config", "--get", precious); v != "" {
		t.Errorf("pruning is still off after the last lane: %q", v)
	}
}

func TestCloneRefusesToLoseWork(t *testing.T) {
	repo, wt, git := cloneFixture(t)
	ctx := context.Background()
	if err := repo.AddClone(ctx, "feat/x", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	refused := func(why string) {
		t.Helper()
		if err := repo.RemoveWorktree(ctx, wt, false); err == nil {
			t.Fatalf("removed a clone with %s", why)
		}
	}
	file := filepath.Join(wt, "note")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	refused("an untracked file")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	git(wt, "checkout", "--quiet", "-b", "side")
	git(wt, "commit", "--quiet", "--allow-empty", "-m", "feat: elsewhere")
	refused("commits on another branch")
}

func TestGitInACloneRunsNothingOfItsConfig(t *testing.T) {
	repo, wt, git := cloneFixture(t)
	ctx := context.Background()
	if err := repo.AddClone(ctx, "feat/x", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(wt, ".git", "evil")
	if err := os.MkdirAll(filepath.Join(wt, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{script, filepath.Join(wt, ".git", "hooks", "reference-transaction")} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\ntouch '"+ran+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	git(wt, "config", "core.fsmonitor", script)
	for _, args := range [][]string{{"status"}, {"update-ref", "refs/heads/y", "HEAD"}} {
		if _, err := Git(ctx, wt, args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("hyp's git ran the lane's code: %v", err)
	}
}

func TestCloneHooksStampTheTrailer(t *testing.T) {
	repo, wt, git := cloneFixture(t)
	ctx := context.Background()
	own := filepath.Join(repo.Dir, ".git", "hooks", "commit-msg")
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("#!/bin/sh\necho 'Project-hook: ran' >>\"$1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := repo.AddClone(ctx, "feat/x", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if err := InstallHooks(ctx, wt, HookOpts{Enabled: true, Trailer: "Assisted-by", Bots: []string{"dev@example.com"}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HYPERION_HARNESS", "claude-code")
	t.Setenv("HYPERION_MODEL", "some-model")
	git(wt, "commit", "--quiet", "--allow-empty", "-m", "feat: work")
	msg := git(wt, "log", "-1", "--format=%B")
	for _, want := range []string{"Assisted-by: claude-code:some-model", "Project-hook: ran"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if v := git(repo.Dir, "config", "--default", "", "--get", "extensions.worktreeConfig"); v != "" {
		t.Error("the main checkout's config was changed for the hooks")
	}
}
