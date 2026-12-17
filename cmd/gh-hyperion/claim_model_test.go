package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const claimModelsAdapter = claimAdapter + `
[models.claude]
small  = "claude-haiku-4-5"
medium = "claude-sonnet-5-5"
large  = "claude-opus-5-5"

[models.agy]
medium = "gemini-4-neon-medium"
large  = "gemini-4-neon-high"
`

func modelIssueNode(id, title string, number int, body string, labels ...string) string {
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
		"status": {"name": "Ready"}, "priority": {"name": "P0"}, "size": {"name": "S"}, "lane": null
	}`, id, title, body, number, number, strings.Join(nodes, ","))
}

func modelReadyBody(extraLines ...string) string {
	lines := []string{
		`class = "routine"`,
		`acceptance = ["model choice is recorded"]`,
		`paths = ["internal/export"]`,
		`done_when = "go test ./internal/export"`,
	}
	lines = append(lines, extraLines...)
	return contractBlock(lines...)
}

func TestClaimPinnedModelWinsInAllThreeForms(t *testing.T) {
	t.Run("form 1: --self uses session model over item labels and adapter classes", func(t *testing.T) {
		doc := claimItemsDoc(modelIssueNode(
			"PVTI_self01", "feat(export): Self lane", 51,
			modelReadyBody(`labels = ["model:claude-haiku-4-5"]`),
			"model:small",
		))
		e := newClaimEnv(t, claimModelsAdapter, "claim-items.json", func(s *boardtest.Server) {
			writeOps(s)
			s.Reset("Items").OnRaw("Items", 200, doc)
		})
		t.Setenv("HYPERION_MODEL", "claude-opus-5-5")
		t.Setenv("HYPERION_HARNESS", "claude-code")

		code, out, errb := hyp("claim", "-C", e.root, "--self")
		if code != 0 {
			t.Fatalf("code %d, stderr %q", code, errb)
		}
		var info lane.Info
		if err := json.Unmarshal([]byte(out), &info); err != nil {
			t.Fatalf("%v in %q", err, out)
		}
		if info.Harness != "claude" || info.Model != "claude-opus-5-5" || info.ModelClass != lanerec.ModelClassPinned || !info.Operator() {
			t.Fatalf("info = %+v, want claude / claude-opus-5-5 / pinned / operator", info)
		}
		if info.Launch.Env["HYPERION_MODEL"] != "claude-opus-5-5" {
			t.Errorf("launch env = %v", info.Launch.Env)
		}
		es, err := e.jr.Read("acme-widgets", info.Item)
		if err != nil || len(es) != 1 || es[0].Kind != lanerec.KindClaim {
			t.Fatalf("journal = %+v, err = %v", es, err)
		}
		if es[0].Fields["harness"] != "claude" || es[0].Fields["model"] != "claude-opus-5-5" || es[0].Fields["model_class"] != lanerec.ModelClassPinned {
			t.Errorf("claim fields = %+v", es[0].Fields)
		}
	})

	t.Run("form 2: foreman --model=<name> and HYPERION_MODEL win over item labels for every lane", func(t *testing.T) {
		for name, useFlag := range map[string]bool{
			"flag": true,
			"env":  false,
		} {
			t.Run(name, func(t *testing.T) {
				doc := claimItemsDoc(modelIssueNode(
					"PVTI_run01", "feat(export): Foreman pinned lane", 52,
					modelReadyBody(`labels = ["model:claude-haiku-4-5"]`),
					"model:small",
				))
				e := newClaimEnv(t, claimModelsAdapter, "claim-items.json", func(s *boardtest.Server) {
					writeOps(s)
					s.Reset("Items").OnRaw("Items", 200, doc)
				})
				args := []string{"claim", "-C", e.root}
				if useFlag {
					t.Setenv("HYPERION_MODEL", "")
					args = append(args, "--model", "claude-opus-5-5")
				} else {
					t.Setenv("HYPERION_MODEL", "claude-opus-5-5")
				}

				code, out, errb := hyp(args...)
				if code != 0 {
					t.Fatalf("code %d, stderr %q", code, errb)
				}
				var info lane.Info
				if err := json.Unmarshal([]byte(out), &info); err != nil {
					t.Fatalf("%v in %q", err, out)
				}
				if info.Harness != "claude" || info.Model != "claude-opus-5-5" || info.ModelClass != lanerec.ModelClassPinned {
					t.Fatalf("info = %+v, want claude / claude-opus-5-5 / pinned", info)
				}
				if !contains(info.Launch.Argv, "claude-opus-5-5") {
					t.Errorf("argv = %v, want claude-opus-5-5", info.Launch.Argv)
				}
				es, err := e.jr.Read("acme-widgets", info.Item)
				if err != nil || len(es) != 1 {
					t.Fatalf("journal = %+v, err = %v", es, err)
				}
				if es[0].Fields["harness"] != "claude" || es[0].Fields["model"] != "claude-opus-5-5" || es[0].Fields["model_class"] != lanerec.ModelClassPinned {
					t.Errorf("claim fields = %+v", es[0].Fields)
				}
			})
		}
	})

	t.Run("form 3a: item model:<name> label pins that item when no run model is set", func(t *testing.T) {
		for name, node := range map[string]string{
			"issue label": modelIssueNode("PVTI_lbl01", "feat(export): Issue pinned", 53, modelReadyBody(), "model:claude-opus-5-5-custom"),
			"block label": contractDraftNode("PVTI_claim0102", "feat(export): Draft pinned", "P0", "S", modelReadyBody(`labels = ["model:claude-opus-5-5-custom"]`)),
		} {
			t.Run(name, func(t *testing.T) {
				doc := claimItemsDoc(node)
				e := newClaimEnv(t, claimModelsAdapter, "claim-items.json", func(s *boardtest.Server) {
					writeOps(s)
					s.Reset("Items").OnRaw("Items", 200, doc)
				})
				t.Setenv("HYPERION_MODEL", "")

				code, out, errb := hyp("claim", "-C", e.root)
				if code != 0 {
					t.Fatalf("code %d, stderr %q", code, errb)
				}
				var info lane.Info
				if err := json.Unmarshal([]byte(out), &info); err != nil {
					t.Fatalf("%v in %q", err, out)
				}
				if info.Model != "claude-opus-5-5-custom" || info.ModelClass != lanerec.ModelClassPinned {
					t.Fatalf("info = %+v, want claude-opus-5-5-custom / pinned", info)
				}
				es, err := e.jr.Read("acme-widgets", info.Item)
				if err != nil || len(es) != 1 {
					t.Fatalf("journal = %+v, err = %v", es, err)
				}
				if es[0].Fields["model"] != "claude-opus-5-5-custom" || es[0].Fields["model_class"] != lanerec.ModelClassPinned {
					t.Errorf("claim fields = %+v", es[0].Fields)
				}
			})
		}
	})
}

func TestClaimMapsModelClassesPerHarnessWithFallback(t *testing.T) {
	agyModelsAdapter := strings.Replace(claimModelsAdapter, "[gates]", "[harness]\norder = [\"agy\"]\n\n[gates]", 1)

	cases := []struct {
		name      string
		adapter   string
		label     string
		wantHarn  string
		wantModel string
		wantClass string
	}{
		{"claude small", claimModelsAdapter, "model:small", "claude", "claude-haiku-4-5", lanerec.ModelClassSmall},
		{"claude medium", claimModelsAdapter, "model:medium", "claude", "claude-sonnet-5-5", lanerec.ModelClassMedium},
		{"claude large", claimModelsAdapter, "model:large", "claude", "claude-opus-5-5", lanerec.ModelClassLarge},
		{"agy small falls back to medium", agyModelsAdapter, "model:small", "agy", "gemini-4-neon-medium", lanerec.ModelClassMedium},
		{"agy large", agyModelsAdapter, "model:large", "agy", "gemini-4-neon-high", lanerec.ModelClassLarge},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := claimItemsDoc(modelIssueNode("PVTI_cls01", "feat(export): Class mapped", 60, modelReadyBody(), tc.label))
			e := newClaimEnv(t, tc.adapter, "claim-items.json", func(s *boardtest.Server) {
				writeOps(s)
				s.Reset("Items").OnRaw("Items", 200, doc)
			})
			t.Setenv("HYPERION_MODEL", "")

			code, out, errb := hyp("claim", "-C", e.root)
			if code != 0 {
				t.Fatalf("code %d, stderr %q", code, errb)
			}
			var info lane.Info
			if err := json.Unmarshal([]byte(out), &info); err != nil {
				t.Fatalf("%v in %q", err, out)
			}
			if info.Harness != tc.wantHarn || info.Model != tc.wantModel || info.ModelClass != tc.wantClass {
				t.Fatalf("info = %+v, want harness=%q model=%q class=%q", info, tc.wantHarn, tc.wantModel, tc.wantClass)
			}
			if !contains(info.Launch.Argv, tc.wantModel) || info.Launch.Env["HYPERION_MODEL"] != tc.wantModel {
				t.Errorf("launch = %+v, want model %q", info.Launch, tc.wantModel)
			}
			rec, err := lanerec.ReadState(e.jr, "acme-widgets", info.Item)
			if err != nil || rec.ModelClass != tc.wantClass {
				t.Errorf("state record = (%+v, %v), want class %q", rec, err, tc.wantClass)
			}
			es, err := e.jr.Read("acme-widgets", info.Item)
			if err != nil || len(es) != 1 || es[0].Kind != lanerec.KindClaim {
				t.Fatalf("journal = %+v, err = %v", es, err)
			}
			if es[0].Fields["harness"] != tc.wantHarn || es[0].Fields["model"] != tc.wantModel || es[0].Fields["model_class"] != tc.wantClass {
				t.Errorf("claim journal fields = %+v", es[0].Fields)
			}
		})
	}
}

func TestClaimRefusesUnmappedClassAndConflictingModelLabelsBeforeWriting(t *testing.T) {
	cases := []struct {
		name    string
		adapter string
		node    string
		want    string
	}{
		{
			name:    "harness maps no model classes",
			adapter: claimAdapter,
			node:    modelIssueNode("PVTI_unmap01", "feat(export): Unmapped", 61, modelReadyBody(), "model:small"),
			want:    "maps no model classes",
		},
		{
			name:    "conflicting model labels across issue and block",
			adapter: claimModelsAdapter,
			node:    modelIssueNode("PVTI_conf01", "feat(export): Conflict", 62, modelReadyBody(`labels = ["model:large"]`), "model:small"),
			want:    "conflicting model labels",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := claimItemsDoc(tc.node)
			e := newClaimEnv(t, tc.adapter, "claim-items.json", func(s *boardtest.Server) {
				writeOps(s)
				s.Reset("Items").OnRaw("Items", 200, doc)
			})
			t.Setenv("HYPERION_MODEL", "")

			code, out, errb := hyp("claim", "-C", e.root)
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

func TestLaneCloseJournalsModelClassAndActivityCountsWithoutQuotaPools(t *testing.T) {
	adapterNoCleanup := strings.Replace(claimModelsAdapter, `cleanup = "make clean"`, "", 1)
	doc := claimItemsDoc(modelIssueNode("PVTI_claim0102", "feat(export): Journaled lane", 31, modelReadyBody(), "model:small"))
	e := newClaimEnv(t, adapterNoCleanup, "claim-items.json", func(s *boardtest.Server) {
		writeOps(s)
		s.Reset("Items").OnRaw("Items", 200, doc)
	})
	t.Setenv("HYPERION_MODEL", "")

	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("claim failed: code=%d stderr=%q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("%v in %q", err, out)
	}

	// Record a full multi-turn lane run: verify pass, push 1, CI failure + wake, verify pass,
	// push 2, review wake, verify pass, push 3.
	for _, ev := range []struct {
		kind   string
		fields map[string]any
	}{
		{lanerec.KindVerifyFailed, map[string]any{"try": 1}},
		{lanerec.KindVerifyPassed, map[string]any{"try": 2}},
		{lanerec.KindPush, map[string]any{"sha": "111aaa", "pr": 7}},
		{lanerec.KindFailure, map[string]any{"failure_kind": "ci_failed", "head": "111aaa", "reason": "unit test failed"}},
		{lanerec.KindWake, map[string]any{"failure_kind": "ci_failed", "n": 1}},
		{lanerec.KindVerifyPassed, map[string]any{"try": 1}},
		{lanerec.KindPush, map[string]any{"sha": "222bbb", "pr": 7}},
		{lanerec.KindReviewWake, map[string]any{"review_id": "PRR_1", "pr": 7, "round": 1}},
		{lanerec.KindVerifyPassed, map[string]any{"try": 1}},
		{lanerec.KindPush, map[string]any{"sha": "333ccc", "pr": 7}},
	} {
		if _, err := e.jr.Append("acme-widgets", info.Item, ev.kind, ev.fields); err != nil {
			t.Fatal(err)
		}
	}

	e.s.Reset("Items").On("Items", "claim-items-running.json")
	if code, _, errb := hyp("lane", "done", "-C", e.root, info.Item); code != 0 {
		t.Fatalf("lane done failed: code=%d stderr=%q", code, errb)
	}

	es, err := e.jr.Read("acme-widgets", info.Item)
	if err != nil {
		t.Fatal(err)
	}
	claimEntry := es[0]
	if claimEntry.Kind != lanerec.KindClaim ||
		claimEntry.Fields["harness"] != "claude" ||
		claimEntry.Fields["model"] != "claude-haiku-4-5" ||
		claimEntry.Fields["model_class"] != lanerec.ModelClassSmall {
		t.Errorf("claim entry = %+v", claimEntry)
	}

	closeEntry := es[len(es)-1]
	if closeEntry.Kind != lanerec.KindClose {
		t.Fatalf("last entry kind = %q, want close", closeEntry.Kind)
	}
	if closeEntry.Fields["harness"] != "claude" ||
		closeEntry.Fields["model"] != "claude-haiku-4-5" ||
		closeEntry.Fields["model_class"] != lanerec.ModelClassSmall ||
		closeEntry.Fields["ci_attempts"] != float64(3) ||
		closeEntry.Fields["wakes"] != float64(2) ||
		closeEntry.Fields["turns"] != float64(3) {
		t.Errorf("close entry fields = %+v, want harness=claude model=claude-haiku-4-5 model_class=small ci_attempts=3 wakes=2 turns=3", closeEntry.Fields)
	}
}
