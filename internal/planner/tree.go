package planner

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/lane"
)

// Tree is what the repository holds at project.base: every file and directory, as a
// slash-separated path from the repository root, with no trailing slash. A value of true is a
// directory (a submodule counts as one). The root, ".", is always there and is not listed.
type Tree map[string]bool

// ReadTree lists what base holds, from the repository at dir. The listing is of the whole
// repository, whatever directory of it dir is.
func ReadTree(ctx context.Context, dir, base string) (Tree, error) {
	out, err := lane.Git(ctx, dir, "ls-tree", "-r", "-t", "-z", "--full-tree", base)
	if err != nil {
		return nil, fmt.Errorf("cannot list %s: %w", base, err)
	}
	t := Tree{}
	for _, rec := range strings.Split(out, "\x00") {
		meta, name, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta) // mode, type, object
		t[name] = len(f) > 1 && f[1] != "blob"
	}
	return t, nil
}

// check says why a predicted path cannot be right at this tree, or "" if it can. raw is the
// path as written, because a trailing slash says the path is a directory; clean is the same
// path as lane.CleanPath returns it. It must exist, or be a new file whose directory does.
func (t Tree) check(raw, clean string) string {
	if clean == "." {
		return ""
	}
	isDir, there := t[clean]
	wantDir := strings.HasSuffix(raw, "/")
	switch {
	case there && wantDir && !isDir:
		return fmt.Sprintf("%q is a file, not a directory, at project.base", raw)
	case there:
		return ""
	case wantDir:
		return fmt.Sprintf("the directory %q does not exist at project.base", clean)
	}
	// Not there, and not claimed as a directory: a new file, if its directory is there.
	if parent := path.Dir(clean); parent != "." && !t[parent] {
		return fmt.Sprintf("%q does not exist at project.base and neither does its directory %q", clean, parent)
	}
	return ""
}

// Files returns every non-directory path in t, sorted.
func (t Tree) Files() []string {
	if len(t) == 0 {
		return nil
	}
	var files []string
	for name, isDir := range t {
		if !isDir && name != "" && name != "." {
			files = append(files, name)
		}
	}
	slices.Sort(files)
	return files
}

// Dirs returns the directories in t down to maxDepth levels (1 is top-level directories
// only, 2 adds their children), sorted, and at most limit of them. When capped, shallower
// directories are kept ahead of deeper ones.
func (t Tree) Dirs(maxDepth, limit int) []string {
	if maxDepth <= 0 || limit <= 0 || len(t) == 0 {
		return nil
	}
	var dirs []string
	for name, isDir := range t {
		if !isDir || name == "" || name == "." {
			continue
		}
		if strings.Count(name, "/")+1 <= maxDepth {
			dirs = append(dirs, name)
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	if len(dirs) > limit {
		slices.SortFunc(dirs, func(a, b string) int {
			if c := cmp.Compare(strings.Count(a, "/"), strings.Count(b, "/")); c != 0 {
				return c
			}
			return cmp.Compare(a, b)
		})
		dirs = dirs[:limit]
	}
	slices.Sort(dirs)
	return dirs
}
