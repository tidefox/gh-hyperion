package trust

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/gittest"
)

func TestMain(m *testing.M) {
	gittest.ClearEnv()
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	os.Exit(m.Run())
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=acme", "-c", "user.email=acme@example.com"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func repo(t *testing.T, origin string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "chore: start")
	if origin != "" {
		git(t, dir, "remote", "add", "origin", origin)
	}
	return dir
}

func find(t *testing.T, dir string) Repo {
	t.Helper()
	r, err := Find(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFindNamesTheRootAndTheOriginWithoutCredentials(t *testing.T) {
	for origin, want := range map[string]string{
		"":  "",
		"https://someone:s3cret@example.com/acme/widgets.git":   "https://example.com/acme/widgets.git",
		"https://s3cret@example.com/acme/widgets.git?token=abc": "https://example.com/acme/widgets.git",
		"ssh://git:p@ss@example.com:22/acme/widgets":            "ssh://example.com:22/acme/widgets",
		"git@example.com:acme/widgets.git":                      "git@example.com:acme/widgets.git",
		"helper::https://u:s3cret@example.com/acme":             "helper::https://example.com/acme",
	} {
		dir := repo(t, origin)
		sub := filepath.Join(dir, "a", "b")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if r := find(t, sub); r.Path != dir || r.Origin != want {
			t.Errorf("origin %q: got %q %q, want %q %q", origin, r.Path, r.Origin, dir, want)
		}
	}
}

func TestFindFollowsALinkedWorktreeToItsRepository(t *testing.T) {
	dir := repo(t, "https://example.com/acme/widgets.git")
	wt := filepath.Join(t.TempDir(), "lane")
	git(t, dir, "worktree", "add", "-q", "-b", "lane", wt)
	r := find(t, wt)
	if r.Path != dir || r.Origin != "https://example.com/acme/widgets.git" {
		t.Errorf("got %q %q, want %q", r.Path, r.Origin, dir)
	}
	real, err := filepath.EvalSymlinks(wt)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Checkouts, dir) || !slices.Contains(r.Checkouts, real) {
		t.Errorf("checkouts %q lack %q or %q", r.Checkouts, dir, real)
	}
}

// A folder that only points at another repository's git directory must not pass for it.
func TestFindDoesNotFollowAForgedGitFile(t *testing.T) {
	dir := repo(t, "https://example.com/acme/widgets.git")
	wt := filepath.Join(t.TempDir(), "lane")
	git(t, dir, "worktree", "add", "-q", "-b", "lane", wt)
	for name, gitdir := range map[string]string{
		"the repository itself":   filepath.Join(dir, ".git"),
		"another worktree's link": filepath.Join(dir, ".git", "worktrees", "lane"),
	} {
		t.Run(name, func(t *testing.T) {
			other, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(other, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if r := find(t, other); r.Path != other {
				t.Errorf("got %q, want %q", r.Path, other)
			}
		})
	}
}

func TestFindOutsideGit(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if r := find(t, dir); r.Path != dir || r.Origin != "" {
		t.Errorf("got %q %q", r.Path, r.Origin)
	}
}

func TestStore(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "home")}
	r := Repo{Path: "/src/acme-widgets", Origin: "https://example.com/acme/widgets.git"}
	if ok, err := s.Trusted(r); ok || err != nil {
		t.Fatalf("with no file: %v %v", ok, err)
	}
	if _, err := s.Add(r); err != nil {
		t.Fatal(err)
	}
	other := Repo{Path: "/src/acme-gadgets"}
	if _, err := s.Add(other); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		repo Repo
		want bool
	}{
		{r, true},
		{other, true},
		{Repo{Path: r.Path, Origin: "https://example.com/else/widgets.git"}, false},
		{Repo{Path: r.Path}, false},
		{Repo{Path: "/src/acme-other", Origin: r.Origin}, false},
	} {
		if ok, err := s.Trusted(c.repo); ok != c.want || err != nil {
			t.Errorf("%+v: %v %v, want %v", c.repo, ok, err, c.want)
		}
	}
	st, err := os.Stat(s.File())
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", st.Mode(), err)
	}
	if st, err := os.Stat(s.Dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("home mode %v, %v", st.Mode(), err)
	}
}

func TestStoreThatCannotBeReadTrustsNothingAndIsKeptAside(t *testing.T) {
	for name, make := range map[string]func(path string) error{
		"not JSON":    func(p string) error { return os.WriteFile(p, []byte("{acme"), 0o600) },
		"a directory": func(p string) error { return os.Mkdir(p, 0o700) },
	} {
		t.Run(name, func(t *testing.T) {
			s := Store{Dir: t.TempDir()}
			if err := make(s.File()); err != nil {
				t.Fatal(err)
			}
			r := Repo{Path: "/src/acme-widgets"}
			if ok, err := s.Trusted(r); ok || err == nil {
				t.Fatalf("trusted %v, err %v", ok, err)
			}
			aside, err := s.Add(r)
			if err != nil || aside == "" {
				t.Fatalf("aside %q, err %v", aside, err)
			}
			if _, err := os.Stat(aside); err != nil {
				t.Errorf("the old file is gone: %v", err)
			}
			if ok, err := s.Trusted(r); !ok || err != nil {
				t.Errorf("after the yes: %v %v", ok, err)
			}
		})
	}
}
