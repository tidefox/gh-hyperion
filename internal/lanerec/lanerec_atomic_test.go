package lanerec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

func TestReadStateWhileWriting(t *testing.T) {
	jr := &journal.Journal{Root: t.TempDir()}
	// A long title makes each write large enough for a reader to land inside it.
	info := Info{Project: "acme-widgets", Item: "PVTI_one", Title: strings.Repeat("widget ", 20_000)}
	p, err := StatePath(jr, info.Project, info.Item)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteState(jr, info); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		for range 500 {
			if err := WriteState(jr, info); err != nil {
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
		got, err := ReadState(jr, info.Project, info.Item)
		if err == nil && got.Title != info.Title {
			t.Error("read a record that was never written")
		}
		if fi, serr := os.Stat(p); err == nil {
			err = serr
			if serr == nil && fi.Mode().Perm() != 0o600 {
				t.Errorf("mode %o during a write", fi.Mode().Perm())
			}
		}
		if err != nil || t.Failed() {
			<-done // the writer must be finished before the directory is removed
			t.Fatal("read during a write: ", err)
		}
	}
}

func TestWriteFilePrivate(t *testing.T) {
	dir := t.TempDir()
	only := func(name string) {
		t.Helper()
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(ents) != 1 || ents[0].Name() != name {
			t.Fatalf("directory holds %v, want only %s", ents, name)
		}
	}

	p := filepath.Join(dir, "record")
	if err := os.WriteFile(p, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFilePrivate(p, []byte("new")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %o, want 600", fi.Mode().Perm())
	}
	only("record")

	// A directory in the file's place makes the last step, the rename, fail.
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p, "kept"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteFilePrivate(p, []byte("new")); err == nil {
		t.Fatal("writing over a directory succeeded")
	}
	only("record")
}
