package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/push"
)

// conflictEnv is a claimed lane with a pushed pull request that GitHub says conflicts, and a
// local "GitHub" its base can be fetched from.
type conflictEnv struct {
	*laneEnvT
	remote string
	// withApp runs a function with the App configured, as the planned ops are run.
	withApp func(func())
}

func newConflictEnv(t *testing.T) *conflictEnv {
	t.Helper()
	// setup gives the App, its key and its API; the lane and its remote are the claim's own.
	setup(t)
	appID, appURL, remoteURL := os.Getenv("HYPERION_APP_ID"), apiBase, pushURL
	e := newLaneEnv(t)
	boardAPIBase := apiBase // the fake GitHub the tick reads the pull request from

	remote := filepath.Join(t.TempDir(), "remote.git")
	gitIn(t, e.wd, "init", "-q", "--bare", "-b", "main", remote)
	pushURL = func(push.Remote) string { return remote }
	t.Cleanup(func() { pushURL = remoteURL })

	wt := e.info.Worktree
	// The base has a changelog, and both lanes add their line to it.
	gitIn(t, e.root, "push", "-q", remote, "main")
	pushFile(t, remote, "main", "CHANGELOG.md", "changes:\n", "docs: add a changelog")
	gitIn(t, wt, "fetch", "-q", remote, "+refs/heads/main:refs/remotes/origin/main")
	gitIn(t, wt, "reset", "-q", "--hard", "origin/main")
	writeFile(t, filepath.Join(wt, "CHANGELOG.md"), "changes:\n- this lane\n")
	gitIn(t, wt, "add", "CHANGELOG.md")
	gitIn(t, wt, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "feat: this lane")
	head := gitIn(t, wt, "rev-parse", "HEAD")
	gitIn(t, wt, "push", "-q", remote, "HEAD:refs/heads/"+e.info.Branch)
	gitIn(t, wt, "update-ref", "refs/remotes/origin/"+e.info.Branch, head)
	e.pushed(t, head, 7)
	e.gh.pr = "pr_conflict.json"
	e.beat(t, hook.Beat{Event: "Stop"})

	// The tick reads with the board token; the ops it plans run with the App.
	t.Cleanup(func() { apiBase = boardAPIBase })
	return &conflictEnv{laneEnvT: e, remote: remote, withApp: func(run func()) {
		t.Setenv("HYPERION_APP_ID", appID)
		apiBase = appURL
		defer func() {
			t.Setenv("HYPERION_APP_ID", "")
			apiBase = boardAPIBase
		}()
		run()
	}}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// runOps runs a step's hyp ops as the foreman does: in order, stopping at the first that fails.
func (c *conflictEnv) runOps(t *testing.T, s foreman.Step) (code int, errs string) {
	t.Helper()
	c.withApp(func() {
		for _, o := range s.Ops {
			if o.Op != "hyp" {
				continue
			}
			var out, errb string
			if code, out, errb = hyp(o.Argv...); code != 0 {
				errs = out + errb
				return
			}
		}
	})
	return code, errs
}

// Two lanes edit the same line and one merges. The conflicting lane is not woken on the
// verdict: Hyperion rebases it first, which fetches the base, and the next tick wakes it
// with the conflicting files in its brief.
func TestTickFetchesTheBaseBeforeWakingAConflictingLane(t *testing.T) {
	c := newConflictEnv(t)
	wt := c.info.Worktree
	merged := pushFile(t, c.remote, "main", "CHANGELOG.md", "changes:\n- the other lane\n", "feat: the other lane")

	s := c.tick(t, "done\n")
	if s.Action != foreman.ActRebase || opNames(s) != "hyp:rebase" {
		t.Fatalf("on the conflict: %+v (%s)", s, opNames(s))
	}
	if code, errs := c.runOps(t, s); code != rebaseFailedExit {
		t.Fatalf("rebase: code %d, %s", code, errs)
	}
	if got := gitIn(t, wt, "rev-parse", "refs/remotes/origin/main"); got != merged {
		t.Fatalf("origin/main is %s, want the merged %s", got, merged)
	}

	s = c.tick(t, "done\n")
	if s.Action != foreman.ActWake || s.Kind != "conflict" || opNames(s) != "hyp:brief hyp:wake-decision hyp:lane reopen" {
		t.Fatalf("after the failed rebase: %+v (%s)", s, opNames(s))
	}
	if code, errs := c.runOps(t, s); code != 0 {
		t.Fatalf("wake: code %d, %s", code, errs)
	}
	brief, err := os.ReadFile(c.info.Brief)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"CHANGELOG.md", "git rebase origin/main"} {
		if !strings.Contains(string(brief), want) {
			t.Errorf("brief missing %q:\n%s", want, brief)
		}
	}
	if _, err := lane.Git(context.Background(), wt, "merge-base", "--is-ancestor", merged, "origin/main"); err != nil {
		t.Errorf("the woken lane's origin/main lacks the merged commit: %v", err)
	}
}

// A rebase that ends with nothing for the plan to read, here a worktree it refuses, is not
// run again at the same head: the lane is woken as before. A handback starts afresh.
func TestTickDoesNotRepeatAConflictRebase(t *testing.T) {
	c := newConflictEnv(t)
	writeFile(t, filepath.Join(c.info.Worktree, "CHANGELOG.md"), "not committed\n")

	// Looking is not trying: a tick whose ops never run plans the rebase again.
	c.tick(t, "done\n")
	s := c.tick(t, "done\n")
	if s.Action != foreman.ActRebase {
		t.Fatalf("on the conflict: %+v (%s)", s, opNames(s))
	}
	if code, errs := c.runOps(t, s); code != 1 || !strings.Contains(errs, "uncommitted") {
		t.Fatalf("rebase: code %d, %s", code, errs)
	}
	s = c.tick(t, "done\n")
	if s.Action != foreman.ActWake || s.Kind != "conflict" {
		t.Fatalf("after the refused rebase: %+v (%s)", s, opNames(s))
	}

	if _, err := c.jr.Append("acme-widgets", "PVTI_claim0102", "needs_you", map[string]any{"kind": "conflict"}); err != nil {
		t.Fatal(err)
	}
	if s = c.tick(t, "done\n"); s.Action != foreman.ActRebase {
		t.Fatalf("after a handback: %+v (%s)", s, opNames(s))
	}
}
