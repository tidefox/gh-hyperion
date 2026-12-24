package home

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Host is what the files are found from. The zero value is not usable: see This.
type Host struct {
	Getenv   func(string) string
	UserHome func() (string, error)
}

// This is the host as this process sees it.
func This() Host { return Host{Getenv: os.Getenv, UserHome: os.UserHomeDir} }

const (
	stateName = "state" // the state directory inside the home
	lanesName = "lanes" // the lanes' private config directories inside the home, outside its state
)

// privateNames are what the home holds besides lanes/, as patterns, so that a file written
// after a lane was claimed is kept from it too.
var privateNames = []string{stateName + "/**", "*.json", "*.pem", "*.tmp", "*.toml", "*.txt", "app-id", "board-token", "claude-oauth-token"}

// ConfigFile is where the setting or credential called name is: in the home when it is there,
// else in the old XDG config directory. One that is in neither is named in the old directory,
// or in the home once the state is there.
func ConfigFile(name string) (string, error) { return This().ConfigFile(name) }

// StateDir is the one directory all of the state is read from and written to.
func StateDir() (string, error) { return This().StateDir() }

// ConfigFile is the package's ConfigFile on h.
func (h Host) ConfigFile(name string) (string, error) {
	dir, err := h.dir()
	if err != nil {
		return "", err
	}
	if dir != "" {
		if p := filepath.Join(dir, name); there(p) {
			return p, nil
		}
	}
	old, err := h.OldConfigDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(old, name)
	// Once the state is in the home, a file in neither place is written there.
	if dir != "" && !there(p) && there(filepath.Join(dir, stateName)) {
		return filepath.Join(dir, name), nil
	}
	return p, nil
}

// StateDir is the package's StateDir on h: the home's state/ when there is one; else the old
// XDG state directory when there is one, or when there is no home; else the home's state/.
func (h Host) StateDir() (string, error) {
	dir, err := h.dir()
	if err != nil {
		return "", err
	}
	if dir != "" && there(filepath.Join(dir, stateName)) {
		return filepath.Join(dir, stateName), nil
	}
	old, oldErr := h.OldStateDir()
	if dir == "" || !there(dir) || (oldErr == nil && there(old)) {
		return old, oldErr
	}
	return filepath.Join(dir, stateName), nil
}

// LanesDir is where the home keeps the private config directories of lanes, and "" while
// there is no home.
func LanesDir() (string, error) {
	dir, err := This().dir()
	if err != nil || dir == "" || !there(dir) {
		return "", err
	}
	return filepath.Join(dir, lanesName), nil
}

// OldConfigDir is $XDG_CONFIG_HOME/hyperion, else ~/.config/hyperion.
func (h Host) OldConfigDir() (string, error) { return h.xdg("XDG_CONFIG_HOME", ".config") }

// OldStateDir is $XDG_STATE_HOME/hyperion, else ~/.local/state/hyperion.
func (h Host) OldStateDir() (string, error) {
	return h.xdg("XDG_STATE_HOME", filepath.Join(".local", "state"))
}

// Private is everything of Hyperion's on this host, as absolute paths for deny rules: the
// home and both old directories, each with all that is under it.
func (h Host) Private() []string {
	var out []string
	if dir, err := h.dir(); err == nil && dir != "" {
		out = append(out, under(dir, "**")...)
	}
	return append(out, h.oldPrivate()...)
}

// PrivateFromLane is Private for a lane whose private config directory is configDir ("" for
// none), which the lane must be able to read: the home is named entry by entry, leaving out
// lanes/, and a pattern that would cover configDir is left out.
func (h Host) PrivateFromLane(configDir string) []string {
	var out []string
	if dir, err := h.dir(); err == nil && dir != "" {
		names := slices.Clone(privateNames)
		entries, _ := os.ReadDir(dir) // a home that is not there yet has the patterns alone
		for _, e := range entries {
			switch name := e.Name(); {
			case name == lanesName || name == stateName:
			case e.IsDir():
				names = append(names, name+"/**")
			default:
				names = append(names, name)
			}
		}
		for _, n := range names {
			out = append(out, under(dir, n)...)
		}
	}
	out = append(out, h.oldPrivate()...)
	if configDir == "" {
		return out
	}
	return slices.DeleteFunc(out, func(p string) bool {
		tree, ok := strings.CutSuffix(p, "/**")
		return ok && (within(tree, configDir) || within(resolved(tree), resolved(configDir)))
	})
}

func (h Host) oldPrivate() []string {
	var out []string
	for _, old := range []func() (string, error){h.OldConfigDir, h.OldStateDir} {
		if dir, err := old(); err == nil {
			out = append(out, under(dir, "**")...)
		}
	}
	return out
}

// dir is Dir on h, without a check against checkouts. It is "" when there is no user home to
// put it in, which leaves the old directories that the environment names.
func (h Host) dir() (string, error) {
	dir, err := h.named()
	if err != nil && h.Getenv(Env) == "" {
		return "", nil
	}
	return dir, err
}

func (h Host) xdg(env, fallback string) (string, error) {
	// The XDG specification says to ignore a relative path.
	if d := h.Getenv(env); filepath.IsAbs(d) {
		return filepath.Join(d, "hyperion"), nil
	}
	user, err := h.UserHome()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(user) {
		return "", errors.New("HOME is not an absolute path")
	}
	return filepath.Join(user, fallback, "hyperion"), nil
}

// under is pattern in dir, and in what dir links to when that is another path.
func under(dir, pattern string) []string {
	out := []string{filepath.ToSlash(dir) + "/" + pattern}
	if real := resolved(dir); real != dir {
		out = append(out, filepath.ToSlash(real)+"/"+pattern)
	}
	return out
}

func resolved(path string) string {
	if real, err := resolve(path); err == nil {
		return real
	}
	return path
}

func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// there is whether path exists. One that cannot be looked at counts as there, so that reading
// it fails instead of another file being read in its place.
func there(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}
