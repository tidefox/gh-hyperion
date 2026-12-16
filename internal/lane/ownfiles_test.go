package lane

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// The list in files.go must be what `hyp claim` writes: this writes a lane's files the way
// claim does and reads back what is on disk.
func TestOwnFilesAreWhatClaimWrites(t *testing.T) {
	f := newSweepFixture(t)
	// A project hook that git runs, one it does not, and a sample.
	hooks := filepath.Join(f.repo.Dir, ".git", "hooks")
	for _, n := range []string{"pre-commit", "helper.sh", "pre-push.sample"} {
		if err := os.WriteFile(filepath.Join(hooks, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	in, _ := f.laneWorktree(t, "feat/files")

	var got []string
	root := filepath.Join(in.Worktree, Dir)
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			got = append(got, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	want := []string{".gitignore", "bots.txt", "brief.md", "hooks/commit-msg", "hooks/pre-commit", "hooks/stamp", "lane.json"}
	if len(got) != len(want) {
		t.Fatalf("claim wrote %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("claim wrote %v, want %v", got, want)
		}
		if !IsOwnFile(got[i]) {
			t.Errorf("IsOwnFile(%q) = false", got[i])
		}
	}
	if stray, err := StrayFile(in.Worktree); err != nil || stray != "" {
		t.Errorf("StrayFile = %q, %v; want none", stray, err)
	}
}

func TestStrayFile(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(t *testing.T, wt string)
		want  string
	}{
		"no .hyperion": {func(*testing.T, string) {}, ""},
		"extra file": {func(t *testing.T, wt string) {
			put(t, filepath.Join(wt, Dir, "notes.txt"))
		}, ".hyperion/notes.txt"},
		"file in hooks that git does not run": {func(t *testing.T, wt string) {
			put(t, filepath.Join(wt, Dir, "hooks", "deploy.sh"))
		}, ".hyperion/hooks/deploy.sh"},
		"own name in a subdirectory": {func(t *testing.T, wt string) {
			put(t, filepath.Join(wt, Dir, "sub", "brief.md"))
		}, ".hyperion/sub/"},
		"symlink with an own name": {func(t *testing.T, wt string) {
			if err := os.MkdirAll(filepath.Join(wt, Dir), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("/etc/passwd", filepath.Join(wt, Dir, "brief.md")); err != nil {
				t.Skip("no symlinks:", err)
			}
		}, ".hyperion/brief.md"},
		".hyperion is a file": {func(t *testing.T, wt string) {
			put(t, filepath.Join(wt, Dir))
		}, ".hyperion"},
	} {
		t.Run(name, func(t *testing.T) {
			wt := t.TempDir()
			tc.setup(t, wt)
			got, err := StrayFile(wt)
			if err != nil || got != tc.want {
				t.Errorf("StrayFile = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func put(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
