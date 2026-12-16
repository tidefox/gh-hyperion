package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestAttributionCheckWarnsOnADuplicatedTrailer(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	const bot = "acme-bot@example.com"
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=Acme Bot", "GIT_AUTHOR_EMAIL="+bot,
			"GIT_COMMITTER_NAME=Acme Bot", "GIT_COMMITTER_EMAIL="+bot)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "chore: start")
	base := git("rev-parse", "HEAD")
	check := func() (int, string) {
		var out, errb bytes.Buffer
		code := run([]string{"attribution", "check", "-C", dir, "--bot-email", bot, "--coauthor", "Dana <dana@example.com>", base, "HEAD"}, &out, &errb)
		return code, out.String() + errb.String()
	}

	git("commit", "-q", "--allow-empty", "-m",
		"feat: add a widget\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-authored-by: Dana <dana@example.com>")
	if code, out := check(); code != 0 || strings.Contains(out, "warning") {
		t.Fatalf("clean commit: code %d, out %q", code, out)
	}

	// A planted duplicate warns but does not fail: the commit still passes the rules.
	git("commit", "-q", "--allow-empty", "-m",
		"fix: a typo\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-authored-by: Dana <dana@example.com>\nAssisted-by: claude-code:claude-opus-5-5")
	dup := git("rev-parse", "HEAD")
	code, out := check()
	want := "warning: " + dup + ": trailer written twice: Assisted-by: claude-code:claude-opus-5-5"
	if code != 0 || !strings.Contains(out, want) || !strings.Contains(out, "attribution: 2 commits ok") {
		t.Fatalf("planted duplicate: code %d, out %q; want exit 0 with %q", code, out, want)
	}
}
