package planner

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/agentctx"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

func TestValidateProposedModelClass(t *testing.T) {
	tree := Tree{
		"internal":                 true,
		"internal/export":          true,
		"internal/export/csv.go":   false,
		"internal/auth":            true,
		"internal/auth/token.go":   false,
		"docs":                     true,
		"docs/guide.md":            false,
		"docs/adr":                 true,
		"docs/adr/0018-routing.md": false,
		"scripts":                  true,
		"scripts/clean.sh":         false,
	}
	co := agentctx.ParseCodeowners([]byte("/internal/auth/ @security\n"))

	makeInput := func(body, size string) Input {
		return Input{
			Items: []board.Item{
				{ID: "A", Kind: board.KindIssue, Status: board.Inbox, Title: "Item A", Body: body, Size: size},
			},
			Sizes:      []string{"XS", "S", "M", "L", "XL"},
			Tree:       tree,
			Codeowners: co,
		}
	}
	makeProposal := func(size, typ string, paths []string, modelClass string) Proposal {
		return Proposal{
			Order: []string{"A"},
			Items: []ItemShape{{
				ID:         "A",
				Size:       size,
				Type:       typ,
				Paths:      paths,
				DoneWhen:   "go test ./...",
				ModelClass: modelClass,
			}},
		}
	}

	cases := []struct {
		name      string
		body      string
		boardSize string
		prop      Proposal
		wantClass string
		wantErr   string
	}{
		{
			name:      "empty model_class leaves routing to rule",
			prop:      makeProposal("M", "feat", []string{"internal/export"}, ""),
			wantClass: "",
		},
		{
			name:      "valid small proposal for S feat",
			prop:      makeProposal("S", "feat", []string{"internal/export"}, "small"),
			wantClass: "small",
		},
		{
			name:      "raising S feat to medium is allowed",
			prop:      makeProposal("S", "feat", []string{"internal/export"}, "medium"),
			wantClass: "medium",
		},
		{
			name:    "lowering M feat to small breaks rule and is refused",
			prop:    makeProposal("M", "feat", []string{"internal/export"}, "small"),
			wantErr: "breaks routing rule",
		},
		{
			name:      "L docs proposing one class down (medium) is allowed",
			prop:      makeProposal("L", "docs", []string{"docs/guide.md"}, "medium"),
			wantClass: "medium",
		},
		{
			name:    "L docs proposing two classes down (small) is refused",
			prop:    makeProposal("L", "docs", []string{"docs/guide.md"}, "small"),
			wantErr: "breaks routing rule",
		},
		{
			name:    "ADR path proposing medium is refused even for XS docs",
			prop:    makeProposal("XS", "docs", []string{"docs/adr/0018-routing.md"}, "medium"),
			wantErr: "breaks routing rule",
		},
		{
			name:      "ADR path proposing large is accepted",
			prop:      makeProposal("XS", "docs", []string{"docs/adr/0018-routing.md"}, "large"),
			wantClass: "large",
		},
		{
			name:    "code-owned path proposing medium is refused",
			prop:    makeProposal("S", "chore", []string{"internal/auth"}, "medium"),
			wantErr: "breaks routing rule",
		},
		{
			name:    "architecture item in existing block proposing medium is refused",
			body:    "```hyperion\nclass = \"architecture\"\n```\n",
			prop:    makeProposal("XS", "feat", []string{"internal/export"}, "medium"),
			wantErr: "breaks routing rule",
		},
		{
			name:      "architecture item proposing large is accepted",
			body:      "```hyperion\nclass = \"architecture\"\n```\n",
			prop:      makeProposal("XS", "feat", []string{"internal/export"}, "large"),
			wantClass: "large",
		},
		{
			name:    "invalid model_class value is refused",
			prop:    makeProposal("S", "feat", []string{"internal/export"}, "pinned"),
			wantErr: "unknown model class",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := Validate(makeInput(tc.body, tc.boardSize), tc.prop)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(plan.Shapes) != 1 || plan.Shapes[0].Spec.ModelClass != tc.wantClass {
				t.Fatalf("shapes = %+v, want model_class=%q", plan.Shapes, tc.wantClass)
			}
			merged := Merge(lane.Spec{}, plan.Shapes[0])
			if merged.ModelClass != tc.wantClass {
				t.Fatalf("Merge ModelClass = %q, want %q", merged.ModelClass, tc.wantClass)
			}
		})
	}
}
