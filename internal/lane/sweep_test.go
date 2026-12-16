package lane

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecideSweepPR(t *testing.T) {
	tip := "1111111111112222222222223333333333334444"
	other := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	for name, tc := range map[string]struct {
		prs    []SweepPR
		err    error
		wantOK bool
		wantPR int
		wantIn string
	}{
		"github read error fails closed": {
			err:    errors.New("502 Bad Gateway"),
			wantIn: "GitHub read failed",
		},
		"no PR": {
			wantIn: "no PR",
		},
		"open PR": {
			prs:    []SweepPR{{Number: 10, State: "OPEN", Head: tip}},
			wantPR: 10, wantIn: "PR open",
		},
		"open PR blocks even with matching merged PR": {
			prs: []SweepPR{
				{Number: 10, State: "MERGED", Head: tip},
				{Number: 11, State: "OPEN", Head: tip},
			},
			wantPR: 11, wantIn: "PR open",
		},
		"closed unmerged": {
			prs:    []SweepPR{{Number: 12, State: "CLOSED", Head: tip}},
			wantPR: 12, wantIn: "closed unmerged",
		},
		"merged at different commit": {
			prs:    []SweepPR{{Number: 13, State: "MERGED", Head: other}},
			wantPR: 13, wantIn: "unpushed or amended commits",
		},
		"merged at tip": {
			prs:    []SweepPR{{Number: 14, State: "MERGED", Head: tip}},
			wantOK: true, wantPR: 14, wantIn: "PR #14 merged",
		},
		"closed earlier PR plus merged at tip": {
			prs: []SweepPR{
				{Number: 14, State: "CLOSED", Head: other},
				{Number: 15, State: "MERGED", Head: tip},
			},
			wantOK: true, wantPR: 15, wantIn: "PR #15 merged",
		},
		"cross-repo PR is ignored": {
			prs:    []SweepPR{{Number: 16, State: "MERGED", Head: tip, CrossRepo: true}},
			wantIn: "no PR",
		},
	} {
		t.Run(name, func(t *testing.T) {
			ok, pr, reason := DecideSweepPR(tip, tc.prs, tc.err)
			if ok != tc.wantOK || pr != tc.wantPR || !strings.Contains(reason, tc.wantIn) {
				t.Errorf("DecideSweepPR = (%v, %d, %q), want (%v, %d, containing %q)",
					ok, pr, reason, tc.wantOK, tc.wantPR, tc.wantIn)
			}
		})
	}
}

func TestIsPlainBuildOutput(t *testing.T) {
	for _, p := range []string{
		"dist/",
		"dist/app.js",
		"build/",
		"target/debug/bin",
		"node_modules/",
		"pkg/foo.test",
		"coverage.out",
		"coverage.html",
		"sub/thing.o",
		"__pycache__/",
		".pytest_cache/",
		".DS_Store",
	} {
		if !isPlainBuildOutput(p) {
			t.Errorf("isPlainBuildOutput(%q) = false, want true", p)
		}
	}
	for _, p := range []string{
		".env",
		".env.local",
		"config/.env",
		"notes.local.md",
		".hyperion/",
		".hyperion/brief.md",
		"secrets.json",
		"tmp/scratch.txt",
		"local.pem",
	} {
		if isPlainBuildOutput(p) {
			t.Errorf("isPlainBuildOutput(%q) = true, want false", p)
		}
	}
}

// sweepFixture builds a local clone backed by a local bare remote with a .gitignore.
type sweepFixture struct {
	repo   Repo
	remote string
}

func newSweepFixture(t *testing.T) sweepFixture {
	t.Helper()
	base := t.TempDir()
	remote := filepath.Join(base, "origin.git")
	if _, err := Git(ctx, base, "init", "--bare", "-q", "-b", "main", remote); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "acme-widgets")
	if _, err := Git(ctx, base, "clone", "-q", remote, dir); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{{"user.name", "Dana"}, {"user.email", "dana@example.com"}, {"commit.gpgsign", "false"}} {
		if _, err := Git(ctx, dir, "config", kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
	gitignore := ".env\n*.local.txt\ndist/\n*.test\ncoverage.out\n"
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(gitignore), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Git(ctx, dir, "add", ".gitignore"); err != nil {
		t.Fatal(err)
	}
	if _, err := Git(ctx, dir, "commit", "-q", "-m", "chore: init"); err != nil {
		t.Fatal(err)
	}
	if _, err := Git(ctx, dir, "push", "-q", "-u", "origin", "main"); err != nil {
		t.Fatal(err)
	}
	return sweepFixture{repo: Repo{Dir: dir}, remote: remote}
}

func (f sweepFixture) addWorktreeCommit(t *testing.T, branch, msg string) (wt, sha string) {
	t.Helper()
	slug := strings.ReplaceAll(branch, "/", "-")
	wt = filepath.Join(filepath.Dir(f.repo.Dir), "wt-"+slug)
	if err := f.repo.AddWorktree(ctx, branch, wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if _, err := Git(ctx, wt, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", msg); err != nil {
		t.Fatal(err)
	}
	sha, err := f.repo.BranchTip(ctx, branch)
	if err != nil {
		t.Fatal(err)
	}
	return wt, sha
}

func (f sweepFixture) addBareBranchCommit(t *testing.T, branch, msg string) string {
	t.Helper()
	wt, sha := f.addWorktreeCommit(t, branch, msg)
	if err := f.repo.RemoveWorktree(ctx, wt, false); err != nil {
		t.Fatal(err)
	}
	return sha
}

func TestSweepMergedAndClean(t *testing.T) {
	f := newSweepFixture(t)
	// Squash-merged branch with clean worktree (no ancestry in main).
	wtClean, shaClean := f.addWorktreeCommit(t, "feat/clean-wt", "feat: clean wt")
	// Merged branch with worktree holding only plain build output.
	wtBuild, shaBuild := f.addWorktreeCommit(t, "feat/build-only", "feat: build only")
	if err := os.MkdirAll(filepath.Join(wtBuild, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtBuild, "dist", "app.js"), []byte("compiled"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtBuild, "pkg.test"), []byte("bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Merged bare branch (no worktree).
	shaBare := f.addBareBranchCommit(t, "feat/bare-merged", "feat: bare")

	prs := map[string][]SweepPR{
		"feat/clean-wt":    {{Number: 1, State: "MERGED", Head: shaClean}},
		"feat/build-only":  {{Number: 2, State: "MERGED", Head: shaBuild}},
		"feat/bare-merged": {{Number: 3, State: "MERGED", Head: shaBare}},
	}
	res, err := f.repo.Sweep(ctx, SweepOptions{
		WorkDir:       f.repo.Dir,
		DefaultBranch: "main",
		LookupPRs: func(_ context.Context, branch string) ([]SweepPR, error) {
			return prs[branch], nil
		},
	})
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if res.Summary.Removed != 3 || res.Summary.Kept != 0 {
		t.Fatalf("Summary = %+v, items = %+v", res.Summary, res.Items)
	}
	for _, b := range []string{"feat/clean-wt", "feat/build-only", "feat/bare-merged"} {
		if f.repo.BranchExists(ctx, b) {
			t.Errorf("branch %s still exists after sweep", b)
		}
	}
	for _, wt := range []string{wtClean, wtBuild} {
		if _, err := os.Stat(wt); err == nil {
			t.Errorf("worktree %s still exists after sweep", wt)
		}
	}
	if !f.repo.BranchExists(ctx, "main") {
		t.Error("default branch main was deleted")
	}
}

func TestSweepKeepReasons(t *testing.T) {
	f := newSweepFixture(t)

	wtOpen, shaOpen := f.addWorktreeCommit(t, "feat/open", "feat: open")
	wtMergedOpen, shaMergedOpen := f.addWorktreeCommit(t, "feat/merged-and-open", "feat: merged and open")
	wtClosed, shaClosed := f.addWorktreeCommit(t, "feat/closed", "feat: closed")
	wtNoPR, _ := f.addWorktreeCommit(t, "feat/no-pr", "feat: no pr")
	wtAmended, shaAmended := f.addWorktreeCommit(t, "feat/amended", "feat: amended")
	// Add a second local commit so tip != merged head.
	if _, err := Git(ctx, wtAmended, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "feat: unpushed"); err != nil {
		t.Fatal(err)
	}
	wtDirtyTracked, shaDirtyTracked := f.addWorktreeCommit(t, "feat/dirty-tracked", "feat: dirty tracked")
	if err := os.WriteFile(filepath.Join(wtDirtyTracked, ".gitignore"), []byte("modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtDirtyUntracked, shaDirtyUntracked := f.addWorktreeCommit(t, "feat/dirty-untracked", "feat: dirty untracked")
	if err := os.WriteFile(filepath.Join(wtDirtyUntracked, "wip.txt"), []byte("wip"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtDirtyIgnored, shaDirtyIgnored := f.addWorktreeCommit(t, "feat/dirty-ignored", "feat: dirty ignored")
	if err := os.WriteFile(filepath.Join(wtDirtyIgnored, ".env"), []byte("SECRET=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtLocked, shaLocked := f.addWorktreeCommit(t, "feat/locked", "feat: locked")
	if _, err := Git(ctx, f.repo.Dir, "worktree", "lock", "--reason", "on removable drive", wtLocked); err != nil {
		t.Fatal(err)
	}
	wtDetached := filepath.Join(filepath.Dir(f.repo.Dir), "wt-detached")
	if _, err := Git(ctx, f.repo.Dir, "worktree", "add", "--detach", wtDetached, "origin/main"); err != nil {
		t.Fatal(err)
	}
	wtFailGH, _ := f.addWorktreeCommit(t, "feat/gh-fail", "feat: gh fail")

	prs := map[string][]SweepPR{
		"feat/open":            {{Number: 10, State: "OPEN", Head: shaOpen}},
		"feat/merged-and-open": {{Number: 11, State: "MERGED", Head: shaMergedOpen}, {Number: 12, State: "OPEN", Head: shaMergedOpen}},
		"feat/closed":          {{Number: 13, State: "CLOSED", Head: shaClosed}},
		"feat/amended":         {{Number: 14, State: "MERGED", Head: shaAmended}},
		"feat/dirty-tracked":   {{Number: 15, State: "MERGED", Head: shaDirtyTracked}},
		"feat/dirty-untracked": {{Number: 16, State: "MERGED", Head: shaDirtyUntracked}},
		"feat/dirty-ignored":   {{Number: 17, State: "MERGED", Head: shaDirtyIgnored}},
		"feat/locked":          {{Number: 18, State: "MERGED", Head: shaLocked}},
	}

	res, err := f.repo.Sweep(ctx, SweepOptions{
		WorkDir:       f.repo.Dir,
		DefaultBranch: "main",
		LookupPRs: func(_ context.Context, branch string) ([]SweepPR, error) {
			if branch == "feat/gh-fail" {
				return nil, errors.New("502 Bad Gateway")
			}
			return prs[branch], nil
		},
	})
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if res.Summary.Removed != 0 {
		t.Fatalf("removed %d items, want 0; items = %+v", res.Summary.Removed, res.Items)
	}

	var buf bytes.Buffer
	res.Format(&buf)
	out := buf.String()

	wantReasons := map[string]string{
		"feat/open":            "PR open",
		"feat/merged-and-open": "PR open",
		"feat/closed":          "closed unmerged",
		"feat/no-pr":           "no PR",
		"feat/amended":         "unpushed or amended commits",
		"feat/dirty-tracked":   "dirty",
		"feat/dirty-untracked": "dirty",
		"feat/dirty-ignored":   "dirty",
		"feat/locked":          "locked",
		"feat/gh-fail":         "GitHub read failed",
	}
	for branch, wantReason := range wantReasons {
		if !f.repo.BranchExists(ctx, branch) {
			t.Errorf("branch %s was deleted", branch)
		}
		found := false
		for _, it := range res.Items {
			if it.Branch == branch {
				found = true
				if it.Action != SweepKept || !strings.Contains(it.Reason, wantReason) {
					t.Errorf("branch %s: item = %+v, want kept with %q", branch, it, wantReason)
				}
			}
		}
		if !found {
			t.Errorf("branch %s missing from output:\n%s", branch, out)
		}
	}

	// Detached worktree must be kept with reason detached.
	if _, err := os.Stat(wtDetached); err != nil {
		t.Errorf("detached worktree was removed: %v", err)
	}
	detachedFound := false
	for _, it := range res.Items {
		if it.Branch == "" && strings.HasSuffix(it.Worktree, "wt-detached") {
			detachedFound = true
			if it.Action != SweepKept || !strings.Contains(it.Reason, "detached") {
				t.Errorf("detached worktree item = %+v, want kept with detached", it)
			}
		}
	}
	if !detachedFound {
		t.Errorf("detached worktree missing from output:\n%s", out)
	}

	// Verify all kept worktrees still exist.
	for _, wt := range []string{wtOpen, wtMergedOpen, wtClosed, wtNoPR, wtAmended, wtDirtyTracked, wtDirtyUntracked, wtDirtyIgnored, wtLocked, wtDetached, wtFailGH} {
		if _, err := os.Stat(wt); err != nil {
			t.Errorf("worktree %s was removed: %v", wt, err)
		}
	}
}

func TestSweepNeverCandidates(t *testing.T) {
	f := newSweepFixture(t)
	// Branch checked out in current worktree (where Sweep runs from).
	wtCur, shaCur := f.addWorktreeCommit(t, "feat/current", "feat: current")
	// Branch checked out in main checkout (non-default branch with a merged PR).
	if _, err := Git(ctx, f.repo.Dir, "checkout", "-q", "-b", "feat/in-main"); err != nil {
		t.Fatal(err)
	}
	if _, err := Git(ctx, f.repo.Dir, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "feat: in main"); err != nil {
		t.Fatal(err)
	}
	shaInMain, err := f.repo.BranchTip(ctx, "feat/in-main")
	if err != nil {
		t.Fatal(err)
	}
	shaMain, err := f.repo.BranchTip(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	// A normal merged branch that SHOULD be removed to verify sweep still ran.
	wtOther, shaOther := f.addWorktreeCommit(t, "feat/other", "feat: other")

	queried := map[string]bool{}
	res, err := f.repo.Sweep(ctx, SweepOptions{
		WorkDir:       wtCur, // running from inside wtCur!
		DefaultBranch: "main",
		LookupPRs: func(_ context.Context, branch string) ([]SweepPR, error) {
			queried[branch] = true
			switch branch {
			case "feat/current":
				return []SweepPR{{Number: 1, State: "MERGED", Head: shaCur}}, nil
			case "feat/in-main":
				return []SweepPR{{Number: 2, State: "MERGED", Head: shaInMain}}, nil
			case "main":
				return []SweepPR{{Number: 3, State: "MERGED", Head: shaMain}}, nil
			case "feat/other":
				return []SweepPR{{Number: 4, State: "MERGED", Head: shaOther}}, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if res.Summary.Removed != 1 {
		t.Fatalf("Summary = %+v, items = %+v; want only feat/other removed", res.Summary, res.Items)
	}
	for _, protected := range []string{"main", "feat/in-main", "feat/current"} {
		if !f.repo.BranchExists(ctx, protected) {
			t.Errorf("protected branch %s was deleted", protected)
		}
		if queried[protected] {
			t.Errorf("protected branch %s should never be a candidate (was queried)", protected)
		}
	}
	if _, err := os.Stat(f.repo.Dir); err != nil {
		t.Errorf("main checkout removed: %v", err)
	}
	if _, err := os.Stat(wtCur); err != nil {
		t.Errorf("current worktree removed: %v", err)
	}
	if _, err := os.Stat(wtOther); err == nil {
		t.Errorf("feat/other worktree was not removed")
	}
}

func TestSweepBranchMovedAfterCheck(t *testing.T) {
	t.Run("bare branch moved during GitHub check", func(t *testing.T) {
		f := newSweepFixture(t)
		sha := f.addBareBranchCommit(t, "feat/raced", "feat: merged tip")

		res, err := f.repo.Sweep(ctx, SweepOptions{
			WorkDir:       f.repo.Dir,
			DefaultBranch: "main",
			LookupPRs: func(_ context.Context, branch string) ([]SweepPR, error) {
				if branch == "feat/raced" {
					// Advance the branch after Sweep captured its tip!
					tree, err := Git(ctx, f.repo.Dir, "rev-parse", branch+"^{tree}")
					if err != nil {
						t.Fatal(err)
					}
					newSHA, err := Git(ctx, f.repo.Dir, "commit-tree", tree, "-p", sha, "-m", "feat: extra commit")
					if err != nil {
						t.Fatal(err)
					}
					if _, err := Git(ctx, f.repo.Dir, "update-ref", "refs/heads/"+branch, newSHA); err != nil {
						t.Fatal(err)
					}
					return []SweepPR{{Number: 20, State: "MERGED", Head: sha}}, nil
				}
				return nil, nil
			},
		})
		if err != nil {
			t.Fatalf("Sweep: %v", err)
		}
		if res.Summary.Removed != 0 || res.Summary.Kept != 1 {
			t.Fatalf("Summary = %+v, items = %+v", res.Summary, res.Items)
		}
		if !f.repo.BranchExists(ctx, "feat/raced") {
			t.Fatal("moved branch was deleted!")
		}
	})

	t.Run("branch with worktree moved during GitHub check", func(t *testing.T) {
		f := newSweepFixture(t)
		wt, sha := f.addWorktreeCommit(t, "feat/raced-wt", "feat: merged tip")

		res, err := f.repo.Sweep(ctx, SweepOptions{
			WorkDir:       f.repo.Dir,
			DefaultBranch: "main",
			LookupPRs: func(_ context.Context, branch string) ([]SweepPR, error) {
				if branch == "feat/raced-wt" {
					if _, err := Git(ctx, wt, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "feat: late commit"); err != nil {
						t.Fatal(err)
					}
					return []SweepPR{{Number: 21, State: "MERGED", Head: sha}}, nil
				}
				return nil, nil
			},
		})
		if err != nil {
			t.Fatalf("Sweep: %v", err)
		}
		if res.Summary.Removed != 0 || res.Summary.Kept != 1 {
			t.Fatalf("Summary = %+v, items = %+v", res.Summary, res.Items)
		}
		if !f.repo.BranchExists(ctx, "feat/raced-wt") {
			t.Fatal("moved branch was deleted!")
		}
		if _, err := os.Stat(wt); err != nil {
			t.Fatalf("worktree of moved branch was removed: %v", err)
		}
	})
}

func TestSweepDryRun(t *testing.T) {
	f := newSweepFixture(t)
	wt, sha := f.addWorktreeCommit(t, "feat/dry", "feat: dry")

	res, err := f.repo.Sweep(ctx, SweepOptions{
		WorkDir:       f.repo.Dir,
		DefaultBranch: "main",
		DryRun:        true,
		LookupPRs: func(_ context.Context, branch string) ([]SweepPR, error) {
			if branch == "feat/dry" {
				return []SweepPR{{Number: 30, State: "MERGED", Head: sha}}, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatalf("Sweep --dry-run: %v", err)
	}
	var buf bytes.Buffer
	res.Format(&buf)
	out := buf.String()
	if !strings.Contains(out, "would remove") || !strings.Contains(out, "feat/dry") {
		t.Errorf("dry-run output missing 'would remove':\n%s", out)
	}
	if !f.repo.BranchExists(ctx, "feat/dry") {
		t.Error("dry-run deleted local branch")
	}
	if _, err := os.Stat(wt); err != nil {
		t.Error("dry-run removed worktree")
	}
}

func TestSweepPruneAndRemoteMerged(t *testing.T) {
	f := newSweepFixture(t)

	// 1. Prunable worktree: create a worktree, then delete its directory on disk.
	wtGone, _ := f.addWorktreeCommit(t, "feat/prunable", "feat: prunable")
	if err := os.RemoveAll(wtGone); err != nil {
		t.Fatal(err)
	}

	// 2. Stale remote-tracking ref: push a branch to origin, then delete it on the bare remote.
	shaStale := f.addBareBranchCommit(t, "feat/stale-remote", "feat: stale remote")
	if _, err := Git(ctx, f.repo.Dir, "push", "-q", "origin", "feat/stale-remote"); err != nil {
		t.Fatal(err)
	}
	if _, err := Git(ctx, f.remote, "branch", "-D", "feat/stale-remote"); err != nil {
		t.Fatal(err)
	}
	// Delete local branch so only stale refs/remotes/origin/feat/stale-remote remains.
	if err := f.repo.DeleteBranch(ctx, "feat/stale-remote"); err != nil {
		t.Fatal(err)
	}
	_ = shaStale

	// 3. Remote branch still on origin whose PR merged at the remote head: list as remote-merged, NEVER delete!
	shaRemoteMerged := f.addBareBranchCommit(t, "feat/remote-merged", "feat: remote merged")
	if _, err := Git(ctx, f.repo.Dir, "push", "-q", "origin", "feat/remote-merged"); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.DeleteBranch(ctx, "feat/remote-merged"); err != nil {
		t.Fatal(err)
	}

	// 4. Remote branch still on origin with open PR: must NOT be listed as remote-merged.
	shaRemoteOpen := f.addBareBranchCommit(t, "feat/remote-open", "feat: remote open")
	if _, err := Git(ctx, f.repo.Dir, "push", "-q", "origin", "feat/remote-open"); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.DeleteBranch(ctx, "feat/remote-open"); err != nil {
		t.Fatal(err)
	}

	res, err := f.repo.Sweep(ctx, SweepOptions{
		WorkDir:       f.repo.Dir,
		DefaultBranch: "main",
		LookupPRs: func(_ context.Context, branch string) ([]SweepPR, error) {
			switch branch {
			case "feat/remote-merged":
				return []SweepPR{{Number: 40, State: "MERGED", Head: shaRemoteMerged}}, nil
			case "feat/remote-open":
				return []SweepPR{{Number: 41, State: "OPEN", Head: shaRemoteOpen}}, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}

	// Stale worktree metadata should be pruned.
	wtList, err := Git(ctx, f.repo.Dir, "worktree", "list", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(wtList, "wt-feat-prunable") {
		t.Errorf("prunable worktree was not pruned:\n%s", wtList)
	}

	// Stale remote-tracking ref should be pruned.
	if _, err := Git(ctx, f.repo.Dir, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/feat/stale-remote"); err == nil {
		t.Error("stale remote ref origin/feat/stale-remote was not pruned")
	}

	// Remote merged branch must be listed AND must still exist on the remote!
	if _, err := Git(ctx, f.remote, "rev-parse", "--verify", "--quiet", "refs/heads/feat/remote-merged"); err != nil {
		t.Errorf("remote branch feat/remote-merged was deleted from origin: %v", err)
	}
	if res.Summary.RemoteMerged != 1 {
		t.Fatalf("RemoteMerged = %d, want 1; items = %+v", res.Summary.RemoteMerged, res.Items)
	}
	var buf bytes.Buffer
	res.Format(&buf)
	out := buf.String()
	if !strings.Contains(out, "remote-merged") || !strings.Contains(out, "origin/feat/remote-merged") {
		t.Errorf("output missing remote-merged entry:\n%s", out)
	}
	if strings.Contains(out, "origin/feat/remote-open") {
		t.Errorf("open remote branch listed as remote-merged:\n%s", out)
	}
}
