package lane

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecideBranch(t *testing.T) {
	tip := "1111111111112222222222223333333333334444"
	other := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	for name, tc := range map[string]struct {
		in         BranchCheck
		wantDelete bool
		wantGone   bool
		wantIn     string
	}{
		"already gone": {
			in:       BranchCheck{Base: "origin/main", Exists: false},
			wantGone: true, wantIn: "already gone",
		},
		"no commits beyond base": {
			in:         BranchCheck{Base: "origin/main", Exists: true, Ahead: 0},
			wantDelete: true, wantIn: "no commits beyond origin/main",
		},
		"unmerged commit without PR": {
			in:     BranchCheck{Base: "origin/main", Exists: true, Ahead: 1},
			wantIn: "1 unmerged commit beyond origin/main, no pull request recorded",
		},
		"multiple unmerged commits without PR": {
			in:     BranchCheck{Base: "origin/main", Exists: true, Ahead: 3},
			wantIn: "3 unmerged commits beyond origin/main",
		},
		"base error and no PR": {
			in:     BranchCheck{Base: "origin/main", Exists: true, AheadErr: errors.New("bad ref")},
			wantIn: "cannot compare to origin/main",
		},
		"PR read error": {
			in:     BranchCheck{Base: "origin/main", Exists: true, Ahead: 1, Tip: tip, PRNumber: 7, PRErr: errors.New("502")},
			wantIn: "pull request #7 could not be read: 502",
		},
		"PR not found": {
			in:     BranchCheck{Base: "origin/main", Exists: true, Ahead: 1, Tip: tip, PRNumber: 7},
			wantIn: "pull request #7 not found",
		},
		"PR open": {
			in:     BranchCheck{Base: "origin/main", Exists: true, Ahead: 1, Tip: tip, PRNumber: 7, PR: &BranchPR{Number: 7, State: "OPEN", Head: tip}},
			wantIn: "pull request #7 is open, not merged",
		},
		"PR closed": {
			in:     BranchCheck{Base: "origin/main", Exists: true, Ahead: 1, Tip: tip, PRNumber: 7, PR: &BranchPR{Number: 7, State: "CLOSED", Head: tip}},
			wantIn: "pull request #7 is closed, not merged",
		},
		"PR merged at different commit": {
			in:     BranchCheck{Base: "origin/main", Exists: true, Ahead: 2, Tip: tip, PRNumber: 7, PR: &BranchPR{Number: 7, State: "MERGED", Head: other}},
			wantIn: "pull request #7 merged at " + other[:12] + ", not branch tip " + tip[:12],
		},
		"PR merged with empty head": {
			in:     BranchCheck{Base: "origin/main", Exists: true, Ahead: 1, Tip: tip, PRNumber: 7, PR: &BranchPR{Number: 7, State: "MERGED"}},
			wantIn: "merged at unknown",
		},
		"PR merged at tip": {
			in:         BranchCheck{Base: "origin/main", Exists: true, Ahead: 1, Tip: tip, PRNumber: 7, PR: &BranchPR{Number: 7, State: "MERGED", Head: tip}},
			wantDelete: true, wantIn: "pull request #7 merged at tip " + tip[:12],
		},
		"PR merged at tip even when base missing": {
			in:         BranchCheck{Base: "origin/gone", Exists: true, AheadErr: errors.New("missing"), Tip: tip, PRNumber: 7, PR: &BranchPR{Number: 7, State: "MERGED", Head: tip}},
			wantDelete: true, wantIn: "pull request #7 merged at tip",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := DecideBranch(tc.in)
			if got.Delete != tc.wantDelete || got.Gone != tc.wantGone || !strings.Contains(got.Reason, tc.wantIn) {
				t.Errorf("DecideBranch = %+v, want Delete=%v Gone=%v Reason containing %q", got, tc.wantDelete, tc.wantGone, tc.wantIn)
			}
		})
	}
}

func TestRepoBranchTipAheadAndDeleteAt(t *testing.T) {
	r := repo(t)
	wt := filepath.Join(filepath.Dir(r.Dir), "acme-widgets-b")
	if err := r.AddWorktree(ctx, "feat/b", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	baseSHA, err := Git(ctx, r.Dir, "rev-parse", "origin/main")
	if err != nil {
		t.Fatal(err)
	}
	tip, err := r.BranchTip(ctx, "feat/b")
	if err != nil || tip != baseSHA {
		t.Fatalf("BranchTip = %q, %v; want %q", tip, err, baseSHA)
	}
	if n, err := r.CommitsAhead(ctx, "origin/main", "feat/b"); err != nil || n != 0 {
		t.Fatalf("CommitsAhead(0) = %d, %v", n, err)
	}
	if _, err := Git(ctx, wt, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "feat: one"); err != nil {
		t.Fatal(err)
	}
	newTip, err := r.BranchTip(ctx, "feat/b")
	if err != nil || newTip == baseSHA {
		t.Fatalf("BranchTip after commit = %q, %v", newTip, err)
	}
	if n, err := r.CommitsAhead(ctx, "origin/main", "feat/b"); err != nil || n != 1 {
		t.Fatalf("CommitsAhead(1) = %d, %v", n, err)
	}
	if err := r.RemoveWorktree(ctx, wt, false); err != nil {
		t.Fatal(err)
	}
	// DeleteBranchAt refuses when the branch has moved from expectedTip.
	if err := r.DeleteBranchAt(ctx, "feat/b", baseSHA); err == nil || !strings.Contains(err.Error(), "moved") {
		t.Fatalf("DeleteBranchAt mismatched tip = %v", err)
	}
	if !r.BranchExists(ctx, "feat/b") {
		t.Fatal("branch was deleted despite tip mismatch")
	}
	// Matching tip deletes it.
	if err := r.DeleteBranchAt(ctx, "feat/b", newTip); err != nil {
		t.Fatalf("DeleteBranchAt matching tip: %v", err)
	}
	if r.BranchExists(ctx, "feat/b") {
		t.Fatal("branch still exists after DeleteBranchAt")
	}
}
