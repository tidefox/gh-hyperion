// Package home finds every file Hyperion keeps on a host (docs/adr/0037-open-as-an-app.md):
// in its one directory, ~/.hyperion or HYPERION_HOME, else in the old XDG config and state
// directories, which are read until the operator moves them (Move, run by hyp home move).
package home

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// Env is the variable that moves the home.
const Env = "HYPERION_HOME"

// Dir is the home, which need not exist yet. A HYPERION_HOME that is relative, or inside one
// of checkouts (a project's checkout and its worktrees), is refused.
func Dir(checkouts ...string) (string, error) {
	h := This()
	dir, err := h.named()
	if err != nil || h.Getenv(Env) == "" {
		return dir, err
	}
	real, err := resolve(dir)
	if err != nil {
		return "", fmt.Errorf("%s: %w", Env, err)
	}
	for _, c := range checkouts {
		in, err := resolve(c)
		if err != nil {
			return "", err
		}
		if rel, err := filepath.Rel(in, real); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%s is inside the project's checkout %q", Env, c)
		}
	}
	return filepath.Clean(dir), nil
}

// named is the home as the environment names it.
func (h Host) named() (string, error) {
	dir := h.Getenv(Env)
	if dir == "" {
		user, err := h.UserHome()
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(user) {
			return "", fmt.Errorf("HOME is not an absolute path: %q", user)
		}
		return filepath.Join(user, ".hyperion"), nil
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%s must be an absolute path, not %q", Env, dir)
	}
	return filepath.Clean(dir), nil
}

// resolve is path with the symlinks of as much of it as exists followed.
func resolve(path string) (string, error) {
	path = filepath.Clean(path)
	rest := ""
	for {
		real, err := filepath.EvalSymlinks(path)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		parent := filepath.Dir(path)
		if !errors.Is(err, fs.ErrNotExist) || parent == path {
			return "", err
		}
		path, rest = parent, filepath.Join(filepath.Base(path), rest)
	}
}
