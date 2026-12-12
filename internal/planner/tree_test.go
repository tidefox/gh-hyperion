package planner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lane"
)

func TestReadTreeListsTheWholeRepositoryAtBase(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	root := t.TempDir()
	for _, f := range []string{"go.mod", "internal/export/csv.go", "docs/my guide.md", "docs/\u00fcber.md"} {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "Test"},
		{"config", "user.email", "acme-bot@users.noreply.github.com"}, {"add", "."},
		{"-c", "commit.gpgsign=false", "commit", "-q", "-m", "chore: start"}} {
		if _, err := lane.Git(ctx, root, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Not on main: base is what is committed, not what is on disk.
	if err := os.MkdirAll(filepath.Join(root, "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "scratch", "x"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	want := Tree{"go.mod": false, "internal": true, "internal/export": true, "internal/export/csv.go": false,
		"docs": true, "docs/my guide.md": false, "docs/\u00fcber.md": false}
	// From the repository root and from a directory below it: the listing is the same.
	for _, dir := range []string{root, filepath.Join(root, "internal", "export")} {
		got, err := ReadTree(ctx, dir, "main")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("ReadTree(%s) = %v, %v", dir, got, err)
		}
	}
	if _, err := ReadTree(ctx, root, "origin/main"); err == nil || !strings.Contains(err.Error(), "cannot list origin/main") {
		t.Errorf("a base that is not there: err = %v", err)
	}
}
