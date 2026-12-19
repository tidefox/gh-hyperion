package main

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/tidefox/gh-hyperion/internal/commitmsg"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func TestPushSquashTitleFallsBackToSingleCommitWhenItemTitleLong(t *testing.T) {
	laneDir, _, api := setup(t)
	// setup creates one commit on feat/x: "feat: add a widget"
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	rec := lanerec.Info{
		Project:  "acme-widgets",
		Item:     "PVTI_long_single",
		Title:    "feat(widgets): add a widget with a very long issue title that exceeds seventy two characters easily",
		Lane:     "1",
		Branch:   "feat/x",
		Worktree: laneDir,
		Root:     prePRProject(t, ""),
	}
	if err := lanerec.Save(mustJournal(t), rec); err != nil {
		t.Fatal(err)
	}
	passLaneHead(t, laneDir)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	got, _ := api.created["title"].(string)
	if got != "feat: add a widget" {
		t.Fatalf("title = %q, want %q", got, "feat: add a widget")
	}
	if err := validPRTitle(got); err != nil {
		t.Fatalf("title %q is not valid: %v", got, err)
	}
}

func TestPushSquashTitleFallsBackToSingleCommitWhenItemTitleNotConventional(t *testing.T) {
	laneDir, _, api := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	rec := lanerec.Info{
		Project:  "acme-widgets",
		Item:     "PVTI_plain_single",
		Title:    "Add a widget.",
		Lane:     "1",
		Branch:   "feat/x",
		Worktree: laneDir,
		Root:     prePRProject(t, ""),
	}
	if err := lanerec.Save(mustJournal(t), rec); err != nil {
		t.Fatal(err)
	}
	passLaneHead(t, laneDir)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if got := api.created["title"]; got != "feat: add a widget" {
		t.Fatalf("title = %q, want %q", got, "feat: add a widget")
	}
}

func TestPushSquashTitleNormalizesLongItemTitleWithMultipleCommits(t *testing.T) {
	laneDir, _, api := setup(t)
	gitIn(t, laneDir, "commit", "-q", "--allow-empty", "-m", "test: add widget tests")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	rec := lanerec.Info{
		Project:  "acme-widgets",
		Item:     "PVTI_long_multi",
		Title:    "feat(widgets): export every widget with full metadata and custom formatting options",
		Lane:     "1",
		Branch:   "feat/x",
		Worktree: laneDir,
		Root:     prePRProject(t, ""),
	}
	if err := lanerec.Save(mustJournal(t), rec); err != nil {
		t.Fatal(err)
	}
	passLaneHead(t, laneDir)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	got, _ := api.created["title"].(string)
	if err := validPRTitle(got); err != nil {
		t.Fatalf("title %q is not valid: %v", got, err)
	}
	if !strings.HasPrefix(got, "feat(widgets): export every widget") {
		t.Fatalf("title = %q, want normalized prefix from item title", got)
	}
	if n := utf8.RuneCountInString(got); n > commitmsg.MaxSubject {
		t.Fatalf("title length = %d, want <= %d: %q", n, commitmsg.MaxSubject, got)
	}
}

func TestPushSquashTitleNormalizesPlainItemTitleWithMultipleCommits(t *testing.T) {
	laneDir, _, api := setup(t)
	gitIn(t, laneDir, "commit", "-q", "--allow-empty", "-m", "test: add regression test")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	rec := lanerec.Info{
		Project:  "acme-widgets",
		Item:     "PVTI_plain_multi",
		Title:    "Export widgets as CSV.",
		Lane:     "1",
		Branch:   "feat/x",
		Worktree: laneDir,
		Root:     prePRProject(t, ""),
	}
	if err := lanerec.Save(mustJournal(t), rec); err != nil {
		t.Fatal(err)
	}
	passLaneHead(t, laneDir)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if got := api.created["title"]; got != "feat: Export widgets as CSV" {
		t.Fatalf("title = %q, want %q", got, "feat: Export widgets as CSV")
	}
}

func TestPushSquashTitleOutsideLaneNormalizesNonConventionalHead(t *testing.T) {
	dir, _, api := setup(t)
	gitIn(t, dir, "commit", "-q", "--amend", "--allow-empty", "-m", "Add widget support.")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", dir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if got := api.created["title"]; got != "feat: Add widget support" {
		t.Fatalf("title = %q, want %q", got, "feat: Add widget support")
	}
}

func TestPushRefusesInvalidExplicitTitleBeforeMintingToken(t *testing.T) {
	for name, bad := range map[string]string{
		"not conventional": "Export widgets as CSV",
		"too long":         "feat(widgets): " + strings.Repeat("a", 65),
		"trailing period":  "feat: export widgets.",
		"emoji":            "feat: export widgets \U0001F680",
		"multiline":        "feat: export widgets\nsecond line",
		"whitespace only":  "   ",
	} {
		t.Run(name, func(t *testing.T) {
			dir, _, api := setup(t)
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			var out, errb bytes.Buffer
			code := run([]string{"push", "-C", dir, "--title", bad}, &out, &errb)
			if code != 1 {
				t.Fatalf("code = %d, want 1\nout: %s\nerr: %s", code, &out, &errb)
			}
			if !strings.Contains(errb.String(), "--title") {
				t.Fatalf("stderr = %q, want mention of --title", errb.String())
			}
			if len(api.perms) != 0 {
				t.Fatalf("minted %d tokens on invalid --title, want 0", len(api.perms))
			}
		})
	}
}

func TestFormatPRTitleAlwaysProducesValidSubject(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		branch string
		want   string
	}{
		{
			name:   "plain title uses branch type",
			raw:    "Handle missing widgets.",
			branch: "fix/missing-widgets",
			want:   "fix: Handle missing widgets",
		},
		{
			name:   "unknown branch prefix defaults to feat",
			raw:    "Handle missing widgets",
			branch: "wip/missing-widgets",
			want:   "feat: Handle missing widgets",
		},
		{
			name:   "uppercase conventional type is lowercased",
			raw:    "FIX(Board): handle empty column.",
			branch: "fix/board",
			want:   "fix(board): handle empty column",
		},
		{
			name:   "strips unicode emoji and shortcodes",
			raw:    "feat: ship :rocket: widgets \U0001F680",
			branch: "feat/ship",
			want:   "feat: ship widgets",
		},
		{
			name:   "truncates at word boundary under 72 runes",
			raw:    "feat(push): make pull requests safe for every merge method and keep trailers on squash",
			branch: "feat/push",
			want:   "feat(push): make pull requests safe for every merge method and keep",
		},
		{
			name:   "hard truncates single unbroken token to 72 runes",
			raw:    "feat: " + strings.Repeat("x", 80),
			branch: "feat/x",
			want:   "feat: " + strings.Repeat("x", 66),
		},
		{
			name:   "drops oversized scope to keep summary",
			raw:    "feat(" + strings.Repeat("a", 70) + "): export widgets",
			branch: "feat/export",
			want:   "feat: export widgets",
		},
		{
			name:   "emoji-only title falls back to branch slug",
			raw:    "\U0001F680 :sparkles:",
			branch: "docs/update-guide",
			want:   "docs: update guide",
		},
		{
			name:   "multibyte runes count as runes not bytes",
			raw:    "feat: " + strings.Repeat("é", 70),
			branch: "feat/utf8",
			want:   "feat: " + strings.Repeat("é", 66),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatPRTitle(tc.raw, tc.branch)
			if err := validPRTitle(got); err != nil {
				t.Fatalf("formatPRTitle(%q, %q) = %q, invalid: %v", tc.raw, tc.branch, got, err)
			}
			if utf8.RuneCountInString(got) > commitmsg.MaxSubject {
				t.Fatalf("len(%q) = %d > %d", got, utf8.RuneCountInString(got), commitmsg.MaxSubject)
			}
			if tc.want != "" && got != tc.want {
				t.Fatalf("formatPRTitle(%q, %q) = %q, want %q", tc.raw, tc.branch, got, tc.want)
			}
		})
	}
}
