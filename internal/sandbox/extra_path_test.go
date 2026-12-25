package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckApart(t *testing.T) {
	dir := resolved(t.TempDir())
	root := filepath.Join(dir, "src", "acme-widgets")
	lanes := filepath.Join(dir, "lanes")
	other := filepath.Join(lanes, "one")
	sdk := filepath.Join(lanes, "sdk")
	for _, d := range []string{filepath.Join(root, "docs"), filepath.Join(other, "sub"), sdk} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := func(name, target string) string {
		p := filepath.Join(dir, name)
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	linkedRoot := link("linked-root", root)
	work := []Work{
		{Path: linkedRoot, What: "the project's main checkout"},
		{Path: other, What: "another lane's directory"},
		{Path: lanes, What: "the folder lanes are put in", HoldOnly: true},
	}
	for name, path := range map[string]string{
		"the checkout":         root,
		"above the checkout":   filepath.Join(dir, "src"),
		"in the checkout":      filepath.Join(root, "docs"),
		"a lane":               other,
		"in a lane":            filepath.Join(other, "sub"),
		"the lanes folder":     lanes,
		"a link to a lane":     link("to-lane", other),
		"a link above":         link("to-src", filepath.Join(dir, "src")),
		"the root as recorded": linkedRoot,
	} {
		err := CheckApart([]string{path}, work)
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if err := CheckApart([]string{sdk}, work); err != nil {
		t.Errorf("a directory beside the lanes: %v", err)
	}
}
