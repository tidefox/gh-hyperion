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

// laneWorktree makes a worktree on branch with one commit and the files `hyp claim` writes
// into its .hyperion directory, and returns the lane record that names it.
func (f sweepFixture) laneWorktree(t *testing.T, branch string) (Info, string) {
	t.Helper()
	wt, sha := f.addWorktreeCommit(t, branch, "feat: work")
	in := Info{Project: "acme-widgets", Item: "PVTI_x1", Lane: "2", Branch: branch, Worktree: wt}
	if err := WriteRecord(in); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteBrief(wt, "# brief\n"); err != nil {
		t.Fatal(err)
	}
	if err := InstallHooks(ctx, wt, HookOpts{Enabled: true, Trailer: "Assisted-by", Bots: []string{"bot@example.com"}}); err != nil {
		t.Fatal(err)
	}
	return in, sha
}

// laneSweep runs Sweep with in as the only open lane and a pull request that merged at sha.
// The closer stands in for `hyp lane done`: it removes the worktree, as that does.
func (f sweepFixture) laneSweep(t *testing.T, in Info, sha string, dry bool, closeErr error) (SweepResult, *[]Info) {
	t.Helper()
	var closed []Info
	res, err := f.repo.Sweep(ctx, SweepOptions{
		WorkDir:       f.repo.Dir,
		DefaultBranch: "main",
		DryRun:        dry,
		LookupPRs: func(context.Context, string) ([]SweepPR, error) {
			return []SweepPR{{Number: 7, State: "MERGED", Head: sha}}, nil
		},
		Lanes: []Info{in},
		CloseLane: func(ctx context.Context, got Info) (LaneClosed, error) {
			closed = append(closed, got)
			if closeErr != nil {
				return LaneClosed{}, closeErr
			}
			if err := f.repo.RemoveWorktree(ctx, got.Worktree, false); err != nil {
				return LaneClosed{}, err
			}
			return LaneClosed{Steps: []string{"worktree " + got.Worktree + " removed", "journal closed", "lane " + got.Lane + " freed"}}, nil
		},
	})
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	return res, &closed
}

func TestSweepClosesAMergedLaneWithOnlyItsOwnFiles(t *testing.T) {
	f := newSweepFixture(t)
	in, sha := f.laneWorktree(t, "feat/lane-work")

	// Without a lane record the same worktree is kept: Hyperion's files count as work.
	plain, err := f.repo.Sweep(ctx, SweepOptions{
		WorkDir: f.repo.Dir, DefaultBranch: "main", DryRun: true,
		LookupPRs: func(context.Context, string) ([]SweepPR, error) {
			return []SweepPR{{Number: 7, State: "MERGED", Head: sha}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if plain.Summary.Kept != 1 || !strings.Contains(plain.Items[0].Reason, "ignored file: .hyperion/") {
		t.Fatalf("no lane record: want kept for a .hyperion file, got %+v", plain.Items)
	}

	res, closed := f.laneSweep(t, in, sha, false, nil)
	if len(*closed) != 1 || (*closed)[0].Item != "PVTI_x1" {
		t.Fatalf("closer calls = %+v, want one for PVTI_x1", *closed)
	}
	if res.Summary.Removed != 1 || res.Summary.Kept != 0 || res.Summary.LanesClosed != 1 {
		t.Fatalf("Summary = %+v, items = %+v", res.Summary, res.Items)
	}
	var out bytes.Buffer
	res.Format(&out)
	want := "closed lane 2 PVTI_x1 (pull request #7 merged at tip " + shortHash(sha) + ")\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
	if f.repo.BranchExists(ctx, "feat/lane-work") {
		t.Error("branch still exists")
	}
	if _, err := os.Stat(in.Worktree); err == nil {
		t.Error("worktree still exists")
	}
}

func TestSweepLaneDryRunClosesNothing(t *testing.T) {
	f := newSweepFixture(t)
	in, sha := f.laneWorktree(t, "feat/lane-work")
	res, closed := f.laneSweep(t, in, sha, true, nil)
	if len(*closed) != 0 {
		t.Fatalf("closer ran in a dry run: %+v", *closed)
	}
	var out bytes.Buffer
	res.Format(&out)
	if !strings.Contains(out.String(), "would close lane 2 PVTI_x1 (pull request #7 merged at tip ") {
		t.Errorf("output:\n%s", out.String())
	}
	if !f.repo.BranchExists(ctx, "feat/lane-work") {
		t.Error("dry run deleted the branch")
	}
	if _, err := os.Stat(in.Worktree); err != nil {
		t.Error("dry run removed the worktree")
	}
}

func TestSweepKeepsALaneWithAStrayFile(t *testing.T) {
	for name, rel := range map[string]string{
		"extra file":        "notes.txt",
		"extra hook":        "hooks/pre-flight",
		"file in a new dir": "scratch/draft.md",
	} {
		t.Run(name, func(t *testing.T) {
			f := newSweepFixture(t)
			in, sha := f.laneWorktree(t, "feat/"+strings.NewReplacer(" ", "-", "/", "-").Replace(name))
			p := filepath.Join(in.Worktree, Dir, rel)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("mine\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			res, closed := f.laneSweep(t, in, sha, false, nil)
			if len(*closed) != 0 {
				t.Fatalf("closer ran for a worktree with %s", rel)
			}
			if res.Summary.Kept != 1 || res.Summary.Removed != 0 {
				t.Fatalf("Summary = %+v", res.Summary)
			}
			if r := res.Items[0].Reason; !strings.Contains(r, "ignored file: "+Dir+"/"+filepath.Dir(rel)) && !strings.Contains(r, "ignored file: "+Dir+"/"+rel) {
				t.Errorf("reason %q does not name %s", r, rel)
			}
			if _, err := os.Stat(p); err != nil {
				t.Errorf("the file is gone: %v", err)
			}
		})
	}
}

func TestSweepKeepsAHandMadeWorktreeWithAHyperionDir(t *testing.T) {
	f := newSweepFixture(t)
	in, sha := f.laneWorktree(t, "feat/not-a-lane")
	// The same files, but no open lane names this worktree.
	other := in
	other.Worktree = filepath.Join(t.TempDir(), "elsewhere")
	res, closed := f.laneSweep(t, other, sha, false, nil)
	if len(*closed) != 0 || res.Summary.Kept != 1 {
		t.Fatalf("closer calls %+v, Summary %+v", *closed, res.Summary)
	}
	if !strings.Contains(res.Items[0].Reason, "ignored file: .hyperion/") {
		t.Errorf("reason = %q", res.Items[0].Reason)
	}

	// A record that names the worktree but another branch is no record for this one.
	wrong := in
	wrong.Branch = "feat/other"
	res, closed = f.laneSweep(t, wrong, sha, false, nil)
	if len(*closed) != 0 || res.Summary.Kept != 1 {
		t.Fatalf("closer calls %+v, Summary %+v", *closed, res.Summary)
	}
}

func TestSweepKeepsALaneThatWillNotClose(t *testing.T) {
	f := newSweepFixture(t)
	in, sha := f.laneWorktree(t, "feat/lane-work")
	res, closed := f.laneSweep(t, in, sha, false, errors.New("cleanup failed"))
	if len(*closed) != 1 || res.Summary.Kept != 1 || res.Summary.Removed != 0 {
		t.Fatalf("closer calls %+v, Summary %+v", *closed, res.Summary)
	}
	if r := res.Items[0].Reason; !strings.Contains(r, "PVTI_x1 not closed") || !strings.Contains(r, "cleanup failed") {
		t.Errorf("reason = %q", r)
	}
	if !f.repo.BranchExists(ctx, "feat/lane-work") {
		t.Error("the branch was deleted although the lane did not close")
	}
}

func TestSweepKeepsALaneWhoseOwnChecksFail(t *testing.T) {
	f := newSweepFixture(t)
	// Open pull request: lane done must not be reached.
	in, sha := f.laneWorktree(t, "feat/lane-open")
	var closed int
	res, err := f.repo.Sweep(ctx, SweepOptions{
		WorkDir: f.repo.Dir, DefaultBranch: "main",
		LookupPRs: func(context.Context, string) ([]SweepPR, error) {
			return []SweepPR{{Number: 7, State: "OPEN", Head: sha}}, nil
		},
		Lanes:     []Info{in},
		CloseLane: func(context.Context, Info) (LaneClosed, error) { closed++; return LaneClosed{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if closed != 0 || res.Summary.Kept != 1 {
		t.Fatalf("closer calls %d, Summary %+v", closed, res.Summary)
	}

	// Untracked work in the worktree is work, with or without a lane.
	f = newSweepFixture(t)
	in2, sha2 := f.laneWorktree(t, "feat/lane-dirty")
	if err := os.WriteFile(filepath.Join(in2.Worktree, "main.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, closed2 := f.laneSweep(t, in2, sha2, false, nil)
	if len(*closed2) != 0 || res2.Summary.Kept != 1 || !strings.Contains(res2.Items[0].Reason, "untracked: main.go") {
		t.Fatalf("closer calls %+v, items %+v", *closed2, res2.Items)
	}
}
