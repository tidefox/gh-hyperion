package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

func contractDraftNode(id, title, priority, size, body string) string {
	sizeJSON := "null"
	if size != "" {
		sizeJSON = fmt.Sprintf(`{"name": %q}`, size)
	}
	return fmt.Sprintf(`{
		"id": %q, "type": "DRAFT_ISSUE", "isArchived": false, "createdAt": "2026-12-01T09:00:00Z",
		"content": {"contentId": "DI_%s", "title": %q, "body": %q, "author": {"login": "acme", "__typename": "User"}},
		"status": {"name": "Ready"}, "priority": {"name": %q}, "size": %s, "lane": null
	}`, id, id, title, body, priority, sizeJSON)
}

func contractBlock(lines ...string) string {
	return "Work summary.\n\n```hyperion\n" + strings.Join(lines, "\n") + "\n```\n"
}

func TestClaimRefusesMissingReadyContractFieldsBeforeWriting(t *testing.T) {
	cases := map[string]struct {
		body string
		size string
		want string
	}{
		"missing acceptance": {
			body: contractBlock(`class = "routine"`, `paths = ["internal/export"]`, `done_when = "go test ./internal/export"`),
			size: "S",
			want: "Ready contract missing: acceptance",
		},
		"missing paths": {
			body: contractBlock(`class = "routine"`, `acceptance = ["writes CSV"]`, `done_when = "go test ./internal/export"`),
			size: "S",
			want: "Ready contract missing: paths",
		},
		"missing done_when": {
			body: contractBlock(`class = "routine"`, `acceptance = ["writes CSV"]`, `paths = ["internal/export"]`),
			size: "S",
			want: "Ready contract missing: done_when",
		},
		"missing size": {
			body: contractBlock(`class = "routine"`, `acceptance = ["writes CSV"]`, `paths = ["internal/export"]`, `done_when = "go test ./internal/export"`),
			size: "",
			want: "Ready contract missing: size",
		},
		"missing class": {
			body: contractBlock(`acceptance = ["writes CSV"]`, `paths = ["internal/export"]`, `done_when = "go test ./internal/export"`),
			size: "S",
			want: "Ready contract missing: class",
		},
		"missing all fields": {
			body: "Plain draft without block.",
			size: "",
			want: "Ready contract missing: acceptance, paths, done_when, size, class",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			doc := claimItemsDoc(contractDraftNode("PVTI_bad0001", "feat(export): Incomplete item", "P0", tc.size, tc.body))
			for mode, extra := range map[string][]string{
				"bare":     nil,
				"named":    {"PVTI_bad0001"},
				"attended": {"--attended", "PVTI_bad0001"},
			} {
				t.Run(mode, func(t *testing.T) {
					e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
						writeOps(s)
						s.Reset("Items").OnRaw("Items", 200, doc)
					})
					args := append([]string{"claim", "-C", e.root}, extra...)
					code, _, errb := hyp(args...)
					if code != 1 || !strings.Contains(errb, tc.want) {
						t.Fatalf("code %d, stderr %q, want %q", code, errb, tc.want)
					}
					if w := e.writes(); len(w) > 0 {
						t.Errorf("refused claim wrote to GitHub: %v", w)
					}
					if ents, _ := os.ReadDir(e.wd); len(ents) != 1 {
						t.Errorf("refused claim created files: %v", ents)
					}
				})
			}
		})
	}
}

func TestClaimPassesOverIncompleteItemAndClaimsCompleteItem(t *testing.T) {
	for _, class := range []string{lane.ClassRoutine, lane.ClassArchitecture} {
		t.Run("class="+class, func(t *testing.T) {
			incomplete := contractDraftNode(
				"PVTI_skip0001", "feat(a): Missing class", "P0", "S",
				contractBlock(`acceptance = ["works"]`, `paths = ["internal/a"]`, `done_when = "go test ./internal/a"`),
			)
			complete := contractDraftNode(
				"PVTI_claim0102", "feat(export): Add widget export", "P1", "S",
				contractBlock(
					`class = "`+class+`"`,
					`acceptance = ["export writes CSV"]`,
					`paths = ["internal/export"]`,
					`done_when = "go test ./internal/export"`,
				),
			)
			doc := claimItemsDoc(incomplete, complete)
			e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
				writeOps(s)
				s.Reset("Items").OnRaw("Items", 200, doc)
			})
			code, out, errb := hyp("claim", "-C", e.root)
			if code != 0 {
				t.Fatalf("code %d, stderr %q", code, errb)
			}
			var info lane.Info
			if err := json.Unmarshal([]byte(out), &info); err != nil {
				t.Fatalf("%v in %q", err, out)
			}
			if info.Item != "PVTI_claim0102" {
				t.Errorf("claimed %s, want PVTI_claim0102", info.Item)
			}
			if !strings.Contains(errb, "PVTI_skip0001") || !strings.Contains(errb, "Ready contract missing: class") {
				t.Errorf("stderr did not report skipped item and missing field: %q", errb)
			}
		})
	}
}

func TestBoardApplyPromoteEnforcesReadyContract(t *testing.T) {
	cases := map[string]struct {
		size string
		body string
		want string
	}{
		"missing acceptance": {
			size: "S",
			body: contractBlock(`class = "routine"`, `paths = ["internal/export"]`, `done_when = "go test ./internal/export"`),
			want: "Ready contract missing: acceptance",
		},
		"missing paths": {
			size: "S",
			body: contractBlock(`class = "routine"`, `acceptance = ["writes CSV"]`, `done_when = "go test ./internal/export"`),
			want: "Ready contract missing: paths",
		},
		"missing done_when": {
			size: "S",
			body: contractBlock(`class = "routine"`, `acceptance = ["writes CSV"]`, `paths = ["internal/export"]`),
			want: "Ready contract missing: done_when",
		},
		"missing size": {
			size: "",
			body: contractBlock(`class = "routine"`, `acceptance = ["writes CSV"]`, `paths = ["internal/export"]`, `done_when = "go test ./internal/export"`),
			want: "Ready contract missing: size",
		},
		"missing class": {
			size: "S",
			body: contractBlock(`acceptance = ["writes CSV"]`, `paths = ["internal/export"]`, `done_when = "go test ./internal/export"`),
			want: "Ready contract missing: class",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s, sub, _ := shapeEnv(t)
			add := map[string]any{"op": "add", "key": "x", "title": "Add widget export slice", "body": tc.body}
			if tc.size != "" {
				add["size"] = tc.size
			}
			raw, err := json.Marshal(map[string]any{
				"changes": []any{
					add,
					map[string]any{"op": "promote", "item": "x", "said": "promote this slice"},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			code, _, errb := hyp("board", "apply", "--yes", "-C", sub, writeText(t, string(raw)))
			if code != 1 || !strings.Contains(errb, tc.want) || !strings.Contains(errb, "nothing was written") {
				t.Fatalf("code %d, err %q, want %q", code, errb, tc.want)
			}
			if w := writes(s); len(w) != 0 {
				t.Errorf("refused apply wrote to GitHub: %v", w)
			}
		})
	}

	t.Run("complete contract promotes cleanly", func(t *testing.T) {
		s, sub, _ := shapeEnv(t)
		fullBody := contractBlock(
			`class = "routine"`,
			`acceptance = ["export writes one row per widget"]`,
			`paths = ["internal/export"]`,
			`done_when = "go test ./internal/export"`,
		)
		raw, err := json.Marshal(map[string]any{
			"changes": []any{
				map[string]any{"op": "edit", "item": "PVTI_shapeA", "size": "S", "body": fullBody},
				map[string]any{"op": "promote", "item": "PVTI_shapeA", "said": "ready for a lane"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		code, out, errb := hyp("board", "apply", "--yes", "-C", sub, writeText(t, string(raw)))
		if code != 0 || errb != "" || !strings.Contains(out, "applied:") {
			t.Fatalf("code %d, out %q, err %q", code, out, errb)
		}
		if w := writes(s); len(w) == 0 {
			t.Error("expected board writes on accepted promote")
		}
	})
}
