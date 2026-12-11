package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRunUsage(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"attribution"},
		{"attribution", "check", "--bot-email", "a@example.com", "onlybase"},
		{"attribution", "check", "base", "head"}, // no bots
		{"commits"},
		{"commits", "check", "onlybase"},
	} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("run(%q) = %d, want 2", args, code)
		}
	}
}

func TestCommitsCheck(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=Dana", "GIT_AUTHOR_EMAIL=dana@example.com",
			"GIT_COMMITTER_NAME=Dana", "GIT_COMMITTER_EMAIL=dana@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "chore: start")
	base := git("rev-parse", "HEAD")
	git("commit", "-q", "--allow-empty", "-m", "feat: add a widget")

	var out, errb bytes.Buffer
	if code := run([]string{"commits", "check", "-C", dir, base, "HEAD"}, &out, &errb); code != 0 {
		t.Fatalf("good range: code %d, out %q, err %q", code, out.String(), errb.String())
	}

	git("commit", "-q", "--allow-empty", "-m", "Added stuff.")
	bad := git("rev-parse", "HEAD")
	out.Reset()
	if code := run([]string{"commits", "check", "-C", dir, base, "HEAD"}, &out, &errb); code != 1 {
		t.Fatalf("bad range: code %d, want 1", code)
	}
	if !strings.HasPrefix(out.String(), bad+": ") {
		t.Fatalf("output %q does not name %s", out.String(), bad)
	}
}

func TestReadList(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bots")
	os.WriteFile(p, []byte("# bots\nacme-bot@example.com\n\n  other@example.com # second\n"), 0o600)
	got, err := readList(p)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"acme-bot@example.com", "other@example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
