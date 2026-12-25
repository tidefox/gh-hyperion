// Package scripts holds the tests of the shell scripts beside it.
package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/gittest"
)

func TestMain(m *testing.M) {
	gittest.ClearEnv() // an inherited GIT_DIR would point the tests at a real repository
	os.Exit(m.Run())
}

// scrub.sh must read the deny list in the home before the old one, and must still fail when
// there is none: a wrong list, or none, lets a denied word be pushed.
func TestScrubFindsTheDenyList(t *testing.T) {
	script, err := filepath.Abs("scrub.sh")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for _, tool := range []string{"gitleaks", "go"} { // only the deny list is under test
		if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("sprocket\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "a.txt")
	git("commit", "-q", "-m", "chore: start")

	const (
		inHome   = ".hyperion/deny.txt"
		inMoved  = "moved/deny.txt"
		inOld    = ".config/hyperion/deny.txt"
		denies   = "sprocket\n" // a word the repository holds
		harmless = "flywheel\n"
	)
	for name, c := range map[string]struct {
		files map[string]string
		env   []string // HOME/ stands for the user's home
		want  string   // in the output of a failing run; "" for a pass
		says  string   // in the output of a passing run
	}{
		"old alone":                  {files: map[string]string{inOld: harmless}},
		"old alone is read":          {files: map[string]string{inOld: denies}, want: "denied word"},
		"home alone":                 {files: map[string]string{inHome: harmless}},
		"home before old":            {files: map[string]string{inHome: denies, inOld: harmless}, want: "denied word"},
		"a home without a list":      {files: map[string]string{".hyperion/app-id": "1", inOld: denies}, want: "denied word"},
		"an empty list in the home":  {files: map[string]string{inHome: "# none\n", inOld: harmless}, want: "is empty"},
		"neither":                    {want: "no deny list"},
		"HYPERION_HOME":              {files: map[string]string{inMoved: denies, inHome: harmless}, env: []string{"HYPERION_HOME=HOME/moved"}, want: "denied word"},
		"a relative HYPERION_HOME":   {files: map[string]string{inOld: harmless}, env: []string{"HYPERION_HOME=moved"}, want: "absolute path"},
		"HYPERION_DENY is all there": {files: map[string]string{inHome: harmless}, env: []string{"HYPERION_DENY=HOME/none.txt"}, want: "no deny list"},
		// hyp push checks the list on the host; a sandbox never shows it.
		"in a sandbox":        {env: []string{"HYPERION_SANDBOX=bubblewrap"}, says: "left to hyp push"},
		"in no other sandbox": {env: []string{"HYPERION_SANDBOX=other"}, want: "no deny list"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			for file, body := range c.files {
				p := filepath.Join(home, file)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("bash", script)
			cmd.Dir = repo
			cmd.Env = []string{"HOME=" + home, "PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "SCRUB_BASE=HEAD"}
			for _, e := range c.env {
				cmd.Env = append(cmd.Env, strings.Replace(e, "HOME/", home+"/", 1))
			}
			out, err := cmd.CombinedOutput()
			switch {
			case !strings.Contains(string(out), c.says):
				t.Errorf("want output saying %q:\n%s", c.says, out)
			case c.want == "" && err != nil:
				t.Errorf("scrub.sh failed: %v\n%s", err, out)
			case c.want != "" && (err == nil || !strings.Contains(string(out), c.want)):
				t.Errorf("want a failure saying %q, got %v\n%s", c.want, err, out)
			}
		})
	}
}
