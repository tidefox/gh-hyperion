package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

// A list that is set, or there, and cannot be read refuses the push; a host with none pushes.
func TestPushNeedsAReadableDenyList(t *testing.T) {
	for name, c := range map[string]struct {
		list func(t *testing.T)
		want string // in stderr; "" for a push
	}{
		"none": {list: func(t *testing.T) {}},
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
			t.Setenv("HYPERION_DENY", "")
			c.list(t)
			var out, errb bytes.Buffer
			code := run([]string{"push", "-C", lane}, &out, &errb)
			switch {
			case c.want == "" && code != 0:
				t.Errorf("code %d, %s", code, &errb)
			case c.want != "" && (code != 1 || !strings.Contains(errb.String(), c.want) || api.created != nil):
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
