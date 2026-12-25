package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/home"
)

// secret is a path no mount may show.
type secret struct {
	path, what string
	// containOnly refuses a mount that contains the path, not one inside it: the real home
	// holds toolchains, and /tmp holds lane directories.
	containOnly bool
	// lanes is the directory under whose <project>/ a lane's own directory may be, though it
	// is inside path; "" for none.
	lanes string
}

// secrets lists what is kept from a sandbox on h (ADR 0038), each path both as named and with
// its symlinks followed. A secret directory's symlinks are followed one level down too, so
// that the directory a linked key lives in is not shown either.
func secrets(h home.Host) ([]secret, error) {
	user, err := h.UserHome()
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(user) {
		return nil, fmt.Errorf("HOME is not an absolute path: %q", user)
	}
	var out []secret
	add := func(s secret) {
		if !filepath.IsAbs(s.path) {
			return
		}
		s.path = filepath.Clean(s.path)
		out = append(out, s)
		if real := resolved(s.path); real != s.path {
			s.path = real
			out = append(out, s)
		}
		if s.containOnly {
			return
		}
		entries, _ := os.ReadDir(s.path) // a file, or nothing there: no entries
		for _, e := range entries {
			if e.Type()&fs.ModeSymlink == 0 {
				continue
			}
			p := resolved(filepath.Join(s.path, e.Name()))
			// The Nix store is readable by every user, so what links there is no secret.
			if within("/nix/store", p) {
				continue
			}
			linked := secret{path: p, what: s.what}
			if s.lanes != "" && e.Name() == "lanes" {
				linked.lanes = p
			}
			out = append(out, linked)
		}
	}
	hide := func(what string, paths ...string) {
		for _, p := range paths {
			add(secret{path: p, what: what})
		}
	}
	// base is the directory an XDG variable names, else the default in the home.
	base := func(env string, fallback ...string) string {
		if d := h.Getenv(env); filepath.IsAbs(d) {
			return d
		}
		return filepath.Join(append([]string{user}, fallback...)...)
	}
	config, data, cache := base("XDG_CONFIG_HOME", ".config"), base("XDG_DATA_HOME", ".local", "share"), base("XDG_CACHE_HOME", ".cache")

	add(secret{path: user, what: "the real home", containOnly: true})
	add(secret{path: "/tmp", what: "the host's /tmp", containOnly: true})
	hide("the host's /run", "/run", "/var/run", h.Getenv("XDG_RUNTIME_DIR"))
	hide("the host's processes", "/proc")
	hide("the host's devices", "/dev")

	dir := h.Getenv(home.Env)
	if dir == "" {
		dir = filepath.Join(user, ".hyperion")
	} else if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("%s must be an absolute path, not %q", home.Env, dir)
	}
	add(secret{path: dir, what: "Hyperion's home (App key, tokens, journal, other lanes)", lanes: filepath.Join(dir, "lanes")})
	// The same home through its symlinks has its lanes there too.
	if real := resolved(dir); real != filepath.Clean(dir) {
		for i := range out {
			if out[i].path == real && out[i].lanes != "" {
				out[i].lanes = filepath.Join(real, "lanes")
			}
		}
	}
	for _, f := range []func() (string, error){h.OldConfigDir, h.OldStateDir} {
		old, err := f()
		if err != nil {
			return nil, err
		}
		hide("Hyperion's config and state (App key, tokens, journal)", old)
	}
	hide("the App key", h.Getenv("HYPERION_APP_KEY"))
	// In the home or the old config directory it is hidden with them; elsewhere, by name.
	hide("the deny list", h.Getenv("HYPERION_DENY"))
	hide("cached GitHub tokens", filepath.Join(cache, "hyperion", "tokens"))

	hide("SSH keys", filepath.Join(user, ".ssh"))
	hide("the SSH agent socket", h.Getenv("SSH_AUTH_SOCK"))
	hide("the gh config", filepath.Join(config, "gh"), filepath.Join(user, ".config", "gh"), h.Getenv("GH_CONFIG_DIR"))
	hide("git credentials", filepath.Join(user, ".git-credentials"), filepath.Join(config, "git", "credentials"),
		filepath.Join(user, ".netrc"), filepath.Join(cache, "git", "credential"))
	hide("the keyring", filepath.Join(data, "keyrings"), filepath.Join(data, "kwalletd"))
	hide("the Docker login and socket", filepath.Join(user, ".docker"),
		strings.TrimPrefix(h.Getenv("DOCKER_HOST"), "unix://"))
	hide("the user's Claude login", filepath.Join(user, ".claude", ".credentials.json"), filepath.Join(user, ".claude.json"))
	return out, nil
}

// check refuses path when showing it would show a secret. own says that path is one of the
// lane's own directories or files, which may be in Hyperion's home under lanes/<project>/.
func check(all []secret, path string, own bool) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%q is not an absolute path", path)
	}
	path = filepath.Clean(path)
	for _, p := range []string{path, resolved(path)} {
		for _, s := range all {
			switch {
			case within(p, s.path):
				return fmt.Errorf("%q holds %s", path, s.what)
			case s.containOnly || !within(s.path, p):
			case own && s.lanes != "" && deepIn(s.lanes, p):
			default:
				return fmt.Errorf("%q is inside %s", path, s.what)
			}
		}
	}
	return nil
}

// CheckPath refuses a path the host asks to show read only that is not absolute or that holds
// a secret, is inside one, or links to one.
func CheckPath(h home.Host, path string) error {
	all, err := secrets(h)
	if err != nil {
		return err
	}
	return check(all, path, false)
}

// Work is a directory of work that an extra path may not show.
type Work struct {
	Path, What string
	// HoldOnly refuses a path that is or holds Path, and takes one inside it.
	HoldOnly bool
}

// CheckApart refuses an extra path that is, holds or is inside a directory of work, or links
// to such a place; a work directory reached through a symlink counts where it leads too.
func CheckApart(extra []string, work []Work) error {
	var all []secret
	for _, w := range work {
		p := filepath.Clean(w.Path)
		s := secret{path: p, what: fmt.Sprintf("%s (%s)", w.What, p), containOnly: w.HoldOnly}
		all = append(all, s)
		if s.path = resolved(p); s.path != p {
			all = append(all, s)
		}
	}
	for _, p := range extra {
		if err := check(all, p, false); err != nil {
			return err
		}
	}
	return nil
}

// within is whether path is dir or under it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// deepIn is whether path is at least two levels under dir: one project's one entry.
func deepIn(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && within(dir, path) && strings.ContainsRune(rel, filepath.Separator)
}

// resolved is path with the symlinks of as much of it as exists followed.
func resolved(path string) string {
	path = filepath.Clean(path)
	rest := ""
	for p := path; ; {
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(p)
		if !errors.Is(err, fs.ErrNotExist) || parent == p {
			return path
		}
		p, rest = parent, filepath.Join(filepath.Base(p), rest)
	}
}
