package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

func effortEnv(t *testing.T, adapter string) *claimEnv {
	t.Helper()
	doc := claimItemsDoc(modelIssueNode("PVTI_eff01", "feat(export): Effort lane", 71, modelReadyBody()))
	return newClaimEnv(t, adapter, "claim-items.json", func(s *boardtest.Server) {
		writeOps(s)
		s.Reset("Items").OnRaw("Items", 200, doc)
	})
}

func TestClaimEffortReachesLaunchAndRecord(t *testing.T) {
	for name, viaFlag := range map[string]bool{"flag": true, "env": false} {
		t.Run(name, func(t *testing.T) {
			e := effortEnv(t, claimAdapter)
			t.Setenv("HYPERION_MODEL", "claude-sonnet-5-5")
			args := []string{"claim", "-C", e.root}
			if viaFlag {
				t.Setenv("HYPERION_EFFORT", "")
				args = append(args, "--effort", "high")
			} else {
				t.Setenv("HYPERION_EFFORT", "high")
			}
			code, out, errb := hyp(args...)
			if code != 0 {
				t.Fatalf("code %d, stderr %q", code, errb)
			}
			var info lane.Info
			if err := json.Unmarshal([]byte(out), &info); err != nil {
				t.Fatalf("%v in %q", err, out)
			}
			argv := info.Launch.Argv
			if info.Effort != "high" || len(argv) < 3 || argv[len(argv)-3] != "--effort" || argv[len(argv)-2] != "high" || argv[len(argv)-1] != lane.Prompt {
				t.Errorf("effort = %q, argv = %v, want --effort high before the prompt", info.Effort, argv)
			}
			es, err := e.jr.Read("acme-widgets", info.Item)
			if err != nil || len(es) != 1 || es[0].Fields["effort"] != "high" {
				t.Errorf("journal = %+v, err = %v", es, err)
			}
			if rec, err := lane.FindRecord(info.Worktree); err != nil || rec.Effort != "high" {
				t.Errorf("record = %+v, err = %v", rec, err)
			}
		})
	}
}

func TestClaimWithoutEffortAddsNoFlag(t *testing.T) {
	e := effortEnv(t, claimAdapter)
	t.Setenv("HYPERION_MODEL", "claude-sonnet-5-5")
	t.Setenv("HYPERION_EFFORT", "")
	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 || strings.Contains(out, "--effort") {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
}

func TestClaimRefusesBadEffortBeforeWriting(t *testing.T) {
	agyAdapter := claimAdapter + "\n[harness]\norder = [\"agy\"]\n"
	cases := []struct {
		name, adapter, effort, want string
		extra                       []string
	}{
		{"unknown level", claimAdapter, "turbo", `unknown effort "turbo"`, nil},
		{"agy lane", agyAdapter, "high", "only a lane whose harness takes an effort level", nil},
		{"operator lane", claimAdapter, "high", "does not apply to --self", []string{"--self", "--harness", "claude-code"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := effortEnv(t, tc.adapter)
			t.Setenv("HYPERION_MODEL", "claude-sonnet-5-5")
			t.Setenv("HYPERION_EFFORT", "")
			args := append([]string{"claim", "-C", e.root, "--effort", tc.effort}, tc.extra...)
			code, out, errb := hyp(args...)
			if code != 1 || out != "" || !strings.Contains(errb, tc.want) {
				t.Fatalf("code=%d out=%q err=%q, want substring %q", code, out, errb, tc.want)
			}
			if w := e.writes(); len(w) > 0 {
				t.Errorf("refused claim wrote to GitHub: %v", w)
			}
			if ents, _ := os.ReadDir(e.wd); len(ents) != 1 {
				t.Errorf("refused claim created files: %v", ents)
			}
		})
	}
}
