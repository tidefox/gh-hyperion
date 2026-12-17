package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

const claimRouteAdapter = claimAdapter + `
[models]
route = true
large_min_remaining = 30

[models.claude]
small  = "claude-haiku-4-5"
medium = "claude-sonnet-5-5"
large  = "claude-opus-5-5"
`

func routeIssueNode(id, title, priority, size string, number int, body string, labels ...string) string {
	var nodes []string
	for _, l := range labels {
		nodes = append(nodes, fmt.Sprintf(`{"name": %q}`, l))
	}
	return fmt.Sprintf(`{
		"id": %q, "type": "ISSUE", "isArchived": false, "createdAt": "2026-12-02T09:00:00Z",
		"content": {
			"title": %q, "body": %q, "number": %d,
			"url": "https://github.com/acme/widgets/issues/%d",
			"repository": {"nameWithOwner": "acme/widgets"},
			"labels": {"nodes": [%s]},
			"author": {"login": "acme", "__typename": "User"}
		},
		"status": {"name": "Ready"}, "priority": {"name": %q}, "size": {"name": %q}, "lane": null
	}`, id, title, body, number, number, strings.Join(nodes, ","), priority, size)
}

func routeBody(typ, class string, paths []string, extra ...string) string {
	var quoted []string
	for _, p := range paths {
		quoted = append(quoted, fmt.Sprintf("%q", p))
	}
	lines := []string{
		fmt.Sprintf("type = %q", typ),
		fmt.Sprintf("class = %q", class),
		`acceptance = ["routing verified"]`,
		fmt.Sprintf("paths = [%s]", strings.Join(quoted, ", ")),
		`done_when = "go test ./..."`,
	}
	lines = append(lines, extra...)
	return contractBlock(lines...)
}

func addCodeownersCommit(t *testing.T, root, content string) {
	t.Helper()
	ctx := context.Background()
	ghDir := filepath.Join(root, ".github")
	if err := os.MkdirAll(ghDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ghDir, "CODEOWNERS"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", ".github/CODEOWNERS"},
		{"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-q", "-m", "chore: add CODEOWNERS"},
		{"update-ref", "refs/remotes/origin/main", "HEAD"},
	} {
		if _, err := lane.Git(ctx, root, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
}

func TestClaimModelAutoRoutesByRule(t *testing.T) {
	cases := []struct {
		name       string
		adapter    string
		flagModel  string
		size       string
		typ        string
		itemClass  string
		paths      []string
		codeowners string
		wantClass  string
		wantModel  string
		wantRouted bool
	}{
		{
			name: "model=auto XS feat -> small", adapter: claimModelsAdapter, flagModel: "auto",
			size: "XS", typ: "feat", itemClass: "routine", paths: []string{"internal/export"},
			wantClass: "small", wantModel: "claude-haiku-4-5", wantRouted: true,
		},
		{
			name: "model=auto M feat -> medium", adapter: claimModelsAdapter, flagModel: "auto",
			size: "M", typ: "feat", itemClass: "routine", paths: []string{"internal/export"},
			wantClass: "medium", wantModel: "claude-sonnet-5-5", wantRouted: true,
		},
		{
			name: "model=auto L feat -> large", adapter: claimModelsAdapter, flagModel: "auto",
			size: "L", typ: "feat", itemClass: "routine", paths: []string{"internal/export"},
			wantClass: "large", wantModel: "claude-opus-5-5", wantRouted: true,
		},
		{
			name: "model=auto M docs steps down to small", adapter: claimModelsAdapter, flagModel: "auto",
			size: "M", typ: "docs", itemClass: "routine", paths: []string{"docs/guide.md"},
			wantClass: "small", wantModel: "claude-haiku-4-5", wantRouted: true,
		},
		{
			name: "model=auto L chore steps down to medium", adapter: claimModelsAdapter, flagModel: "auto",
			size: "L", typ: "chore", itemClass: "routine", paths: []string{"scripts/clean.sh"},
			wantClass: "medium", wantModel: "claude-sonnet-5-5", wantRouted: true,
		},
		{
			name: "model=auto ADR path is at least large even for XS docs", adapter: claimModelsAdapter, flagModel: "auto",
			size: "XS", typ: "docs", itemClass: "routine", paths: []string{"docs/adr/0018-routing.md"},
			wantClass: "large", wantModel: "claude-opus-5-5", wantRouted: true,
		},
		{
			name: "model=auto architecture item is at least large", adapter: claimModelsAdapter, flagModel: "auto",
			size: "S", typ: "feat", itemClass: "architecture", paths: []string{"internal/export"},
			wantClass: "large", wantModel: "claude-opus-5-5", wantRouted: true,
		},
		{
			name: "model=auto code-owned path at origin/main is at least large", adapter: claimModelsAdapter, flagModel: "auto",
			size: "S", typ: "chore", itemClass: "routine", paths: []string{"internal/auth"},
			codeowners: "/internal/auth/ @security\n",
			wantClass:  "large", wantModel: "claude-opus-5-5", wantRouted: true,
		},
		{
			name: "[models] route = true routes with no --model flag", adapter: claimRouteAdapter, flagModel: "",
			size: "M", typ: "feat", itemClass: "routine", paths: []string{"internal/export"},
			wantClass: "medium", wantModel: "claude-sonnet-5-5", wantRouted: true,
		},
		{
			name: "named --model stays pinned even when [models] route = true", adapter: claimRouteAdapter, flagModel: "claude-haiku-4-5",
			size: "L", typ: "feat", itemClass: "architecture", paths: []string{"docs/adr/0018-routing.md"},
			wantClass: "pinned", wantModel: "claude-haiku-4-5", wantRouted: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := routeBody(tc.typ, tc.itemClass, tc.paths)
			doc := claimItemsDoc(routeIssueNode("PVTI_rt01", tc.typ+": Route test", "P0", tc.size, 70, body))
			e := newClaimEnv(t, tc.adapter, "claim-items.json", func(s *boardtest.Server) {
				writeOps(s)
				s.Reset("Items").OnRaw("Items", 200, doc)
			})
			if tc.codeowners != "" {
				addCodeownersCommit(t, e.root, tc.codeowners)
			}
			t.Setenv("HYPERION_MODEL", "")

			args := []string{"claim", "-C", e.root}
			if tc.flagModel != "" {
				args = append(args, "--model", tc.flagModel)
			}
			code, out, errb := hyp(args...)
			if code != 0 {
				t.Fatalf("code %d, stderr %q", code, errb)
			}
			var info lane.Info
			if err := json.Unmarshal([]byte(out), &info); err != nil {
				t.Fatalf("unmarshal: %v in %q", err, out)
			}
			if info.ModelClass != tc.wantClass || info.Model != tc.wantModel || info.Routed != tc.wantRouted {
				t.Fatalf("info = (class=%q model=%q routed=%v), want (%q %q %v)",
					info.ModelClass, info.Model, info.Routed, tc.wantClass, tc.wantModel, tc.wantRouted)
			}
			es, err := e.jr.Read("acme-widgets", info.Item)
			if err != nil || len(es) != 1 || es[0].Kind != lanerec.KindClaim {
				t.Fatalf("journal = %+v, err = %v", es, err)
			}
			gotRouted, _ := es[0].Fields["routed"].(bool)
			if gotRouted != tc.wantRouted {
				t.Errorf("journal claim routed = %v, want %v", gotRouted, tc.wantRouted)
			}
		})
	}
}

func TestClaimBelowQuotaThresholdRefusesLargeLetsSmallThrough(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	poolsBody, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	// claude.toml: weekly_share = 0.70, window_reserve = 0.20, per_lane = 0.07.
	// With 0 running lanes, cost = 0.07.
	// Set five_hour used = 0.72 (28% remaining):
	//   - normal window reserve: 0.72 + 0.07 = 0.79 <= 0.80 -> OPEN!
	//   - large_min_remaining = 30%: 28% remaining < 30% -> REFUSES large, LETS small through!
	weeklyReset := now.Add(84 * time.Hour)
	shortReset := now.Add(2 * time.Hour)
	fresh := now.Add(-2 * time.Minute)

	writeLowQuota := func(t *testing.T, stateRoot string) {
		t.Helper()
		writePoolsConfig(t, string(poolsBody))
		if err := quota.Write(stateRoot, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
			"five_hour": {Used: 0.72, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("routed run passes over P0 large item and claims P1 small item", func(t *testing.T) {
		setClaimClock(t, now)
		largeNode := routeIssueNode("PVTI_lg01", "feat: Big architecture change", "P0", "L", 81, routeBody("feat", "routine", []string{"internal/big"}))
		smallNode := routeIssueNode("PVTI_sm01", "fix: Small tweak", "P1", "S", 82, routeBody("fix", "routine", []string{"internal/small"}))
		doc := claimItemsDoc(largeNode, smallNode)
		e := newClaimEnv(t, claimRouteAdapter, "claim-items.json", func(s *boardtest.Server) {
			writeOps(s)
			s.Reset("Items").OnRaw("Items", 200, doc)
		})
		writeLowQuota(t, e.jr.Root)
		t.Setenv("HYPERION_MODEL", "")

		code, out, errb := hyp("claim", "-C", e.root, "--model", "auto")
		if code != 0 {
			t.Fatalf("code %d, stderr %q", code, errb)
		}
		var info lane.Info
		if err := json.Unmarshal([]byte(out), &info); err != nil {
			t.Fatalf("unmarshal: %v in %q", err, out)
		}
		if info.Item != "PVTI_sm01" || info.ModelClass != "small" || info.Model != "claude-haiku-4-5" || !info.Routed {
			t.Fatalf("info = %+v, want small item PVTI_sm01", info)
		}
		if !strings.Contains(errb, "(large quota threshold)") {
			t.Errorf("stderr = %q, want note that large item was passed over for quota threshold", errb)
		}
	})

	t.Run("routed run with only large Ready item refuses before any GitHub write", func(t *testing.T) {
		setClaimClock(t, now)
		largeNode := routeIssueNode("PVTI_lg02", "feat: Only large item", "P0", "L", 83, routeBody("feat", "routine", []string{"internal/big"}))
		doc := claimItemsDoc(largeNode)
		e := newClaimEnv(t, claimRouteAdapter, "claim-items.json", func(s *boardtest.Server) {
			writeOps(s)
			s.Reset("Items").OnRaw("Items", 200, doc)
		})
		writeLowQuota(t, e.jr.Root)
		t.Setenv("HYPERION_MODEL", "")

		code, _, errb := hyp("claim", "-C", e.root, "--model", "auto")
		if code != 1 {
			t.Fatalf("code %d, want 1; stderr %q", code, errb)
		}
		if !strings.Contains(errb, "(large quota threshold)") {
			t.Errorf("stderr = %q, want large quota threshold refusal", errb)
		}
		for _, op := range e.s.Ops() {
			if op != "Project" && op != "Items" {
				t.Errorf("unexpected write op %q before refusal", op)
			}
		}
	})

	t.Run("pinned run is not blocked by routed large quota threshold", func(t *testing.T) {
		setClaimClock(t, now)
		largeNode := routeIssueNode("PVTI_lg03", "feat: Pinned large item", "P0", "L", 84, routeBody("feat", "routine", []string{"internal/big"}))
		doc := claimItemsDoc(largeNode)
		e := newClaimEnv(t, claimRouteAdapter, "claim-items.json", func(s *boardtest.Server) {
			writeOps(s)
			s.Reset("Items").OnRaw("Items", 200, doc)
		})
		writeLowQuota(t, e.jr.Root)
		t.Setenv("HYPERION_MODEL", "")

		code, out, errb := hyp("claim", "-C", e.root, "--model", "claude-opus-5-5")
		if code != 0 {
			t.Fatalf("pinned run should pass normal window reserve: code %d, stderr %q", code, errb)
		}
		var info lane.Info
		if err := json.Unmarshal([]byte(out), &info); err != nil {
			t.Fatal(err)
		}
		if info.ModelClass != lanerec.ModelClassPinned || info.Routed {
			t.Fatalf("info = %+v, want pinned unrouted", info)
		}
	})
}
