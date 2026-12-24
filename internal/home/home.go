// Package home names Hyperion's one directory on a host, ~/.hyperion or HYPERION_HOME
// (docs/adr/0037-open-as-an-app.md). So far only trust is kept there.
package home

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Env is the variable that moves the home.
const Env = "HYPERION_HOME"

// Dir is the home, which need not exist yet. A HYPERION_HOME that is relative, or inside one
// of checkouts (a project's checkout and its worktrees), is refused.
func Dir(checkouts ...string) (string, error) {
	dir := os.Getenv(Env)
	if dir == "" {
		user, err := os.UserHomeDir()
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
