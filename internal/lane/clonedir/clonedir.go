// Package clonedir recognizes a lane clone, the repository of its own that a sandboxed lane
// works in (docs/adr/0038-lanes-sandboxed-with-bubblewrap.md), and says how hyp runs git there.
// It only reads files and imports nothing of Hyperion, so that the hooks and the UI, which may
// not depend on a package that can push, can use it.
package clonedir

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
)

// Mark is the start of the hyperion section in the config of a lane clone. The mark is in the
// config because a sandbox shows that file read only, so the lane cannot take it out.
const Mark = "[hyperion]\n\tlane = true\n"

// config is what every git hyp runs in a lane clone is told over the clone's own config: run no
// hook, no file system monitor, and do not go into submodules.
var config = []string{
	"core.hooksPath=/dev/null",
	"core.fsmonitor=false",
	"submodule.recurse=false",
	"fetch.recurseSubmodules=false",
	"diff.ignoreSubmodules=all",
}

// Top returns the top of the lane clone that holds dir, and whether there is one. A linked
// worktree and any other repository are not lane clones.
func Top(dir string) (string, bool) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for {
		st, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			if !st.IsDir() {
				return "", false
			}
			b, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
			return dir, err == nil && bytes.Contains(b, []byte(Mark))
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// Source is the main checkout that the lane clone holding dir borrows its objects from.
func Source(dir string) (string, bool) {
	top, ok := Top(dir)
	if !ok {
		return "", false
	}
	b, err := os.ReadFile(filepath.Join(top, ".git", "objects", "info", "alternates"))
	if err != nil {
		return "", false
	}
	objects, _, _ := strings.Cut(string(b), "\n")
	gitDir := filepath.Dir(objects)
	if !filepath.IsAbs(gitDir) {
		return "", false
	}
	if filepath.Base(gitDir) == ".git" {
		return filepath.Dir(gitDir), true
	}
	return gitDir, true // a bare repository
}

// Args is the arguments of a git that hyp runs in dir: args, after the settings that a lane
// clone's own config may not override when dir is in one.
func Args(dir string, args ...string) []string {
	if _, ok := Top(dir); !ok {
		return args
	}
	var out []string
	for _, c := range config {
		out = append(out, "-c", c)
	}
	return append(out, args...)
}
