package lane

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func TestCheckExtraKeepsOtherLanesOut(t *testing.T) {
	state := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HYPERION_HOME", "")
	t.Setenv("XDG_STATE_HOME", state)
	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "src", "acme-widgets")
	own, other := filepath.Join(dir, "a", "own"), filepath.Join(dir, "b", "other")
	for item, wt := range map[string]string{"PVTI_1": own, "PVTI_2": other} {
		if err := os.MkdirAll(wt, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(jr.Root, "acme-widgets"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := lanerec.WriteState(jr, lanerec.Info{Project: "acme-widgets", Item: item, Worktree: wt}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path string) error {
		b := Box{ReadOnly: []string{path}, Worktree: "../../wt/{type}-{slug}"}
		return b.CheckExtra(root, own)
	}
	for path, why := range map[string]string{
		filepath.Join(dir, "b"):   "another lane's directory",
		other:                     "another lane's directory",
		filepath.Join(dir, "src"): "the project's main checkout",
		filepath.Join(dir, "wt"):  "the folder lanes are put in",
	} {
		if err := check(path); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: err = %v, want %q", path, err, why)
		}
	}
	// The lane's own directory is not another's.
	if err := check(filepath.Join(dir, "a")); err != nil {
		t.Errorf("own directory: %v", err)
	}
}
