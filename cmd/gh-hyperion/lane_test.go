package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

func TestLaneDoneBranchDeletedWhenMergedAtTip(t *testing.T) {
	e := newLaneEnv(t)
	// Clear cleanup so `make clean` is not needed here.
	os.WriteFile(filepath.Join(e.root, ".hyperion.toml"), []byte(strings.Replace(claimAdapter, `cleanup = "make clean"`, "", 1)), 0o644)

	head := e.commit(t)
	e.pushed(t, head, 7)
	// Simulate a remote tracking ref for the branch: lane done must never touch it.
	if _, err := lane.Git(context.Background(), e.root, "update-ref", "refs/remotes/origin/"+e.info.Branch, head); err != nil {
		t.Fatal(err)
	}
	e.gh.pr = "pr_merged.json"

	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	repo := lane.Repo{Dir: e.root}
	if repo.BranchExists(context.Background(), e.info.Branch) {
		t.Errorf("local branch %s was not deleted\nstdout:\n%s", e.info.Branch, out)
	}
	if !strings.Contains(out, "branch "+e.info.Branch+" deleted") || !strings.Contains(out, "pull request #7") {
		t.Errorf("output does not explain deletion:\n%s", out)
	}
	// Remote tracking ref must never be touched.
	if _, err := lane.Git(context.Background(), e.root, "rev-parse", "--verify", "refs/remotes/origin/"+e.info.Branch); err != nil {
		t.Errorf("remote ref was touched: %v", err)
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if last := es[len(es)-1]; last.Kind != "close" || last.Fields["branch_deleted"] != true {
		t.Errorf("close journal entry = %+v", last)
	}
}

func TestLaneDoneBranchDeletedWhenNoCommitsBeyondBase(t *testing.T) {
	noCleanup := strings.Replace(claimAdapter, `cleanup = "make clean"`, "", 1)
	e := newClaimEnv(t, noCleanup, "claim-items.json", writeOps)
	gh := newFakeGitHub(t)
	// Advance origin/main ahead of local main so HEAD is behind base: the branch claimed
	// from origin/main has zero commits beyond origin/main and must still be deleted without
	// calling GitHub (git branch -d against HEAD would fail).
	tree, err := lane.Git(context.Background(), e.root, "rev-parse", "HEAD^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	aheadMain, err := lane.Git(context.Background(), e.root, "commit-tree", tree, "-p", "HEAD", "-m", "chore: advance base")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(context.Background(), e.root, "update-ref", "refs/remotes/origin/main", aheadMain); err != nil {
		t.Fatal(err)
	}
	info := claimed(t, e)
	e.s.On("Items", "claim-items-running.json")

	code, out, errb := hyp("lane", "done", "--json", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	if gh.queries != 0 {
		t.Errorf("GitHub was queried (%d times) for a branch with no commits beyond base", gh.queries)
	}
	if (lane.Repo{Dir: e.root}).BranchExists(context.Background(), info.Branch) {
		t.Errorf("local branch %s was not deleted", info.Branch)
	}
	var res struct {
		BranchDeleted bool     `json:"branch_deleted"`
		Steps         []string `json:"steps"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal %q: %v", out, err)
	}
	if !res.BranchDeleted {
		t.Errorf("branch_deleted = false, want true; result = %+v", res)
	}
	joined := strings.Join(res.Steps, "\n")
	if !strings.Contains(joined, "branch "+info.Branch+" deleted") || !strings.Contains(joined, "origin/main") {
		t.Errorf("steps do not say why branch was deleted:\n%s", joined)
	}
}

func TestLaneDoneBranchKeptCases(t *testing.T) {
	noCleanup := strings.Replace(claimAdapter, `cleanup = "make clean"`, "", 1)

	t.Run("unpushed commits and no pull request", func(t *testing.T) {
		e := newLaneEnvWith(t, noCleanup)
		e.commit(t)
		code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		if e.gh.queries != 0 {
			t.Errorf("GitHub was queried (%d times) when no pull request was recorded", e.gh.queries)
		}
		if !(lane.Repo{Dir: e.root}).BranchExists(context.Background(), e.info.Branch) {
			t.Errorf("unpushed branch %s was deleted", e.info.Branch)
		}
		if !strings.Contains(out, "branch "+e.info.Branch+" kept") || !strings.Contains(out, "no pull request") {
			t.Errorf("output does not say why branch was kept:\n%s", out)
		}
	})

	t.Run("pull request still open", func(t *testing.T) {
		e := newLaneEnvWith(t, noCleanup)
		head := e.commit(t)
		e.pushed(t, head, 7)
		e.gh.pr = "pr_mixed.json" // state: OPEN
		code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		if !(lane.Repo{Dir: e.root}).BranchExists(context.Background(), e.info.Branch) {
			t.Errorf("branch with open PR was deleted")
		}
		if !strings.Contains(out, "branch "+e.info.Branch+" kept") || !strings.Contains(out, "pull request #7 is open") {
			t.Errorf("output does not say PR is open:\n%s", out)
		}
	})

	t.Run("pull request closed without merging", func(t *testing.T) {
		e := newLaneEnvWith(t, noCleanup)
		head := e.commit(t)
		e.pushed(t, head, 7)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"data":{"repository":{"pullRequest":{"state":"CLOSED","headRefOid":%q}}}}`, head)
		}))
		t.Cleanup(srv.Close)
		oldAPI := apiBase
		apiBase = srv.URL
		t.Cleanup(func() { apiBase = oldAPI })
		t.Setenv(board.TokenEnv, boardtest.Token)

		code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		if !(lane.Repo{Dir: e.root}).BranchExists(context.Background(), e.info.Branch) {
			t.Errorf("branch with closed PR was deleted")
		}
		if !strings.Contains(out, "branch "+e.info.Branch+" kept") || !strings.Contains(out, "pull request #7 is closed") {
			t.Errorf("output does not say PR is closed:\n%s", out)
		}
	})

	t.Run("pull request merged but branch has extra local commit", func(t *testing.T) {
		e := newLaneEnvWith(t, noCleanup)
		pushedHead := e.commit(t)
		e.pushed(t, pushedHead, 7)
		e.gh.pr = "pr_merged.json" // merged at pushedHead
		tip := e.commit(t)         // unpushed commit after merge

		code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		if !(lane.Repo{Dir: e.root}).BranchExists(context.Background(), e.info.Branch) {
			t.Errorf("branch with commit beyond merged PR head was deleted")
		}
		if !strings.Contains(out, "branch "+e.info.Branch+" kept") || !strings.Contains(out, short(pushedHead)) || !strings.Contains(out, short(tip)) {
			t.Errorf("output does not explain head mismatch:\n%s", out)
		}
	})

	t.Run("force never force-deletes unmerged branch", func(t *testing.T) {
		e := newLaneEnvWith(t, noCleanup)
		e.commit(t)
		// Dirty worktree requires --force to remove, but --force must still keep the branch.
		os.WriteFile(filepath.Join(e.info.Worktree, "wip.txt"), []byte("wip"), 0o644)

		code, out, errb := hyp("lane", "done", "--force", "-C", e.root, "PVTI_claim0102")
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		if _, err := os.Stat(e.info.Worktree); err == nil {
			t.Error("worktree was not removed with --force")
		}
		if !(lane.Repo{Dir: e.root}).BranchExists(context.Background(), e.info.Branch) {
			t.Errorf("--force deleted an unmerged branch")
		}
		if !strings.Contains(out, "branch "+e.info.Branch+" kept") {
			t.Errorf("output does not say branch was kept:\n%s", out)
		}
	})

	t.Run("github api error keeps branch and finishes lane", func(t *testing.T) {
		e := newLaneEnvWith(t, noCleanup)
		head := e.commit(t)
		e.pushed(t, head, 7)
		e.gh.failPR = true

		code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		if !(lane.Repo{Dir: e.root}).BranchExists(context.Background(), e.info.Branch) {
			t.Errorf("branch was deleted despite API error")
		}
		if !strings.Contains(out, "branch "+e.info.Branch+" kept") || !strings.Contains(out, "502") {
			t.Errorf("output does not explain API failure:\n%s", out)
		}
	})

	t.Run("previous run merged PR does not delete new run unmerged branch", func(t *testing.T) {
		e := newLaneEnvWith(t, noCleanup)
		// First run: commit, push, merge, finish.
		head := e.commit(t)
		e.pushed(t, head, 7)
		e.gh.pr = "pr_merged.json"
		if code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102"); code != 0 {
			t.Fatalf("first done: code %d, out %q, err %q", code, out, errb)
		}
		// Second run of the same item: claim again, make an unmerged commit, do not push.
		e.s.On("Items", "claim-items.json")
		info2 := claimed(t, e.claimEnv)
		e.s.On("Items", "claim-items-running.json")
		if _, err := lane.Git(context.Background(), info2.Worktree, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-q", "--allow-empty", "-m", "feat: round 2"); err != nil {
			t.Fatal(err)
		}
		e.gh.queries = 0
		code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
		if code != 0 {
			t.Fatalf("second done: code %d, out %q, err %q", code, out, errb)
		}
		if e.gh.queries != 0 {
			t.Errorf("second run queried GitHub (%d times) using old run's PR", e.gh.queries)
		}
		if !(lane.Repo{Dir: e.root}).BranchExists(context.Background(), info2.Branch) {
			t.Errorf("second run's unmerged branch %s was deleted", info2.Branch)
		}
		if !strings.Contains(out, "branch "+info2.Branch+" kept") {
			t.Errorf("output:\n%s", out)
		}
	})

	t.Run("pull request not found keeps branch", func(t *testing.T) {
		e := newLaneEnvWith(t, noCleanup)
		head := e.commit(t)
		e.pushed(t, head, 7)
		e.gh.pr = "pr_missing.json"
		code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		if !(lane.Repo{Dir: e.root}).BranchExists(context.Background(), e.info.Branch) {
			t.Errorf("branch was deleted when PR was missing")
		}
		if !strings.Contains(out, "branch "+e.info.Branch+" kept") || !strings.Contains(out, "not found") {
			t.Errorf("output:\n%s", out)
		}
	})

	t.Run("branch already gone before done", func(t *testing.T) {
		e := newLaneEnvWith(t, noCleanup)
		if err := (lane.Repo{Dir: e.root}).RemoveWorktree(context.Background(), e.info.Worktree, false); err != nil {
			t.Fatal(err)
		}
		if err := (lane.Repo{Dir: e.root}).DeleteBranch(context.Background(), e.info.Branch); err != nil {
			t.Fatal(err)
		}
		code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		if !strings.Contains(out, "branch "+e.info.Branch+" already gone") {
			t.Errorf("output:\n%s", out)
		}
	})

	t.Run("branch checked out in another worktree is kept", func(t *testing.T) {
		e := newLaneEnvWith(t, noCleanup)
		if err := (lane.Repo{Dir: e.root}).RemoveWorktree(context.Background(), e.info.Worktree, false); err != nil {
			t.Fatal(err)
		}
		// Check out the lane's branch in the main checkout: git refuses to delete it.
		if _, err := lane.Git(context.Background(), e.root, "checkout", "-q", e.info.Branch); err != nil {
			t.Fatal(err)
		}
		code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
		if code != 0 {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		if !(lane.Repo{Dir: e.root}).BranchExists(context.Background(), e.info.Branch) {
			t.Errorf("checked-out branch was deleted")
		}
		if !strings.Contains(out, "branch "+e.info.Branch+" kept (could not delete:") {
			t.Errorf("output:\n%s", out)
		}
	})
}
