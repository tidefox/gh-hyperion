package lanerec

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// A record with no worktree, or a relative one, would be written under the process's working
// directory: in a test, the package's own source directory.
func TestWriteRecordRefusesNoAbsoluteWorktree(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	for _, wt := range []string{"", ".", "wt", "../wt", "sub/wt"} {
		if err := WriteRecord(Info{Project: "acme-widgets", Item: "PVTI_x", Worktree: wt}); err == nil {
			t.Errorf("WriteRecord(Worktree %q) = nil, want an error", wt)
		}
	}
	if _, err := os.Stat(filepath.Join(cwd, Dir)); err == nil {
		t.Errorf("a refused record still wrote %s under the working directory", Dir)
	}
	if es, _ := os.ReadDir(cwd); len(es) != 0 {
		t.Errorf("a refused record left %d entries under the working directory", len(es))
	}
}

// Save refuses before it writes anything, so a refused lane leaves no state record that names
// a worktree it never had.
func TestSaveRefusesBeforeWritingState(t *testing.T) {
	t.Chdir(t.TempDir())
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	in := Info{Project: "acme-widgets", Item: "PVTI_x"}
	if err := Save(jr, in); err == nil {
		t.Fatal("Save with no worktree = nil, want an error")
	}
	if _, err := ReadState(jr, in.Project, in.Item); err == nil {
		t.Error("a refused Save left a state record behind")
	}
}

func TestWriteRecordAbsoluteWorktree(t *testing.T) {
	wt := t.TempDir()
	if err := WriteRecord(Info{Project: "acme-widgets", Item: "PVTI_x", Worktree: wt}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{RecordPath(wt), filepath.Join(wt, Dir, ".gitignore")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing %s: %v", p, err)
		}
	}
}
