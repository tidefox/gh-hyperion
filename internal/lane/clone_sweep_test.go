package lane

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSweepRemovesOnlyAMergedClone(t *testing.T) {
	repo, merged, git := cloneFixture(t)
	ctx := context.Background()
	open := filepath.Join(filepath.Dir(merged), "open")
	tips := map[string]string{}
	for branch, path := range map[string]string{"feat/merged": merged, "feat/open": open} {
		if err := repo.AddClone(ctx, branch, path, "origin/main"); err != nil {
			t.Fatal(err)
		}
		git(path, "commit", "--quiet", "--allow-empty", "-m", "feat: "+branch)
		tips[branch] = git(path, "rev-parse", "HEAD")
	}
	res, err := repo.Sweep(ctx, SweepOptions{
		DefaultBranch: "main",
		Remote:        "none",
		LookupPRs: func(_ context.Context, branch string) ([]SweepPR, error) {
			if branch == "feat/merged" {
				return []SweepPR{{Number: 1, State: "MERGED", Head: tips[branch]}}, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(merged); !os.IsNotExist(err) {
		t.Errorf("the merged clone is still there: %+v", res.Items)
	}
	if !IsClone(open) {
		t.Errorf("the clone with no pull request was removed: %+v", res.Items)
	}
	if repo.BranchExists(ctx, "feat/merged") {
		t.Error("the merged branch was left in the main checkout")
	}
	if left, err := repo.Clones(ctx); err != nil || len(left) != 1 || left[0] != open {
		t.Errorf("borrowers = %v, %v", left, err)
	}
}
