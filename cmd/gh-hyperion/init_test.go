package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
)

// newRepo is an empty git repository in a directory of the given name, on a terminal.
func newRepo(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("HYPERION_BOARD_TOKEN", "") // adapter check must not open a board
	old := uiTerminal
	t.Cleanup(func() { uiTerminal = old })
	uiTerminal = func() bool { return true }
	return dir
}

func starter(dir string) string { return filepath.Join(dir, adapter.FileName) }

func TestBareHypOffersAStarterAdapter(t *testing.T) {
	dir := newRepo(t, "acme-widgets")
	answerTrust(t, "y")
	code, out, errb := hyp()
	if code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	for _, want := range []string{"no .hyperion.toml", "[y/N]", "project.board", "commands.verify"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q: %s", want, out)
		}
	}
	if board, verify := strings.Index(out, "project.board"), strings.Index(out, "commands.verify"); board > verify {
		t.Errorf("the board is not named first: %s", out)
	}
	if _, err := os.Stat(starter(dir)); err != nil {
		t.Fatal(err)
	}
}

func TestBareHypWritesNothingOnNo(t *testing.T) {
	for name, keys := range map[string]string{"n": "n", "enter": "\n", "end of input": ""} {
		t.Run(name, func(t *testing.T) {
			dir := newRepo(t, "acme-widgets")
			answerTrust(t, keys)
			code, out, errb := hyp()
			if code != 1 || !strings.Contains(out, "no .hyperion.toml") || !strings.Contains(errb, "nothing was written") {
				t.Errorf("code %d, out %q, err %q", code, out, errb)
			}
			if _, err := os.Lstat(starter(dir)); !os.IsNotExist(err) {
				t.Errorf("a file was written: %v", err)
			}
		})
	}
}

func TestBareHypPrintsTheUsageWithNoTerminalInANewRepository(t *testing.T) {
	dir := newRepo(t, "acme-widgets")
	uiTerminal = func() bool { return false }
	answerTrust(t, "y")
	code, out, errb := hyp()
	if code != 2 || out != "" || errb != usage+"\n" {
		t.Errorf("code %d, out %q, err %.80q", code, out, errb)
	}
	if _, err := os.Lstat(starter(dir)); !os.IsNotExist(err) {
		t.Errorf("a file was written: %v", err)
	}
}

func TestInitWritesAnAdapterThatPassesTheCheck(t *testing.T) {
	for name, project := range map[string]string{
		"acme-widgets":           "acme-widgets",
		".acme widgets {x}":      "acme-widgets--x-",
		"---":                    "project",
		strings.Repeat("a", 120): strings.Repeat("a", 100),
	} {
		t.Run(name[:min(len(name), 20)], func(t *testing.T) {
			dir := newRepo(t, name)
			code, out, errb := hyp("init")
			if code != 0 || !strings.Contains(out, "project.board") {
				t.Fatalf("code %d, out %q, err %q", code, out, errb)
			}
			if code, out, errb := hyp("adapter", "check"); code != 0 {
				t.Fatalf("adapter check: %d %q %q", code, out, errb)
			}
			a, _, err := adapter.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			if a.Project.Name != project {
				t.Errorf("project %q, want %q", a.Project.Name, project)
			}
		})
	}
}

// The board is the first value the file asks for.
func TestStarterNamesTheBoardFirst(t *testing.T) {
	text := starterAdapter("acme-widgets")
	first := strings.Index(text, "FILL IN")
	board, verify := strings.Index(text, "\nboard "), strings.Index(text, "\nverify ")
	if first < 0 || board < first || verify < board || strings.Index(text[first+1:], "FILL IN")+first+1 > verify {
		t.Errorf("the board is not first:\n%s", text)
	}
}

func TestInitNeverOverwrites(t *testing.T) {
	for name, make := range map[string]func(path string) error{
		"a file":             func(p string) error { return os.WriteFile(p, []byte("kept"), 0o644) },
		"a dangling symlink": func(p string) error { return os.Symlink("nowhere", p) },
		"a directory":        func(p string) error { return os.Mkdir(p, 0o755) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := newRepo(t, "acme-widgets")
			if err := make(starter(dir)); err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(starter(dir))
			if err != nil {
				t.Fatal(err)
			}
			code, out, errb := hyp("init")
			if code != 1 || out != "" || !strings.Contains(errb, "already exists") {
				t.Errorf("code %d, out %q, err %q", code, out, errb)
			}
			after, err := os.Lstat(starter(dir))
			if err != nil || after.Mode() != before.Mode() || after.Size() != before.Size() {
				t.Errorf("it changed: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(dir, "nowhere")); !os.IsNotExist(err) {
				t.Errorf("the symlink was followed: %v", err)
			}
		})
	}
}

func TestInitWritesAtTheRepositoryRoot(t *testing.T) {
	dir := newRepo(t, "acme-widgets")
	sub := filepath.Join(dir, "docs")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := hyp("init", "-C", sub); code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if _, err := os.Stat(starter(dir)); err != nil {
		t.Fatal(err)
	}
}

func TestInitInALinkedWorktreeWritesInTheMainCheckout(t *testing.T) {
	root := filepath.Join(t.TempDir(), "acme-widgets")
	worktree := filepath.Join(t.TempDir(), "acme-widgets-lane")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "chore: start")
	gitIn(t, root, "worktree", "add", "-q", "-b", "lane", worktree)
	if code, _, errb := hyp("init", "-C", worktree); code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if _, err := os.Stat(starter(root)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(starter(worktree)); !os.IsNotExist(err) {
		t.Errorf("a file was written in the worktree: %v", err)
	}
}

func TestInitOutsideAGitRepository(t *testing.T) {
	dir := t.TempDir()
	code, out, errb := hyp("init", "-C", dir)
	if code != 1 || out != "" || !strings.Contains(errb, "not in a git repository") {
		t.Errorf("code %d, out %q, err %q", code, out, errb)
	}
	if _, err := os.Lstat(starter(dir)); !os.IsNotExist(err) {
		t.Errorf("a file was written: %v", err)
	}
}
