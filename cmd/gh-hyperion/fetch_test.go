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

func pushOtherFile(t *testing.T, remote, branch, name, content, msg string) string {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, filepath.Dir(other), "clone", "-q", "-b", branch, remote, other)
	p := filepath.Join(other, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, other, "add", name)
	gitIn(t, other, "commit", "-q", "-m", msg)
	gitIn(t, other, "push", "-q", "origin", branch)
	return gitIn(t, other, "rev-parse", "HEAD")
}

func setupMainCheckout(t *testing.T) (mainDir, remote string, api *fakeAPI) {
	t.Helper()
	_, remote, api = setup(t)
	pushOtherFile(t, remote, "main", "adapter.toml", "v1\n", "chore: initial adapter")
	mainDir = filepath.Join(t.TempDir(), "main")
	gitIn(t, filepath.Dir(mainDir), "clone", "-q", "-b", "main", remote, mainDir)
	gitIn(t, mainDir, "remote", "set-url", "origin", "https://github.com/acme/widgets.git")
	return mainDir, remote, api
}

func TestFetchFastForwardClean(t *testing.T) {
	t.Run("behind default branch fast-forwards working tree", func(t *testing.T) {
		mainDir, remote, api := setupMainCheckout(t)
		nextMain := pushOtherFile(t, remote, "main", "adapter.toml", "v2\n", "chore: update adapter")

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 0 {
			t.Fatalf("fetch --ff: code %d, out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != nextMain {
			t.Fatalf("HEAD at %s, want %s", got, nextMain)
		}
		if got := gitIn(t, mainDir, "rev-parse", "refs/remotes/origin/main"); got != nextMain {
			t.Fatalf("origin/main at %s, want %s", got, nextMain)
		}
		b, err := os.ReadFile(filepath.Join(mainDir, "adapter.toml"))
		if err != nil || string(b) != "v2\n" {
			t.Fatalf("adapter.toml = %q (%v), want v2", b, err)
		}
		if !strings.Contains(out.String(), "fast-forwarded main") {
			t.Fatalf("expected fast-forward log in stdout, got %q", &out)
		}
		if api.revoked != 1 {
			t.Fatalf("revoked %d of 1 token", api.revoked)
		}
	})

	t.Run("already up to date succeeds without moving", func(t *testing.T) {
		mainDir, _, _ := setupMainCheckout(t)
		before := gitIn(t, mainDir, "rev-parse", "HEAD")

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 0 {
			t.Fatalf("fetch --ff: code %d, out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != before {
			t.Fatalf("HEAD moved to %s, want %s", got, before)
		}
	})

	t.Run("harmless untracked file does not block fast-forward", func(t *testing.T) {
		mainDir, remote, _ := setupMainCheckout(t)
		untracked := filepath.Join(mainDir, "notes.tmp")
		if err := os.WriteFile(untracked, []byte("scratch\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		nextMain := pushOtherFile(t, remote, "main", "adapter.toml", "v2\n", "chore: update adapter")

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 0 {
			t.Fatalf("fetch --ff: code %d, out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != nextMain {
			t.Fatalf("HEAD at %s, want %s", got, nextMain)
		}
		b, err := os.ReadFile(untracked)
		if err != nil || string(b) != "scratch\n" {
			t.Fatalf("untracked file changed: %q (%v)", b, err)
		}
	})

	t.Run("ahead of origin/main without lagging succeeds and keeps local commit", func(t *testing.T) {
		mainDir, _, _ := setupMainCheckout(t)
		gitIn(t, mainDir, "commit", "-q", "--allow-empty", "-m", "chore: local commit")
		localHead := gitIn(t, mainDir, "rev-parse", "HEAD")

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 0 {
			t.Fatalf("fetch --ff: code %d, out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != localHead {
			t.Fatalf("HEAD moved to %s, want %s", got, localHead)
		}
	})

	t.Run("repo hooks do not run during fast-forward", func(t *testing.T) {
		mainDir, remote, _ := setupMainCheckout(t)
		hooks := filepath.Join(t.TempDir(), "hooks")
		if err := os.Mkdir(hooks, 0o755); err != nil {
			t.Fatal(err)
		}
		ran := filepath.Join(t.TempDir(), "ran")
		for _, name := range []string{"post-merge", "post-checkout", "reference-transaction"} {
			if err := os.WriteFile(filepath.Join(hooks, name), []byte("#!/bin/sh\ntouch "+ran+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		gitIn(t, mainDir, "config", "core.hooksPath", hooks)
		nextMain := pushOtherFile(t, remote, "main", "adapter.toml", "v2\n", "chore: update adapter")

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 0 {
			t.Fatalf("fetch --ff: code %d, out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != nextMain {
			t.Fatalf("HEAD at %s, want %s", got, nextMain)
		}
		if _, err := os.Stat(ran); err == nil {
			t.Fatal("a repo hook ran during fetch --ff")
		}
	})

	t.Run("plain fetch without --ff leaves HEAD unchanged", func(t *testing.T) {
		mainDir, remote, _ := setupMainCheckout(t)
		before := gitIn(t, mainDir, "rev-parse", "HEAD")
		nextMain := pushOtherFile(t, remote, "main", "adapter.toml", "v2\n", "chore: update adapter")

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "-C", mainDir}, &out, &errb); code != 0 {
			t.Fatalf("fetch: code %d, out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != before {
			t.Fatalf("plain fetch moved HEAD to %s, want %s", got, before)
		}
		if got := gitIn(t, mainDir, "rev-parse", "refs/remotes/origin/main"); got != nextMain {
			t.Fatalf("origin/main at %s, want %s", got, nextMain)
		}
	})
}

func TestFetchFastForwardRefusesUnsafeCheckout(t *testing.T) {
	t.Run("unstaged tracked change", func(t *testing.T) {
		mainDir, remote, _ := setupMainCheckout(t)
		before := gitIn(t, mainDir, "rev-parse", "HEAD")
		nextMain := pushOtherFile(t, remote, "main", "adapter.toml", "v2\n", "chore: update adapter")
		if err := os.WriteFile(filepath.Join(mainDir, "adapter.toml"), []byte("local dirty\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 3 {
			t.Fatalf("fetch --ff dirty: code %d, want 3; out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != before {
			t.Fatalf("HEAD moved to %s on dirty checkout, want %s", got, before)
		}
		if got := gitIn(t, mainDir, "rev-parse", "refs/remotes/origin/main"); got != nextMain {
			t.Fatalf("origin/main was not fetched: %s, want %s", got, nextMain)
		}
		b, err := os.ReadFile(filepath.Join(mainDir, "adapter.toml"))
		if err != nil || string(b) != "local dirty\n" {
			t.Fatalf("dirty file was modified or reset: %q (%v)", b, err)
		}
		if stash := gitIn(t, mainDir, "stash", "list"); stash != "" {
			t.Fatalf("dirty checkout was stashed: %q", stash)
		}
		if !strings.Contains(errb.String(), "tracked changes") {
			t.Fatalf("stderr should explain dirty checkout, got %q", &errb)
		}

		// Once a person restores the tracked file, the next fetch --ff fast-forwards cleanly.
		gitIn(t, mainDir, "checkout", "--", "adapter.toml")
		out.Reset()
		errb.Reset()
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 0 {
			t.Fatalf("fetch --ff after fix: code %d, out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != nextMain {
			t.Fatalf("HEAD after fix at %s, want %s", got, nextMain)
		}
	})

	t.Run("staged tracked change", func(t *testing.T) {
		mainDir, remote, _ := setupMainCheckout(t)
		before := gitIn(t, mainDir, "rev-parse", "HEAD")
		pushOtherFile(t, remote, "main", "other.txt", "remote\n", "chore: add other")
		if err := os.WriteFile(filepath.Join(mainDir, "adapter.toml"), []byte("staged\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, mainDir, "add", "adapter.toml")

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 3 {
			t.Fatalf("fetch --ff staged: code %d, want 3; out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != before {
			t.Fatalf("HEAD moved to %s on staged checkout, want %s", got, before)
		}
		if stash := gitIn(t, mainDir, "stash", "list"); stash != "" {
			t.Fatalf("staged checkout was stashed: %q", stash)
		}
	})

	t.Run("dirty checkout even when already at origin/main", func(t *testing.T) {
		mainDir, _, _ := setupMainCheckout(t)
		if err := os.WriteFile(filepath.Join(mainDir, "adapter.toml"), []byte("dirty\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 3 {
			t.Fatalf("fetch --ff dirty at tip: code %d, want 3; out %q, err %q", code, &out, &errb)
		}
		b, err := os.ReadFile(filepath.Join(mainDir, "adapter.toml"))
		if err != nil || string(b) != "dirty\n" {
			t.Fatalf("dirty file was reset: %q (%v)", b, err)
		}
	})

	t.Run("on another branch", func(t *testing.T) {
		mainDir, remote, _ := setupMainCheckout(t)
		gitIn(t, mainDir, "switch", "-q", "-c", "feat/other")
		before := gitIn(t, mainDir, "rev-parse", "HEAD")
		pushOtherFile(t, remote, "main", "adapter.toml", "v2\n", "chore: update adapter")

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 3 {
			t.Fatalf("fetch --ff other branch: code %d, want 3; out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "symbolic-ref", "--short", "HEAD"); got != "feat/other" {
			t.Fatalf("switched away from feat/other to %q", got)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != before {
			t.Fatalf("HEAD moved to %s, want %s", got, before)
		}
		if !strings.Contains(errb.String(), "feat/other") {
			t.Fatalf("stderr should name current branch, got %q", &errb)
		}
	})

	t.Run("detached HEAD", func(t *testing.T) {
		mainDir, remote, _ := setupMainCheckout(t)
		before := gitIn(t, mainDir, "rev-parse", "HEAD")
		gitIn(t, mainDir, "checkout", "-q", "--detach", before)
		pushOtherFile(t, remote, "main", "adapter.toml", "v2\n", "chore: update adapter")

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 3 {
			t.Fatalf("fetch --ff detached: code %d, want 3; out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != before {
			t.Fatalf("HEAD moved to %s, want %s", got, before)
		}
		if !strings.Contains(errb.String(), "detached HEAD") {
			t.Fatalf("stderr should explain detached HEAD, got %q", &errb)
		}
	})

	t.Run("diverged from origin/main", func(t *testing.T) {
		mainDir, remote, _ := setupMainCheckout(t)
		gitIn(t, mainDir, "commit", "-q", "--allow-empty", "-m", "chore: local commit")
		localHead := gitIn(t, mainDir, "rev-parse", "HEAD")
		nextMain := pushOtherFile(t, remote, "main", "adapter.toml", "v2\n", "chore: remote commit")

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 3 {
			t.Fatalf("fetch --ff diverged: code %d, want 3; out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != localHead {
			t.Fatalf("diverged HEAD was moved or reset to %s, want %s", got, localHead)
		}
		if got := gitIn(t, mainDir, "rev-parse", "refs/remotes/origin/main"); got != nextMain {
			t.Fatalf("origin/main was not fetched: %s, want %s", got, nextMain)
		}
		if stash := gitIn(t, mainDir, "stash", "list"); stash != "" {
			t.Fatalf("diverged checkout was stashed: %q", stash)
		}
		if !strings.Contains(errb.String(), "diverged") {
			t.Fatalf("stderr should explain divergence, got %q", &errb)
		}
	})

	t.Run("mid-operation MERGE_HEAD exists", func(t *testing.T) {
		mainDir, remote, _ := setupMainCheckout(t)
		before := gitIn(t, mainDir, "rev-parse", "HEAD")
		pushOtherFile(t, remote, "main", "adapter.toml", "v2\n", "chore: update adapter")
		mergeHead := filepath.Join(mainDir, ".git", "MERGE_HEAD")
		if err := os.WriteFile(mergeHead, []byte(before+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 3 {
			t.Fatalf("fetch --ff mid-merge: code %d, want 3; out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != before {
			t.Fatalf("HEAD moved to %s, want %s", got, before)
		}
	})

	t.Run("colliding untracked file", func(t *testing.T) {
		mainDir, remote, _ := setupMainCheckout(t)
		before := gitIn(t, mainDir, "rev-parse", "HEAD")
		pushOtherFile(t, remote, "main", "newfile.txt", "from remote\n", "chore: add newfile")
		collision := filepath.Join(mainDir, "newfile.txt")
		if err := os.WriteFile(collision, []byte("my untracked\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", mainDir}, &out, &errb); code != 3 {
			t.Fatalf("fetch --ff colliding untracked: code %d, want 3; out %q, err %q", code, &out, &errb)
		}
		if got := gitIn(t, mainDir, "rev-parse", "HEAD"); got != before {
			t.Fatalf("HEAD moved to %s, want %s", got, before)
		}
		b, err := os.ReadFile(collision)
		if err != nil || string(b) != "my untracked\n" {
			t.Fatalf("untracked file overwritten: %q (%v)", b, err)
		}
	})

	t.Run("unborn branch in empty repository", func(t *testing.T) {
		_, _, _ = setup(t)
		fresh := filepath.Join(t.TempDir(), "fresh")
		if err := os.Mkdir(fresh, 0o755); err != nil {
			t.Fatal(err)
		}
		gitIn(t, fresh, "init", "-q", "-b", "main")
		gitIn(t, fresh, "remote", "add", "origin", "https://github.com/acme/widgets.git")

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", fresh}, &out, &errb); code != 3 {
			t.Fatalf("fetch --ff unborn: code %d, want 3; out %q, err %q", code, &out, &errb)
		}
	})

	t.Run("bare repository", func(t *testing.T) {
		_, _, _ = setup(t)
		bare := filepath.Join(t.TempDir(), "bare.git")
		gitIn(t, filepath.Dir(bare), "init", "-q", "--bare", "-b", "main", bare)
		gitIn(t, bare, "remote", "add", "origin", "https://github.com/acme/widgets.git")

		var out, errb bytes.Buffer
		if code := run([]string{"fetch", "--ff", "-C", bare}, &out, &errb); code != 3 {
			t.Fatalf("fetch --ff bare: code %d, want 3; out %q, err %q", code, &out, &errb)
		}
		if !strings.Contains(errb.String(), "bare") {
			t.Fatalf("stderr should mention bare repository, got %q", &errb)
		}
	})
}

func TestForemanFastForwardsAndRefusesClaimOnBlockedCheckout(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "local function fetch_base()")
	j := strings.Index(src, "local function claim_one()")
	if i < 0 || j < i {
		t.Fatal("no fetch_base before claim_one in rex/foreman.lua")
	}
	fetchBody := src[i:j]
	if !strings.Contains(fetchBody, `"fetch", "--ff"`) {
		t.Fatal("fetch_base must pass --ff to hyp fetch")
	}
	if !strings.Contains(fetchBody, "tonumber(r.code) == 3") && !strings.Contains(fetchBody, "r.code == 3") {
		t.Fatal("fetch_base must detect exit code 3 when --ff refuses the checkout")
	}
	if !strings.Contains(fetchBody, "return false") {
		t.Fatal("fetch_base must return false when the main checkout cannot be fast-forwarded")
	}
	if strings.Contains(fetchBody, "error(") {
		t.Fatal("fetch_base must never raise an error")
	}
	claimBody := src[j:]
	end := strings.Index(claimBody, "\nend\n")
	if end > 0 {
		claimBody = claimBody[:end]
	}
	check := strings.Index(claimBody, "if not fetch_base() then")
	launch := strings.Index(claimBody, `"rex", "do", lane_script`)
	if check < 0 || launch < 0 || check > launch {
		t.Fatalf("claim_one must stop before lane launch when fetch_base() returns false (check=%d launch=%d)", check, launch)
	}
	blockEnd := strings.Index(claimBody[check:], "\n  end")
	if blockEnd < 0 || !strings.Contains(claimBody[check:check+blockEnd], "return") {
		t.Fatal("claim_one must return without claiming when fetch_base() fails fast-forward")
	}
	if strings.Contains(claimBody[check:check+blockEnd], "want_claim = false") {
		t.Fatal("claim_one must keep want_claim when blocked on checkout so claiming resumes after a person fixes it")
	}
}
