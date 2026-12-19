package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/opbrief"
)

func TestBriefMeStuckDesignAttention(t *testing.T) {
	t.Run("all three cases appear in text, json and markdown, one line per item", func(t *testing.T) {
		e := newNextEnv(t)
		adrDir := filepath.Join(e.root, "docs", "adr")
		if err := os.MkdirAll(adrDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(adrDir, "0004-board-token.md"), []byte("# 4. Board token\n\n- Status: proposed\n\n## Context\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(adrDir, "0005-accepted.md"), []byte("# 5. Accepted\n\n- Status: accepted\n\n## Context\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		readyWaitingOnADR := boardIssue("PVTI_adr_user", "Ready", "feat: follow ADR 0004", "", "P1", "", 10)
		splitParent := boardIssue("PVTI_parent", "Inbox", "feat: split feature", "", "P1", "", 11)
		splitParent["content"].(map[string]any)["body"] = "Parent work.\n\nSplit into: PVTI_part1 (part one), PVTI_part2 (part two)\n"
		part1 := boardIssue("PVTI_part1", "Done", "part one", "", "P1", "", 12)
		part2 := boardIssue("PVTI_part2", "Done", "part two", "", "P1", "", 13)
		incomplete := inboxIssue("PVTI_incomp", "chore: needs shaping", "P2", "2026-12-12T09:00:00Z", 14)
		incomplete["content"].(map[string]any)["body"] = "```hyperion\nclass = \"routine\"\npaths = [\"cmd/\"]\n```\n"

		e.setItems(readyWaitingOnADR, splitParent, part1, part2, incomplete)

		// JSON output
		_, b := e.brief("--json", "--peek")
		if len(b.Attention) != 3 {
			t.Fatalf("attention = %+v, want 3 items", b.Attention)
		}
		if b.Attention[0].Kind != opbrief.KindProposedADR || b.Attention[0].Title != "docs/adr/0004-board-token.md" ||
			!strings.Contains(b.Attention[0].Why, "acme/widgets#10") {
			t.Errorf("attention[0] = %+v", b.Attention[0])
		}
		if b.Attention[1].Kind != opbrief.KindSplitParent || b.Attention[1].Item != "PVTI_parent" ||
			b.Attention[1].Command != "hyp board move PVTI_parent Done" {
			t.Errorf("attention[1] = %+v", b.Attention[1])
		}
		wantMissing := []string{"acceptance", "done_when", "size"}
		if b.Attention[2].Kind != opbrief.KindInboxIncomplete || b.Attention[2].Item != "PVTI_incomp" ||
			!reflect.DeepEqual(b.Attention[2].Missing, wantMissing) {
			t.Errorf("attention[2] = %+v, want missing %v", b.Attention[2], wantMissing)
		}

		// Plain text output: one bullet line per item under Needs you.
		text, _ := e.brief("--peek")
		wantText := []string{
			"  - proposed-adr: docs/adr/0004-board-token.md (proposed; needed by acme/widgets#10)\n",
			"  - split-parent: acme/widgets#11 feat: split feature (all 2 split parts are Done; parent can be closed) hyp board move PVTI_parent Done\n",
			"  - inbox-incomplete: acme/widgets#14 chore: needs shaping (Inbox, missing Ready contract fields: acceptance, done_when, size)\n",
		}
		for _, want := range wantText {
			if !strings.Contains(text, want) {
				t.Errorf("text brief lacks %q:\n%s", want, text)
			}
		}

		// Markdown output: one bullet line per item under ## Needs you.
		md, _ := e.brief("--markdown", "--peek")
		wantMD := []string{
			"- proposed-adr: docs/adr/0004-board-token.md (proposed; needed by acme/widgets#10)\n",
			"- split-parent: acme/widgets#11 feat: split feature (all 2 split parts are Done; parent can be closed) `hyp board move PVTI_parent Done`\n",
			"- inbox-incomplete: acme/widgets#14 chore: needs shaping (Inbox, missing Ready contract fields: acceptance, done_when, size)\n",
		}
		for _, want := range wantMD {
			if !strings.Contains(md, want) {
				t.Errorf("markdown brief lacks %q:\n%s", want, md)
			}
		}
	})

	t.Run("empty cases print nothing", func(t *testing.T) {
		e := newNextEnv(t)
		complete := inboxIssue("PVTI_ok", "feat: ready to promote", "P1", "2026-12-12T09:00:00Z", 20)
		complete["content"].(map[string]any)["body"] = "```hyperion\nclass = \"routine\"\nacceptance = [\"ok\"]\npaths = [\"cmd/\"]\ndone_when = \"go test ./...\"\n```\n"
		complete["size"] = map[string]any{"name": "S"}
		e.setItems(complete)

		_, b := e.brief("--json", "--peek")
		if len(b.Attention) != 0 {
			t.Fatalf("attention = %+v, want empty", b.Attention)
		}
		for _, out := range []string{func() string { s, _ := e.brief("--peek"); return s }(), func() string { s, _ := e.brief("--markdown", "--peek"); return s }()} {
			for _, unwanted := range []string{"proposed-adr", "split-parent", "inbox-incomplete"} {
				if strings.Contains(out, unwanted) {
					t.Errorf("output contains %q when empty:\n%s", unwanted, out)
				}
			}
		}
	})
}
