package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// In a lane worktree, hyp push with no --title opens the pull request with the item's title
// from the authoritative lane record, not the subject of HEAD (which may be a docs or gofmt
// follow-up commit).
func TestPushTitleInLaneUsesItemTitle(t *testing.T) {
	laneDir, _, api := setup(t)
	gitIn(t, laneDir, "commit", "-q", "--allow-empty", "-m", "style: gofmt")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	rec := lanerec.Info{
		Project:  "acme-widgets",
		Item:     "PVTI_title",
		Title:    "feat(widgets): export widgets as CSV",
		Lane:     "1",
		Ref:      "acme/widgets#42",
		Worktree: laneDir,
		Root:     prePRProject(t, ""),
	}
	if err := lanerec.Save(mustJournal(t), rec); err != nil {
		t.Fatal(err)
	}
	passLaneHead(t, laneDir)
	// Editing the worktree's copy of lane.json must not override the state record's title.
	os.WriteFile(lanerec.RecordPath(laneDir), []byte(`{"project":"acme-widgets","item":"PVTI_title","title":"spoofed title","worktree":"`+laneDir+`"}`), 0o644)

	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if got, want := api.created["title"], rec.Title; got != want {
		t.Fatalf("title = %q, want %q", got, want)
	}
}

// When a lane record carries no title, hyp push falls back to the subject of HEAD rather
// than sending an empty title to GitHub.
func TestPushTitleInLaneBlankFallsBackToHeadSubject(t *testing.T) {
	laneDir, _, api := setup(t)
	gitIn(t, laneDir, "commit", "-q", "--allow-empty", "-m", "docs: update README")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	rec := lanerec.Info{
		Project:  "acme-widgets",
		Item:     "PVTI_blank",
		Title:    "   ",
		Lane:     "1",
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
	if got, want := api.created["title"], "docs: update README"; got != want {
		t.Fatalf("title = %q, want %q", got, want)
	}
}

// Outside a lane, hyp push with no --title keeps the subject of HEAD.
func TestPushTitleOutsideLaneUsesHeadSubject(t *testing.T) {
	dir, _, api := setup(t)
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "docs: note the flag")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", dir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if got, want := api.created["title"], "docs: note the flag"; got != want {
		t.Fatalf("title = %q, want %q", got, want)
	}
}

// An explicit --title wins both inside a lane worktree and outside one.
func TestPushTitleExplicitFlagWins(t *testing.T) {
	for _, inLane := range []bool{true, false} {
		name := "outside lane"
		if inLane {
			name = "in lane"
		}
		t.Run(name, func(t *testing.T) {
			dir, _, api := setup(t)
			gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "style: gofmt")
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			if inLane {
				rec := lanerec.Info{
					Project:  "acme-widgets",
					Item:     "PVTI_explicit",
					Title:    "feat(widgets): export widgets as CSV",
					Lane:     "1",
					Worktree: dir,
					Root:     prePRProject(t, ""),
				}
				if err := lanerec.Save(mustJournal(t), rec); err != nil {
					t.Fatal(err)
				}
				passLaneHead(t, dir)
			}
			const explicit = "fix(widgets): explicit PR title"
			var out, errb bytes.Buffer
			if code := run([]string{"push", "-C", dir, "--title", explicit}, &out, &errb); code != 0 {
				t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
			}
			if got := api.created["title"]; got != explicit {
				t.Fatalf("title = %q, want %q", got, explicit)
			}
		})
	}
}

// In a lane, commands.scan sees the item's title that will be sent to GitHub.
func TestPushTitleInLaneIsScanned(t *testing.T) {
	laneDir, _, api := setup(t)
	gitIn(t, laneDir, "commit", "-q", "--allow-empty", "-m", "style: gofmt")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(scanAdapterFile(`if [ "$HYPERION_SCAN_KIND" = pr_title ]; then cat > title.txt; fi`)), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := lanerec.Info{
		Project:  "acme-widgets",
		Item:     "PVTI_scan",
		Title:    "feat(widgets): export widgets as CSV",
		Lane:     "1",
		Worktree: laneDir,
		Root:     root,
	}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	passHead(t, jr, rec.Project, rec.Item, laneDir)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	if got := readFile(t, filepath.Join(root, "title.txt")); got != rec.Title {
		t.Fatalf("scan saw title %q, want %q", got, rec.Title)
	}
	if got := api.created["title"]; got != rec.Title {
		t.Fatalf("created title = %q, want %q", got, rec.Title)
	}
}
