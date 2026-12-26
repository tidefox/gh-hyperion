package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lane"
)

// A name GitHub has seen is passed over though nothing here holds it: hyp push would refuse
// the finished work on a branch whose pull request merged.
func TestClaimPassesOverABranchNameGitHubHasSeen(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	e.ctxAPI.branchPRs = map[string]string{
		"feat/add-widget-export":   `[{"number": 7, "state": "closed", "merged_at": "2026-12-01T09:00:00Z"}]`,
		"feat/add-widget-export-2": `[{"number": 8, "state": "closed", "merged_at": null}]`,
	}
	e.ctxAPI.refs.refs["refs/heads/feat/add-widget-export-3"] = strings.Repeat("a", 40)
	// A longer name on GitHub does not take the shorter one.
	e.ctxAPI.refs.refs["refs/heads/feat/add-widget-export-4-more"] = strings.Repeat("b", 40)

	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	if info.Branch != "feat/add-widget-export-4" || filepath.Base(info.Worktree) != "acme-widgets-add-widget-export-4" {
		t.Errorf("branch %q, worktree %q", info.Branch, info.Worktree)
	}
}

func TestClaimRefusesWhenGitHubCannotSayWhetherANameIsUsed(t *testing.T) {
	for name, failOn := range map[string]string{
		"pull requests": "GET /repos/acme/widgets/pulls",
		"branches":      "GET /repos/acme/widgets/git/ref/heads/",
	} {
		t.Run(name, func(t *testing.T) {
			e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
			e.ctxAPI.failOn = failOn
			code, _, errb := hyp("claim", "-C", e.root)
			if code != 1 || !strings.Contains(errb, "cannot ask GitHub") || !strings.Contains(errb, "injected failure") {
				t.Fatalf("code %d, stderr %q", code, errb)
			}
			if w := e.writes(); len(w) > 0 {
				t.Errorf("a refused claim wrote to the board: %v", w)
			}
			if names := e.ctxAPI.refs.names(); len(names) > 0 {
				t.Errorf("a refused claim left references: %v", names)
			}
			if ents, _ := os.ReadDir(e.wd); len(ents) != 1 {
				t.Errorf("a refused claim made files: %v", ents)
			}
		})
	}
}
