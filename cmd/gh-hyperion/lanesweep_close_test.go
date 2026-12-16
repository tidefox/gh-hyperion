package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
)

// sweepLaneEnv is a claimed lane whose pull request merged at the branch's tip, with GitHub
// answering sweep's and lane done's questions.
func sweepLaneEnv(t *testing.T) *laneEnvT {
	t.Helper()
	e := newLaneEnv(t)
	// No cleanup command: `make clean` is not what is tested here.
	os.WriteFile(filepath.Join(e.root, ".hyperion.toml"), []byte(strings.Replace(claimAdapter, `cleanup = "make clean"`, "", 1)), 0o644)
	head := e.commit(t)
	e.pushed(t, head, 7)
	e.gh.pr, e.gh.branch = "pr_merged.json", "branch_merged.json"
	// The remote listing at the end of a sweep must not reach a network.
	old := pushURL
	pushURL = func(push.Remote) string { return filepath.Join(t.TempDir(), "gone.git") }
	t.Cleanup(func() { pushURL = old })
	return e
}

func TestLaneSweepClosesAMergedLaneLikeLaneDone(t *testing.T) {
	e := sweepLaneEnv(t)
	repo := lane.Repo{Dir: e.root}

	code, out, errb := hyp("lane", "sweep", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	if want := "closed lane 2 PVTI_claim0102 (pull request #7 merged at tip "; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	if repo.BranchExists(context.Background(), e.info.Branch) {
		t.Error("the branch was not deleted")
	}
	if _, err := os.Stat(e.info.Worktree); err == nil {
		t.Error("the worktree was not removed")
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if last := es[len(es)-1]; last.Kind != lane.KindClose {
		t.Errorf("journal ends with %+v, want a close", last)
	}
	if _, err := lanerec.ReadState(e.jr, "acme-widgets", "PVTI_claim0102"); err == nil {
		t.Error("the lane's record is still in the state directory")
	}
	if _, freed := e.s.Last("ClearField"); !freed {
		t.Errorf("the slot was not freed on the board; board calls: %v", e.s.Ops())
	}
	// Run again: nothing is left to close.
	if code, out, errb := hyp("lane", "sweep", "-C", e.root); code != 0 || strings.Contains(out, "closed lane") {
		t.Errorf("second sweep: code %d, stdout %q, stderr %q", code, out, errb)
	}
}

func TestLaneSweepKeepsAMergedLaneWithAnExtraFile(t *testing.T) {
	e := sweepLaneEnv(t)
	if err := os.WriteFile(filepath.Join(e.info.Worktree, lane.Dir, "notes.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errb := hyp("lane", "sweep", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	if !strings.Contains(out, "kept") || !strings.Contains(out, ".hyperion/notes.txt") || strings.Contains(out, "closed lane") {
		t.Errorf("output:\n%s", out)
	}
	if _, err := os.Stat(e.info.Worktree); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if last := es[len(es)-1]; last.Kind == lane.KindClose {
		t.Error("the journal was closed")
	}
	if _, freed := e.s.Last("ClearField"); freed {
		t.Error("the slot was freed")
	}
}

func TestLaneSweepKeepsAWorktreeWithAHyperionDirAndNoLaneRecord(t *testing.T) {
	e := sweepLaneEnv(t)
	// The state directory forgets the lane (a hand-made worktree looks the same).
	if err := lanerec.RemoveState(e.jr, "acme-widgets", "PVTI_claim0102"); err != nil {
		t.Fatal(err)
	}

	code, out, errb := hyp("lane", "sweep", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	if !strings.Contains(out, "kept") || !strings.Contains(out, "ignored file: .hyperion/") || strings.Contains(out, "closed lane") {
		t.Errorf("output:\n%s", out)
	}
	if _, err := os.Stat(e.info.Worktree); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
}
