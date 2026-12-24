//go:build unix

package home

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A move across file systems that dies while it copies the state must leave the old state in
// use, and a second run must finish it.
func TestMoveAcrossFileSystemsFailsPartWay(t *testing.T) {
	user := host(t)
	old := filepath.Join(user, ".local", "state", "hyperion")
	journal := filepath.Join(old, "acme-widgets", "a.jsonl")
	touch(t, journal)
	touch(t, filepath.Join(user, ".config", "hyperion", "board-token"))
	// A socket cannot be copied.
	odd := filepath.Join(old, "z")
	if err := syscall.Mkfifo(odd, 0o600); err != nil {
		t.Skip(err)
	}

	rename = func(from, to string) error {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EXDEV}
	}
	link = func(from, to string) error {
		if filepath.Dir(from) != filepath.Dir(to) {
			return &os.LinkError{Op: "link", Old: from, New: to, Err: syscall.EXDEV}
		}
		return os.Link(from, to)
	}
	t.Cleanup(func() { rename, link = os.Rename, os.Link })

	apply := func() error {
		t.Helper()
		m, err := This().PlanMove()
		if err != nil {
			t.Fatal(err)
		}
		return m.Apply(func(Step) {})
	}
	if apply() == nil {
		t.Fatal("the copy of a pipe did not fail")
	}
	if got, err := StateDir(); err != nil || got != old {
		t.Fatalf("after the failure the state is %q, %v; want %q", got, err, old)
	}
	token := filepath.Join(user, ".hyperion", "board-token")
	if got, err := ConfigFile("board-token"); err != nil || got != token {
		t.Fatalf("the moved token is read from %q, %v", got, err)
	}

	if err := os.Remove(odd); err != nil {
		t.Fatal(err)
	}
	if err := apply(); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(user, ".hyperion", stateName)
	if got, err := StateDir(); err != nil || got != moved {
		t.Fatalf("the state is %q, %v; want %q", got, err, moved)
	}
	if _, err := os.Stat(filepath.Join(moved, "acme-widgets", "a.jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(old); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still there: %v", old, err)
	}
}

// A link in the home that leads to the old file is not a second copy: removing the old one
// would lose it.
func TestMoveKeepsTheTargetOfALink(t *testing.T) {
	user := host(t)
	old := filepath.Join(user, ".config", "hyperion", "app.pem")
	touch(t, old)
	mine := filepath.Join(user, ".hyperion", "app.pem")
	mkdir(t, filepath.Dir(mine))
	if err := os.Symlink(old, mine); err != nil {
		t.Fatal(err)
	}
	m, err := This().PlanMove()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Steps) != 1 || m.Steps[0].Kind != StepConflict {
		t.Fatalf("got %+v, want a conflict", m.Steps)
	}
}
