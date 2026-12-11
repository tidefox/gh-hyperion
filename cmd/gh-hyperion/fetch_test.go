package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// pushOther adds a commit to branch on the local "GitHub" from another clone, as someone else
// would, and returns it.
func pushOther(t *testing.T, remote, branch, msg string) string {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, filepath.Dir(other), "clone", "-q", "-b", branch, remote, other)
	gitIn(t, other, "commit", "-q", "--allow-empty", "-m", msg)
	gitIn(t, other, "push", "-q", "origin", branch)
	return gitIn(t, other, "rev-parse", "HEAD")
}

func TestFetchDefaultBranchOnly(t *testing.T) {
	lane, remote, api := setup(t)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", lane, "--no-pr"}, &out, &errb); code != 0 {
		t.Fatalf("push: %s", &errb)
	}
	pushed := gitIn(t, lane, "rev-parse", "refs/remotes/origin/feat/x")
	main := pushOther(t, remote, "main", "feat: something on main")
	pushOther(t, remote, "feat/x", "fix: review suggestion")

	api.perms, api.revoked = nil, 0
	out.Reset()
	if code := run([]string{"fetch", "-C", lane}, &out, &errb); code != 0 {
		t.Fatalf("fetch: code %d, err %s", code, &errb)
	}
	if got := gitIn(t, lane, "rev-parse", "refs/remotes/origin/main"); got != main {
		t.Fatalf("origin/main at %s, want %s", got, main)
	}
	if got := gitIn(t, lane, "rev-parse", "refs/remotes/origin/feat/x"); got != pushed {
		t.Fatal("fetch moved origin/feat/x, push's record of what it pushed")
	}
	if want := []map[string]any{{"contents": "read", "metadata": "read"}}; !reflect.DeepEqual(api.perms, want) {
		t.Fatalf("tokens minted with %v, want %v", api.perms, want)
	}
	if api.revoked != 1 {
		t.Fatalf("revoked %d of 1 token", api.revoked)
	}
	if !strings.Contains(out.String(), "origin/main at "+main) {
		t.Fatalf("out %q", &out)
	}
	if strings.Contains(out.String()+errb.String(), fakeToken) {
		t.Fatal("the token reached the output")
	}

	// The commit someone added to the pull request is still safe from --force.
	gitIn(t, lane, "commit", "-q", "--amend", "--allow-empty", "-m", "feat: add a widget, reworded")
	out.Reset()
	errb.Reset()
	if code := run([]string{"push", "-C", lane, "--force", "--no-pr"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "moved on GitHub") {
		t.Fatalf("force after fetch: code %d, err %q", code, &errb)
	}
}

// A new empty repository with origin set becomes a clone of the default branch.
func TestFetchIntoEmptyRepository(t *testing.T) {
	_, remote, _ := setup(t)
	fresh := filepath.Join(t.TempDir(), "fresh")
	os.Mkdir(fresh, 0o755)
	gitIn(t, fresh, "init", "-q")
	gitIn(t, fresh, "remote", "add", "origin", "https://github.com/acme/widgets.git")
	var out, errb bytes.Buffer
	if code := run([]string{"fetch", "-C", fresh}, &out, &errb); code != 0 {
		t.Fatalf("fetch: code %d, err %s", code, &errb)
	}
	gitIn(t, fresh, "switch", "-q", "main")
	if got, want := gitIn(t, fresh, "rev-parse", "HEAD"), gitIn(t, remote, "rev-parse", "main"); got != want {
		t.Fatalf("HEAD %s, want %s", got, want)
	}
	if got := gitIn(t, fresh, "rev-parse", "--abbrev-ref", "main@{upstream}"); got != "origin/main" {
		t.Fatalf("upstream %q", got)
	}
}

// The token's fetch reads none of the lane's config, and the copy into the lane runs none of
// its hooks.
func TestFetchIgnoresLaneConfigAndHooks(t *testing.T) {
	lane, remote, _ := setup(t)
	hooks := filepath.Join(t.TempDir(), "hooks")
	os.Mkdir(hooks, 0o755)
	ran := filepath.Join(t.TempDir(), "ran")
	os.WriteFile(filepath.Join(hooks, "reference-transaction"), []byte("#!/bin/sh\ntouch "+ran+"\n"), 0o755)
	gitIn(t, lane, "config", "core.hooksPath", hooks)
	// Were the lane's config read, this would send the fetch, and the token, elsewhere.
	gitIn(t, lane, "config", "url./nonexistent/elsewhere.git.insteadOf", remote)

	var out, errb bytes.Buffer
	if code := run([]string{"fetch", "-C", lane}, &out, &errb); code != 0 {
		t.Fatalf("fetch: code %d, err %s", code, &errb)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a lane hook ran")
	}
}
