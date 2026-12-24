//go:build unix

package lane

import (
	"os"
	"path/filepath"
	"testing"
)

// Claude Code stores the transcript of a worktree behind a symlink under its physical path.
func TestTranscriptIsFoundUnderTheWorktreesPhysicalPath(t *testing.T) {
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	phys, link := filepath.Join(tmp, "real"), filepath.Join(tmp, "link")
	if err := os.Mkdir(phys, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(phys, link); err != nil {
		t.Fatal(err)
	}
	rec := Info{Worktree: link, ConfigDir: filepath.Join(tmp, "config"), Session: "11111111-2222-4333-8444-555555555555"}
	if hasTranscript(rec) {
		t.Fatal("a transcript before there is one")
	}
	dir := filepath.Join(rec.ConfigDir, "projects", notSlug.ReplaceAllString(phys, "-"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, rec.Session+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !hasTranscript(rec) {
		t.Error("the transcript under the physical path was not found")
	}
}
