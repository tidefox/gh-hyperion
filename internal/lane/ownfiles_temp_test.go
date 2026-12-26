package lane

import (
	"path/filepath"
	"testing"
)

// A write of lane.json that is killed leaves its temporary file, which must not make the
// lane's worktree look like it holds work.
func TestACutRecordWriteIsNotAStrayFile(t *testing.T) {
	wt := t.TempDir()
	put(t, filepath.Join(wt, Dir, ".write-123.tmp"))
	if stray, err := StrayFile(wt); err != nil || stray != "" {
		t.Errorf("StrayFile = %q, %v; want none", stray, err)
	}
	for _, rel := range []string{"notes.tmp", "hooks/.write-123.tmp"} {
		if IsOwnFile(rel) {
			t.Errorf("IsOwnFile(%q) = true", rel)
		}
	}
}
