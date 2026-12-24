package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/trust"
	"github.com/tidefox/gh-hyperion/internal/tui"
)

// trustRepo gives the test a home of its own with a yes for dir's repository in it.
func trustRepo(t *testing.T, dir string) {
	t.Helper()
	t.Setenv(home.Env, t.TempDir())
	r, err := trust.Find(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (trust.Store{Dir: os.Getenv(home.Env)}).Add(r); err != nil {
		t.Fatal(err)
	}
}

// untrusted is bareEnv in a home with no yes, where the question is answered with keys.
func untrusted(t *testing.T, keys string) (e *claimEnv, starts *[]bareStarts, opened *[]tui.Options) {
	t.Helper()
	e, starts, opened = bareEnv(t)
	t.Setenv(home.Env, filepath.Join(t.TempDir(), "home"))
	answerTrust(t, keys)
	return e, starts, opened
}

func answerTrust(t *testing.T, keys string) {
	t.Helper()
	old := trustIn
	t.Cleanup(func() { trustIn = old })
	trustIn = strings.NewReader(keys)
}

func trustFile() string { return trust.Store{Dir: os.Getenv(home.Env)}.File() }

func TestUntrustedFolderIsShownAndAsked(t *testing.T) {
	for name, args := range map[string][]string{"hyp": nil, "hyp ui": {"ui"}} {
		t.Run(name, func(t *testing.T) {
			e, _, opened := untrusted(t, "y")
			code, out, errb := hyp(args...)
			if code != 0 || len(*opened) != 1 {
				t.Fatalf("code %d, err %q, opened %d", code, errb, len(*opened))
			}
			a, _, err := loadProject(e.root)
			if err != nil {
				t.Fatal(err)
			}
			root, err := filepath.EvalSymlinks(e.root)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{root, a.Project.Name, a.Project.Board, a.Commands.Verify, "Trust"} {
				if !strings.Contains(out, want) {
					t.Errorf("%q is not shown in:\n%s", want, out)
				}
			}
			st, err := os.Stat(trustFile())
			if err != nil || st.Mode().Perm() != 0o600 {
				t.Fatalf("the yes is not saved with mode 0600: %v %v", st, err)
			}
			// Not asked again.
			answerTrust(t, "")
			code, out, errb = hyp(args...)
			if code != 0 || out != "" || len(*opened) != 2 {
				t.Errorf("code %d, out %q, err %q, opened %d", code, out, errb, len(*opened))
			}
		})
	}
}

func TestAnythingButYesStartsNothingAndSavesNothing(t *testing.T) {
	for _, args := range [][]string{nil, {"ui"}} {
		for name, keys := range map[string]string{"no": "n", "Enter": "\r", "Esc": "\x1b", "Ctrl+C": "\x03", "end of input": ""} {
			t.Run(strings.Join(append([]string{name}, args...), " "), func(t *testing.T) {
				_, starts, opened := untrusted(t, keys)
				code, _, _ := hyp(args...)
				if code != 1 || len(*starts) != 0 || len(*opened) != 0 {
					t.Errorf("code %d, starts %d, opened %d", code, len(*starts), len(*opened))
				}
				if _, err := os.Stat(os.Getenv(home.Env)); !os.IsNotExist(err) {
					t.Errorf("something was saved: %v", err)
				}
			})
		}
	}
}

func TestAChangedOriginIsAskedAgain(t *testing.T) {
	e, _, opened := untrusted(t, "y")
	gitIn(t, e.root, "config", "remote.origin.url", "https://example.com/acme/widgets.git")
	bare(t)
	gitIn(t, e.root, "config", "remote.origin.url", "https://example.com/else/widgets.git")
	answerTrust(t, "n")
	if code, out, _ := hyp(); code != 1 || !strings.Contains(out, "example.com/else/widgets") || len(*opened) != 1 {
		t.Errorf("code %d, opened %d, out %q", code, len(*opened), out)
	}
}

func TestALinkedWorktreeFollowsItsRepository(t *testing.T) {
	e, _, opened := untrusted(t, "y")
	bare(t)
	wt := filepath.Join(t.TempDir(), "acme-lane")
	gitIn(t, e.root, "worktree", "add", "-q", "-b", "acme-lane", wt)
	b, err := os.ReadFile(filepath.Join(e.root, adapter.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, adapter.FileName), b, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(wt)
	answerTrust(t, "")
	if code, out, errb := hyp(); code != 0 || out != "" || len(*opened) != 2 {
		t.Errorf("code %d, out %q, err %q", code, out, errb)
	}
}

func TestATrustFileThatCannotBeParsedIsSaidAndAsked(t *testing.T) {
	_, starts, _ := untrusted(t, "n")
	if err := os.MkdirAll(os.Getenv(home.Env), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trustFile(), []byte("{acme"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb := hyp()
	if code != 1 || len(*starts) != 0 || !strings.Contains(errb, "not trusted") || !strings.Contains(out, "Trust") {
		t.Errorf("code %d, starts %d, out %q, err %q", code, len(*starts), out, errb)
	}
	if b, _ := os.ReadFile(trustFile()); string(b) != "{acme" {
		t.Errorf("a no changed the file: %q", b)
	}
	answerTrust(t, "y")
	bare(t)
	if len(*starts) != 1 {
		t.Errorf("starts %d", len(*starts))
	}
}

func TestAHomeInsideTheCheckoutIsRefused(t *testing.T) {
	e, starts, opened := untrusted(t, "y")
	t.Setenv(home.Env, filepath.Join(e.root, "home"))
	code, _, errb := hyp()
	if code != 1 || len(*starts) != 0 || len(*opened) != 0 || !strings.Contains(errb, home.Env) {
		t.Errorf("code %d, err %q", code, errb)
	}
}

func TestTheQuestionPrintsNoControlCharacters(t *testing.T) {
	a := &adapter.Adapter{}
	a.Project.Name, a.Project.Board = "acme\x1b[2J", "acme\u202e/1"
	a.Commands.Verify = "make test\nrm -rf x\r\x07"
	a.Commands.LaneAllow = []string{"ok\x9b31m"}
	var b strings.Builder
	writeTrustQuestion(&b, a, "/src/acme\x1b]0;x\x07/.hyperion.toml", trust.Repo{Path: "/src/acme\x1b]0;x\x07", Origin: "a\tb\xff"})
	out := b.String()
	for _, r := range out {
		if r != '\n' && (r < 0x20 || (r >= 0x7f && r < 0xa0) || r == '\u202e' || r == '\ufffd') {
			t.Fatalf("%U is printed raw in:\n%q", r, out)
		}
	}
	for _, want := range []string{`make test\nrm -rf x\r\a`, `\u202e`, `\x1b[2J`, `a\tb\xff`} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is missing in:\n%s", want, out)
		}
	}
}
