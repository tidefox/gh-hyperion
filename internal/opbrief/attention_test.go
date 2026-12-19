package opbrief

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
)

func writeADR(t *testing.T, root, name, body string) {
	t.Helper()
	dir := filepath.Join(root, "docs", "adr")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func completeInboxBody(extra string) string {
	b := "Summary of work.\n\n```hyperion\nclass = \"routine\"\nacceptance = [\"works\"]\npaths = [\"internal/export\"]\ndone_when = \"go test ./internal/export\"\n"
	if extra != "" {
		b += extra + "\n"
	}
	return b + "```\n"
}

func TestBriefDesignAttentionEmptyCases(t *testing.T) {
	root := t.TempDir()
	// No docs/adr directory, complete Inbox item, Done split parent: nothing to report.
	items := []board.Item{
		{
			ID: "PVTI_inbox_ok", Kind: board.KindDraft, Status: board.Inbox, Size: "S",
			Title: "Complete inbox item", Body: completeInboxBody(""),
		},
		{
			ID: "PVTI_ready", Kind: board.KindIssue, Status: board.Ready, Size: "",
			Title: "Ready item without size", Body: "",
		},
		{
			ID: "PVTI_closed_parent", Kind: board.KindIssue, Status: board.Done,
			Title: "Closed split parent", Body: "Split into: PVTI_p1 (one), PVTI_p2 (two)\n",
		},
		{ID: "PVTI_p1", Kind: board.KindIssue, Status: board.Done, Title: "one"},
		{ID: "PVTI_p2", Kind: board.KindIssue, Status: board.Done, Title: "two"},
	}

	got, err := DesignAttention(root, items)
	if err != nil {
		t.Fatalf("DesignAttention: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("got %+v, want empty", got)
	}
}

func TestBriefDesignAttentionProposedADRs(t *testing.T) {
	root := t.TempDir()
	writeADR(t, root, "0004-board-token.md", "# 4. Board token\n\n- Status: proposed\n\n## Context\n")
	writeADR(t, root, "0005-accepted.md", "# 5. Accepted\n\n- Status: accepted\n\n## Context\n")
	writeADR(t, root, "0006-unused-proposed.md", "# 6. Unused\n\n- Status: proposed\n\n## Context\n")
	writeADR(t, root, "0007-waited-on.md", "# 7. Waited on\n\n- Status: proposed\n\n## Context\n")
	writeADR(t, root, "0008-code-example.md", "# 8. Code example\n\n- Status: accepted\n\n## Context\n\n```markdown\n- Status: proposed\n```\n")
	writeADR(t, root, "0009-file-path.md", "# 9. File path\n\n- Status: proposed\n\n## Context\n")

	items := []board.Item{
		// Open item naming ADR 0004 directly (and ADR 0005 which is accepted, and ADR 0008 whose example is fenced).
		{
			ID: "PVTI_ref4", Kind: board.KindIssue, Status: board.Ready, Repo: "acme/widgets", Number: 10, Size: "S",
			Title: "Follow ADR 0004 and ADR 0005 and ADR 0008",
			Body:  completeInboxBody(""),
		},
		// Done item referencing ADR 0006: must NOT cause ADR 0006 to appear.
		{
			ID: "PVTI_done6", Kind: board.KindIssue, Status: board.Done, Repo: "acme/widgets", Number: 11,
			Title: "Finished work for ADR 0006",
		},
		// Done item that drafted ADR 0007, with an open item depending on it without naming ADR 0007.
		{
			ID: "PVTI_adr7", Kind: board.KindIssue, Status: board.Done, Repo: "acme/widgets", Number: 12,
			Title: "Write docs/adr/0007-waited-on.md",
		},
		{
			ID: "PVTI_wait7", Kind: board.KindIssue, Status: board.Ready, Repo: "acme/widgets", Number: 13, Size: "S",
			Title: "Build feature after slice 1",
			Body:  completeInboxBody(`depends_on = ["PVTI_adr7"]`),
		},
		// Open item naming ADR 0009 only by filename in body (and cyclic depends_on to verify no infinite loop).
		{
			ID: "PVTI_path9", Kind: board.KindDraft, Status: board.Ready, Size: "S",
			Title: "Update design",
			Body:  "See 0009-file-path.md for details.\n\n" + completeInboxBody(`depends_on = ["PVTI_cycle"]`),
		},
		{
			ID: "PVTI_cycle", Kind: board.KindDraft, Status: board.Ready, Size: "S",
			Title: "Cycle mate",
			Body:  completeInboxBody(`depends_on = ["PVTI_path9"]`),
		},
	}

	got, err := DesignAttention(root, items)
	if err != nil {
		t.Fatalf("DesignAttention: %v", err)
	}
	want := []Attention{
		{
			Kind:  KindProposedADR,
			Title: "docs/adr/0004-board-token.md",
			Why:   "proposed; needed by acme/widgets#10",
		},
		{
			Kind:  KindProposedADR,
			Title: "docs/adr/0007-waited-on.md",
			Why:   "proposed; needed by acme/widgets#13",
		},
		{
			Kind:  KindProposedADR,
			Title: "docs/adr/0009-file-path.md",
			Why:   "proposed; needed by PVTI_path9, PVTI_cycle",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got:\n  %+v\nwant:\n  %+v", got, want)
	}
}

func TestBriefDesignAttentionProposedADROneLinePerADRWithCap(t *testing.T) {
	root := t.TempDir()
	writeADR(t, root, "0010-shared.md", "# 10. Shared\n\n- Status: proposed\n\n## Context\n")
	var items []board.Item
	for i := 1; i <= 6; i++ {
		items = append(items, board.Item{
			ID:     "PVTI_item" + string(rune('0'+i)),
			Kind:   board.KindIssue,
			Status: board.Ready,
			Repo:   "acme/widgets",
			Number: i,
			Title:  "Wait on ADR-10",
		})
	}
	got, err := DesignAttention(root, items)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d entries, want 1: %+v", len(got), got)
	}
	wantWhy := "proposed; needed by acme/widgets#1, acme/widgets#2, acme/widgets#3, acme/widgets#4 (+2 more)"
	if got[0].Why != wantWhy {
		t.Errorf("Why = %q, want %q", got[0].Why, wantWhy)
	}
}

func TestBriefDesignAttentionSplitParents(t *testing.T) {
	items := []board.Item{
		// Parent with all parts Done (including nested parens, comma, and clipped unclosed paren in titles).
		{
			ID: "PVTI_parent_done", Kind: board.KindIssue, Status: board.Inbox, Repo: "acme/widgets", Number: 20,
			Title: "Big export feature",
			Body: "Export everything.\n\n```hyperion\ndepends_on = [\"PVTI_p1\", \"PVTI_p2\"]\n```\n\n" +
				"Split into: PVTI_p1 (feat(csv): write rows, with (clipped...), PVTI_p2 (feat(cli): add command)\n",
		},
		{ID: "PVTI_p1", Kind: board.KindIssue, Status: board.Done, Title: "feat(csv): write rows"},
		{ID: "PVTI_p2", Kind: board.KindIssue, Status: board.Done, Title: "feat(cli): add command"},

		// Parent discovered via Split from on its parts only; both Done.
		{
			ID: "PVTI_parent_backlink", Kind: board.KindDraft, Status: board.Ready,
			Title: "Backlinked parent",
		},
		{
			ID: "PVTI_b1", Kind: board.KindDraft, Status: board.Done,
			Title: "Part one", Body: "Work.\n\nSplit from: PVTI_parent_backlink (Backlinked parent)\n",
		},
		{
			ID: "PVTI_b2", Kind: board.KindDraft, Status: board.Done,
			Title: "Part two", Body: "Work.\n\nSplit from: PVTI_parent_backlink (Backlinked parent)\n",
		},

		// Parent in Inbox with one part still in progress: must NOT show as closeable OR inbox-incomplete.
		{
			ID: "PVTI_parent_wip", Kind: board.KindDraft, Status: board.Inbox,
			Title: "Still running parent",
			Body:  "Split into: PVTI_w1 (done part), PVTI_w2 (active part)\n",
		},
		{ID: "PVTI_w1", Kind: board.KindDraft, Status: board.Done, Title: "done part"},
		{ID: "PVTI_w2", Kind: board.KindDraft, Status: board.InProgress, Title: "active part"},

		// Parent with a part missing from the board: must NOT show as closeable.
		{
			ID: "PVTI_parent_missing", Kind: board.KindDraft, Status: board.Inbox,
			Title: "Missing part parent",
			Body:  "Split into: PVTI_m1 (done), PVTI_gone (deleted)\n",
		},
		{ID: "PVTI_m1", Kind: board.KindDraft, Status: board.Done, Title: "done"},

		// Parent already Done: must NOT show.
		{
			ID: "PVTI_parent_closed", Kind: board.KindDraft, Status: board.Done,
			Title: "Already closed",
			Body:  "Split into: PVTI_p1 (one), PVTI_p2 (two)\n",
		},
	}

	got, err := DesignAttention("", items)
	if err != nil {
		t.Fatalf("DesignAttention: %v", err)
	}
	want := []Attention{
		{
			Kind:    KindSplitParent,
			Item:    "PVTI_parent_done",
			Ref:     "acme/widgets#20",
			Title:   "Big export feature",
			Why:     "all 2 split parts are Done; parent can be closed",
			Command: "hyp board move PVTI_parent_done Done",
		},
		{
			Kind:    KindSplitParent,
			Item:    "PVTI_parent_backlink",
			Title:   "Backlinked parent",
			Why:     "all 2 split parts are Done; parent can be closed",
			Command: "hyp board move PVTI_parent_backlink Done",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got:\n  %+v\nwant:\n  %+v", got, want)
	}
}

func TestBriefDesignAttentionIncompleteInbox(t *testing.T) {
	items := []board.Item{
		// Complete Inbox item: must NOT appear.
		{
			ID: "PVTI_ok", Kind: board.KindDraft, Status: board.Inbox, Size: "S",
			Title: "Complete", Body: completeInboxBody(""),
		},
		// Missing all five fields.
		{
			ID: "PVTI_bare", Kind: board.KindIssue, Status: board.Inbox, Repo: "acme/widgets", Number: 30,
			Title: "Bare idea", Body: "Just a note.",
		},
		// Missing only Size.
		{
			ID: "PVTI_nosize", Kind: board.KindDraft, Status: board.Inbox,
			Title: "No size yet", Body: completeInboxBody(""),
		},
		// Missing class and done_when.
		{
			ID: "PVTI_partial", Kind: board.KindDraft, Status: board.Inbox, Size: "M",
			Title: "Partial block",
			Body:  "```hyperion\nacceptance = [\"ok\"]\npaths = [\"cmd/\"]\n```\n",
		},
		// Malformed hyperion block.
		{
			ID: "PVTI_badblock", Kind: board.KindDraft, Status: board.Inbox, Size: "S",
			Title: "Broken block",
			Body:  "```hyperion\nunknown_key = true\n```\n",
		},
		// Non-Inbox incomplete items: must NOT appear under inbox-incomplete.
		{
			ID: "PVTI_ready_bare", Kind: board.KindDraft, Status: board.Ready,
			Title: "Bare ready item",
		},
	}

	got, err := DesignAttention("", items)
	if err != nil {
		t.Fatalf("DesignAttention: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("got %d entries, want 4: %+v", len(got), got)
	}

	wantFirstThree := []Attention{
		{
			Kind:    KindInboxIncomplete,
			Item:    "PVTI_bare",
			Ref:     "acme/widgets#30",
			Title:   "Bare idea",
			Why:     "Inbox, missing Ready contract fields: acceptance, paths, done_when, size, class",
			Missing: []string{"acceptance", "paths", "done_when", "size", "class"},
		},
		{
			Kind:    KindInboxIncomplete,
			Item:    "PVTI_nosize",
			Title:   "No size yet",
			Why:     "Inbox, missing Ready contract field: size",
			Missing: []string{"size"},
		},
		{
			Kind:    KindInboxIncomplete,
			Item:    "PVTI_partial",
			Title:   "Partial block",
			Why:     "Inbox, missing Ready contract fields: done_when, class",
			Missing: []string{"done_when", "class"},
		},
	}
	if !reflect.DeepEqual(got[:3], wantFirstThree) {
		t.Fatalf("first three =\n  %+v\nwant:\n  %+v", got[:3], wantFirstThree)
	}
	if got[3].Kind != KindInboxIncomplete || got[3].Item != "PVTI_badblock" || !strings.Contains(got[3].Why, "unreadable hyperion block") {
		t.Errorf("badblock = %+v", got[3])
	}
}
