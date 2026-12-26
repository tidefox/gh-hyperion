package lanerec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

func TestFindRecordWhileWriting(t *testing.T) {
	// A long title makes each write large enough for a reader to land inside it.
	info := Info{Project: "acme-widgets", Item: "PVTI_one", Worktree: t.TempDir(), Title: strings.Repeat("widget ", 20_000)}
	if err := WriteRecord(info); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		for range 500 {
			if err := WriteRecord(info); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
		}
		got, err := FindRecord(info.Worktree)
		if err == nil && got.Title != info.Title {
			t.Error("read a record that was never written")
		}
		if fi, serr := os.Stat(RecordPath(info.Worktree)); err == nil {
			err = serr
			if serr == nil && fi.Mode().Perm() != 0o644 {
				t.Errorf("mode %o during a write", fi.Mode().Perm())
			}
		}
		if err != nil || t.Failed() {
			<-done // the writer must be finished before the directory is removed
			t.Fatal("read during a write: ", err)
		}
	}
}

// leftover makes a file in dir that was last written age ago.
func leftover(t *testing.T, dir, name string, age time.Duration) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("part"), 0o600); err != nil {
		t.Fatal(err)
	}
	then := time.Now().Add(-age)
	if err := os.Chtimes(p, then, then); err != nil {
		t.Fatal(err)
	}
	return p
}

func stateDir(t *testing.T, jr *journal.Journal) string {
	t.Helper()
	p, err := StatePath(jr, "acme-widgets", "PVTI_one")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(p)
}

func TestRemoveStateRemovesOldTemporaryFiles(t *testing.T) {
	jr := &journal.Journal{Root: t.TempDir()}
	dir := stateDir(t, jr)
	old := leftover(t, dir, ".write-123.tmp", 2*time.Hour)
	kept := []string{
		leftover(t, dir, ".write-456.tmp", time.Minute), // may be in use
		leftover(t, dir, "PVTI_two.lane.json", 2*time.Hour),
		leftover(t, dir, ".write-789.txt", 2*time.Hour),
		leftover(t, dir, "other.tmp", 2*time.Hour),
	}

	if err := RemoveState(jr, "acme-widgets", "PVTI_one"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Errorf("the old temporary file is still there: %v", err)
	}
	for _, p := range kept {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("removed %s: %v", filepath.Base(p), err)
		}
	}
}

func TestRemoveStateIgnoresATemporaryFileItCannotRemove(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes a file from a read-only directory")
	}
	jr := &journal.Journal{Root: t.TempDir()}
	dir := stateDir(t, jr)
	old := leftover(t, dir, ".write-123.tmp", 2*time.Hour)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if err := RemoveState(jr, "acme-widgets", "PVTI_one"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old); err != nil {
		t.Fatal(err)
	}
}
