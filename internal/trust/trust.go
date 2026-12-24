// Package trust says which repositories the operator has said yes to
// (docs/adr/0037-open-as-an-app.md). A project's adapter names commands that hyp and its lanes
// run, so a folder is asked about once before any of them does.
package trust

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lane"
)

// Repo is what a yes is stored under.
type Repo struct {
	Path      string   // the main checkout, symlinks followed
	Origin    string   // the origin remote without any credential, or ""
	Checkouts []string // the main checkout and every worktree
}

// Find names the repository dir is in, or dir itself outside git. It reads files and asks git
// for one config value, so nothing the repository configures is run.
//
// A .git file is taken for a linked worktree only when the repository it names links back to
// it: otherwise any folder could pass for a trusted repository by naming its git directory.
func Find(ctx context.Context, dir string) (Repo, error) {
	dir, err := filepath.Abs(dir)
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err != nil {
		return Repo{}, err
	}
	root := dir
	var st fs.FileInfo
	for {
		if st, err = os.Lstat(filepath.Join(root, ".git")); err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return Repo{}, err
		}
		parent := filepath.Dir(root)
		if parent == root { // not in git
			return Repo{Path: dir, Checkouts: []string{dir}}, nil
		}
		root = parent
	}
	gitDir := filepath.Join(root, ".git")
	r := Repo{Path: root, Checkouts: []string{root}}
	if !st.IsDir() {
		named, err := pointer(gitDir, "gitdir: ", root)
		if err != nil {
			return Repo{}, err
		}
		gitDir = named
		if common, ok := linkedFrom(root, named); ok {
			gitDir = common
			r.Path = common // a bare repository has no main checkout
			if filepath.Base(common) == ".git" {
				r.Path = filepath.Dir(common)
				r.Checkouts = append(r.Checkouts, r.Path)
			}
		}
	}
	links, _ := filepath.Glob(filepath.Join(gitDir, "worktrees", "*", "gitdir"))
	for _, l := range links {
		if dotGit, err := pointer(l, "", filepath.Dir(l)); err == nil {
			r.Checkouts = append(r.Checkouts, filepath.Dir(dotGit))
		}
	}
	origin, err := lane.Git(ctx, root, "--git-dir="+gitDir, "config", "--includes", "--default", "", "--get", "remote.origin.url")
	if err != nil {
		return Repo{}, fmt.Errorf("reading the origin remote: %w", err)
	}
	r.Origin = withoutCredential(origin)
	return r, nil
}

// pointer is the path in a .git, gitdir or commondir file, after prefix; a relative one is
// taken from base. Symlinks are followed where the target exists.
func pointer(file, prefix, base string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	p, ok := strings.CutPrefix(strings.TrimRight(string(b), "\r\n"), prefix)
	if !ok || p == "" {
		return "", fmt.Errorf("%q does not name a git directory", file)
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real, nil
	}
	return filepath.Clean(p), nil
}

// linkedFrom is the common git directory of the linked worktree at root, whose .git names
// gitDir, when that repository holds gitDir and links it back to root.
func linkedFrom(root, gitDir string) (string, bool) {
	common, err := pointer(filepath.Join(gitDir, "commondir"), "", gitDir)
	if err != nil || filepath.Dir(gitDir) != filepath.Join(common, "worktrees") {
		return "", false
	}
	back, err := pointer(filepath.Join(gitDir, "gitdir"), "", gitDir)
	if err != nil || back != filepath.Join(root, ".git") {
		return "", false
	}
	return common, true
}

var userinfo = regexp.MustCompile(`://[^/?#]*@`)

// withoutCredential drops the user, password, query and fragment of a URL. The scp form
// (user@host:path) has no place for a password and stays as it is.
func withoutCredential(remote string) string {
	if !strings.Contains(remote, "://") {
		return remote
	}
	remote, _, _ = strings.Cut(userinfo.ReplaceAllString(remote, "://"), "?")
	remote, _, _ = strings.Cut(remote, "#")
	return remote
}

// Store is the trust file in Dir, Hyperion's home.
type Store struct{ Dir string }

// File is the trust file's path.
func (s Store) File() string { return filepath.Join(s.Dir, "trust.json") }

type file struct {
	Repositories map[string]entry `json:"repositories"` // by main checkout
}

type entry struct {
	Origin string    `json:"origin"`
	At     time.Time `json:"at"`
}

func (s Store) read() (file, error) {
	var f file
	b, err := os.ReadFile(s.File())
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return file{}, fmt.Errorf("parsing %q: %w", s.File(), err)
	}
	return f, nil
}

// Trusted says whether r has had a yes. With an error, a file that cannot be read or parsed,
// it has not.
func (s Store) Trusted(r Repo) (bool, error) {
	f, err := s.read()
	if err != nil {
		return false, err
	}
	e, ok := f.Repositories[r.Path]
	return ok && e.Origin == r.Origin, nil
}

// Add saves a yes for r. A trust file that cannot be read or parsed is renamed, not lost, and
// aside is where it went.
func (s Store) Add(r Repo) (aside string, err error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return "", err
	}
	f, err := s.read()
	if err != nil {
		aside = fmt.Sprintf("%s.bad-%d", s.File(), time.Now().UnixNano())
		if err := os.Rename(s.File(), aside); err != nil {
			return "", err
		}
	}
	if f.Repositories == nil {
		f.Repositories = map[string]entry{}
	}
	f.Repositories[r.Path] = entry{Origin: r.Origin, At: time.Now().UTC()}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return aside, err
	}
	tmp, err := os.CreateTemp(s.Dir, "trust-*.tmp") // mode 0600
	if err != nil {
		return aside, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(b, '\n'))
	if err == nil {
		err = tmp.Chmod(0o600) // whatever the umask
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return aside, err
	}
	return aside, os.Rename(tmp.Name(), s.File())
}
