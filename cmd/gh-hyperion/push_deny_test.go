package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/sandbox"
)

const deniedWord = "sprocket"

// denyList sets a deny list of one word for the test.
func denyList(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "deny.txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HYPERION_DENY", path)
	return path
}

const (
	validAdapter   = "[project]\nboard = \"acme/3\"\n\n[commands]\nverify = \"true\"\n"
	denyAdapter    = validAdapter + "\n[push]\ndeny_list = true\n"
	denyOffAdapter = validAdapter + "\n[push]\ndeny_list = false\n"
)

// defaultBranchHas serves content as .hyperion.toml on the default branch, in front of the
// API the test has set up.
func defaultBranchHas(t *testing.T, content string) {
	t.Helper()
	next, err := url.Parse(apiBase)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(next)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A read at any other ref is not answered from here.
		if r.URL.Path == "/repos/acme/widgets/contents/.hyperion.toml" && r.URL.Query().Get("ref") == "main" {
			fmt.Fprint(w, content)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = old })
}

// A project that does not ask is pushed without the list being read, whatever it holds or
// whatever is wrong with it, and whatever the lane's own adapter says.
func TestPushLeavesTheDenyListToProjectsThatAsk(t *testing.T) {
	for name, onMain := range map[string]string{
		"no adapter":    "",
		"no key":        validAdapter,
		"off":           denyOffAdapter,
		"a newer hyp's": "[someday]\nkey = 1\n",
	} {
		for list, set := range map[string]func(t *testing.T){
			"holding the word": func(t *testing.T) { denyList(t, "widget\n") },
			"missing": func(t *testing.T) {
				t.Setenv("HYPERION_DENY", filepath.Join(t.TempDir(), "none.txt"))
			},
		} {
			t.Run(name+", a list "+list, func(t *testing.T) {
				lane, _, api := setup(t)
				if onMain != "" {
					defaultBranchHas(t, onMain)
				}
				set(t)
				commitFile(t, lane, ".hyperion.toml", denyAdapter, "chore: ask for the list")
				var out, errb bytes.Buffer
				if code := run([]string{"push", "-C", lane}, &out, &errb); code != 0 || api.created == nil {
					t.Errorf("code %d, %s", code, &errb)
				}
			})
		}
	}
}

// The lane cannot turn the list off: only the default branch is asked.
func TestPushALaneCannotTurnTheDenyListOff(t *testing.T) {
	lane, _, api := setup(t)
	defaultBranchHas(t, denyAdapter)
	denyList(t, "widget\n")
	commitFile(t, lane, ".hyperion.toml", denyOffAdapter, "chore: drop the list")
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", lane}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "deny list") || api.created != nil {
		t.Errorf("code %d, %s", code, &errb)
	}
}

// When what the default branch says cannot be told, nothing is pushed.
func TestPushRefusesWhenTheKeyCannotBeRead(t *testing.T) {
	for name, onMain := range map[string]string{
		"not TOML":      "[push\n",
		"not a boolean": "[push]\ndeny_list = \"yes\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			lane, remote, _ := setup(t)
			defaultBranchHas(t, onMain)
			var out, errb bytes.Buffer
			if code := run([]string{"push", "-C", lane}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "whether the deny list applies") {
				t.Errorf("code %d, %s", code, &errb)
			}
			if got := gitIn(t, remote, "for-each-ref", "refs/heads/feat/x"); got != "" {
				t.Errorf("pushed anyway: %q", got)
			}
		})
	}
}

// This repository is public, so it asks for the list.
func TestThisRepositoryAsksForTheDenyList(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", ".hyperion.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if on, err := adapter.DenyListOn(data); err != nil || !on {
		t.Errorf("push.deny_list is %v, %v; want true", on, err)
	}
}

// A word of the list anywhere the branch would publish it refuses the push, and the refusal
// does not print it.
func TestPushRefusesADeniedWord(t *testing.T) {
	for name, c := range map[string]struct {
		make  func(t *testing.T, lane string)
		args  []string
		where string
	}{
		"a line": {where: `a line it adds to "a.txt"`, make: func(t *testing.T, lane string) {
			commitFile(t, lane, "a.txt", "one\nthe SprocKet\n", "feat: add a")
		}},
		"a line a later commit removes": {where: "a line it adds", make: func(t *testing.T, lane string) {
			commitFile(t, lane, "a.txt", deniedWord+"\n", "feat: add a")
			commitFile(t, lane, "a.txt", "clean\n", "fix: clean a")
		}},
		"a binary file": {where: "a line it adds", make: func(t *testing.T, lane string) {
			commitFile(t, lane, ".gitattributes", "* -diff\n", "chore: attributes")
			commitFile(t, lane, "a.bin", "\x00\n"+deniedWord+"\n", "feat: add a")
		}},
		"a path": {where: "the name of a file it adds", make: func(t *testing.T, lane string) {
			commitFile(t, lane, deniedWord+".txt", "", "feat: add a file")
		}},
		"a message": {where: "its message", make: func(t *testing.T, lane string) {
			gitIn(t, lane, "commit", "-q", "--allow-empty", "-m", "feat: add a part", "-m", "for "+deniedWord)
		}},
		"an author": {where: "its author", make: func(t *testing.T, lane string) {
			gitIn(t, lane, "commit", "-q", "--allow-empty", "-m", "feat: add a part", "--author", "A <a@"+deniedWord+".example>")
		}},
		// What only the merge wrote is in no other commit.
		"a merge's own file": {where: "the name of a file it adds", make: func(t *testing.T, lane string) {
			mergeAdding(t, lane, deniedWord+".txt", "")
		}},
		"a merge's own line": {where: `a line it adds to "m.txt"`, make: func(t *testing.T, lane string) {
			mergeAdding(t, lane, "m.txt", deniedWord+"\n")
		}},
		// The lane writes its own refs: they do not say what is new.
		"behind a forged origin/main": {where: "a line it adds", make: func(t *testing.T, lane string) {
			commitFile(t, lane, "a.txt", deniedWord+"\n", "feat: add a")
			gitIn(t, lane, "update-ref", "refs/remotes/origin/main", "HEAD")
		}},
		"the title": {where: "the pull request title", args: []string{"--title", "feat: add the " + deniedWord}, make: func(*testing.T, string) {}},
	} {
		t.Run(name, func(t *testing.T) {
			lane, remote, api := setup(t)
			defaultBranchHas(t, denyAdapter)
			denyList(t, "# words\n\n"+deniedWord+"\r\n")
			c.make(t, lane)
			var out, errb bytes.Buffer
			code := run(append([]string{"push", "-C", lane}, c.args...), &out, &errb)
			if code != 1 || !strings.Contains(errb.String(), "deny list") || !strings.Contains(errb.String(), c.where) {
				t.Errorf("want a refusal naming %q: code %d\nerr: %s", c.where, code, &errb)
			}
			if said := strings.ToLower(out.String() + errb.String()); strings.Contains(said, deniedWord) {
				t.Errorf("the word is printed:\n%s", said)
			}
			if got := gitIn(t, remote, "for-each-ref", "refs/heads/feat/x"); got != "" || api.created != nil {
				t.Errorf("pushed anyway: %q, %v", got, api.created)
			}
		})
	}
}

// mergeAdding merges a side branch into feat/x, and writes file in the merge commit itself.
func mergeAdding(t *testing.T, lane, file, content string) {
	t.Helper()
	gitIn(t, lane, "switch", "-q", "-c", "side", "main")
	commitFile(t, lane, "side.txt", "side\n", "feat: side")
	gitIn(t, lane, "switch", "-q", "feat/x")
	gitIn(t, lane, "merge", "-q", "--no-ff", "--no-commit", "side")
	commitFile(t, lane, file, content, "chore: merge side")
}

// What the default branch already holds is not the branch's: neither keeping it, nor removing
// it, nor merging it in is refused.
func TestPushPassesWhatTheBaseHolds(t *testing.T) {
	lane, remote, _ := setup(t)
	defaultBranchHas(t, denyAdapter)
	pushFile(t, remote, "main", "old.txt", deniedWord+"\n", "feat: add old")
	denyList(t, deniedWord+"\n")
	gitIn(t, lane, "fetch", "-q", remote, "main")
	gitIn(t, lane, "merge", "-q", "--no-ff", "-m", "chore: merge main", "FETCH_HEAD")
	commitFile(t, lane, "old.txt", "clean\n", "fix: remove a word")
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", lane}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nerr: %s", code, &errb)
	}
}

// For a project that asks, a list that is missing or cannot be read refuses the push.
func TestPushNeedsAReadableDenyList(t *testing.T) {
	for name, c := range map[string]struct {
		list func(t *testing.T)
		want string // in stderr
	}{
		"none": {want: "there is no deny list", list: func(t *testing.T) { t.Setenv(home.Env, t.TempDir()) }},
		"set and missing": {want: "cannot be read", list: func(t *testing.T) {
			t.Setenv("HYPERION_DENY", filepath.Join(t.TempDir(), "none.txt"))
		}},
		"set to a directory": {want: "not a regular file", list: func(t *testing.T) { t.Setenv("HYPERION_DENY", t.TempDir()) }},
		"relative":           {want: "absolute path", list: func(t *testing.T) { t.Setenv("HYPERION_DENY", "deny.txt") }},
		"empty":              {want: "is empty", list: func(t *testing.T) { denyList(t, "# none\n") }},
		"a broken link in the home": {want: "cannot be read", list: func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(home.Env, dir)
			if err := os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, "deny.txt")); err != nil {
				t.Fatal(err)
			}
		}},
		"in the home": {want: "deny list is in", list: func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(home.Env, dir)
			if err := os.WriteFile(filepath.Join(dir, "deny.txt"), []byte("widget\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			lane, _, api := setup(t)
			defaultBranchHas(t, denyAdapter)
			t.Setenv("HYPERION_DENY", "")
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			c.list(t)
			var out, errb bytes.Buffer
			code := run([]string{"push", "-C", lane}, &out, &errb)
			if code != 1 || !strings.Contains(errb.String(), c.want) || api.created != nil {
				t.Errorf("want a refusal saying %q: code %d, %s", c.want, code, &errb)
			}
		})
	}
}

// A list kept outside Hyperion's home is hidden from a sandbox too.
func TestNoSandboxShowsTheDenyList(t *testing.T) {
	path := denyList(t, deniedWord+"\n")
	for _, p := range []string{path, filepath.Dir(path)} {
		if err := sandbox.CheckPath(home.This(), p); err == nil {
			t.Errorf("%s would be shown", p)
		}
	}
}
