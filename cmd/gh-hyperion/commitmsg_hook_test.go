package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommitsCheckMsg(t *testing.T) {
	write := func(s string) string {
		p := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
		os.WriteFile(p, []byte(s), 0o644)
		return p
	}
	long := "feat: " + strings.Repeat("a", 251) // 257 characters
	for name, c := range map[string]struct {
		msg  string
		code int
		out  string
	}{
		"good":                  {"feat: add a widget\n\nBody.\n", 0, ""},
		"editor comments":       {"\nfix: tidy\n\n# Please enter the commit message\n# :sparkles: not part of it\n", 0, ""},
		"long":                  {long + "\n", 1, "257 characters, at most 256"},
		"not conventional":      {"Add a widget\n", 1, "<type>(<scope>)"},
		"no blank line":         {"feat: add\nbody\n", 1, "blank line"},
		"emoji in the body":     {"feat: add\n\nok \U0001F680\n", 1, "emoji"},
		"nothing but a comment": {"# only a comment\n", 1, "empty subject"},
	} {
		var out, errb bytes.Buffer
		code := run([]string{"commits", "check-msg", write(c.msg)}, &out, &errb)
		if code != c.code || !strings.Contains(out.String(), c.out) {
			t.Errorf("%s: code %d, out %q; want code %d, out containing %q", name, code, out.String(), c.code, c.out)
		}
	}
	var out, errb bytes.Buffer
	if code := run([]string{"commits", "check-msg", filepath.Join(t.TempDir(), "missing")}, &out, &errb); code != 2 {
		t.Errorf("missing file: code %d, want 2", code)
	}
	if code := run([]string{"commits", "check-msg"}, &out, &errb); code != 2 {
		t.Errorf("no file: code %d, want 2", code)
	}
}

// hookRepo is a repository whose commit-msg hook is scripts/commit-msg with a built hyp, and
// whose commits are by a listed bot in a lane.
func hookRepo(t *testing.T, hyp string) (dir string, git func(args ...string) (string, error)) {
	t.Helper()
	script, err := filepath.Abs("../../scripts/commit-msg")
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	hooks := filepath.Join(dir, ".hooks")
	os.MkdirAll(hooks, 0o755)
	os.MkdirAll(filepath.Join(dir, ".github"), 0o755)
	if err := os.Symlink(script, filepath.Join(hooks, "commit-msg")); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, ".github", "hyperion-bots.txt"), []byte("acme-bot@example.com\n"), 0o644)
	git = func(args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=Acme Bot", "GIT_AUTHOR_EMAIL=acme-bot@example.com",
			"GIT_COMMITTER_NAME=Acme Bot", "GIT_COMMITTER_EMAIL=acme-bot@example.com",
			"HYPERION_HARNESS=claude-code", "HYPERION_MODEL=claude-opus-5-5", "HYPERION_HYP="+hyp)
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"config", "core.hooksPath", hooks}} {
		if out, err := git(a...); err != nil {
			t.Fatalf("git %v: %v\n%s", a, err, out)
		}
	}
	return dir, git
}

func TestCommitMsgHookChecksTheForm(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	// The hook stamps a Co-authored-by from the caller's environment; this test expects none.
	t.Setenv("HYPERION_HUMAN_COAUTHOR", "")
	hyp := filepath.Join(t.TempDir(), "hyp")
	if out, err := exec.Command("go", "build", "-o", hyp, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	_, git := hookRepo(t, hyp)
	last := func() string { out, _ := git("log", "-1", "--format=%B"); return out }
	commit := func(args ...string) (string, error) {
		return git(append([]string{"commit", "-q", "--allow-empty"}, args...)...)
	}
	mustCommit := func(args ...string) {
		t.Helper()
		if out, err := commit(args...); err != nil {
			t.Fatalf("git commit %v: %v\n%s", args, err, out)
		}
	}
	refused := func(what, want string, args ...string) {
		t.Helper()
		out, err := commit(args...)
		if err == nil {
			t.Fatalf("%s: commit succeeded", what)
		}
		if !strings.Contains(out, want) || !strings.Contains(out, "at most 256 characters") {
			t.Fatalf("%s: refusal lacks the reason %q:\n%s", what, want, out)
		}
	}

	// A short subject passes and is stamped, as before.
	mustCommit("-m", "feat: add a widget")
	if got, want := last(), "feat: add a widget\n\nAssisted-by: claude-code:claude-opus-5-5"; got != want {
		t.Fatalf("stamped message:\n%s\nwant:\n%s", got, want)
	}

	// A subject of 257 and one of 269 characters, as built from a long issue title, are refused.
	refused("257", "257 characters", "-m", "feat: "+strings.Repeat("a", 251))
	refused("269", "269 characters", "-m", "feat(lane): "+strings.Repeat("a", 257))
	if got := last(); !strings.HasPrefix(got, "feat: add a widget") {
		t.Fatalf("a refused commit moved HEAD:\n%s", got)
	}
	// So is a subject that is not conventional.
	out, err := commit("-m", "Add a widget")
	if err == nil || !strings.Contains(out, "<type>(<scope>)") {
		t.Fatalf("non-conventional subject: err %v\n%s", err, out)
	}

	// An amend is checked, and a good one is stamped once.
	refused("amend", "257 characters", "--amend", "-m", "feat: "+strings.Repeat("b", 251))
	mustCommit("--amend", "-m", "feat: add a widget\n\nBody.\n\n"+last())
	if got := last(); strings.Count(got, "Assisted-by:") != 1 || !strings.Contains(got, "Body.") {
		t.Fatalf("amend:\n%s", got)
	}

	// A merge in progress is not checked: git wrote its subject, and `commits check` skips
	// merges.
	git("switch", "-q", "-c", "side")
	mustCommit("-m", "fix: on the side")
	git("switch", "-q", "main")
	mustCommit("-m", "fix: on main")
	long := "Merge branch 'side' into main with a long description that runs well past the limit"
	if out, err := git("merge", "-q", "--no-ff", "-m", long, "side"); err != nil {
		t.Fatalf("merge refused: %v\n%s", err, out)
	}
	if got := last(); !strings.HasPrefix(got, long) {
		t.Fatalf("merge message:\n%s", got)
	}
	// The exemption ends with the merge.
	refused("after the merge", "257 characters", "-m", "feat: "+strings.Repeat("c", 251))
}

func TestCommitMsgHookWithoutTheCheck(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	long := "feat: " + strings.Repeat("a", 260)
	// No hyp named: the hook only stamps, as before.
	_, git := hookRepo(t, "")
	if out, err := git("commit", "-q", "--allow-empty", "-m", long); err != nil {
		t.Fatalf("commit with no HYPERION_HYP: %v\n%s", err, out)
	}
	// A hyp that cannot run is reported and skipped: the check at push holds.
	_, git = hookRepo(t, filepath.Join(t.TempDir(), "missing"))
	out, err := git("commit", "-q", "--allow-empty", "-m", long)
	if err != nil || !strings.Contains(out, "could not run the form check") {
		t.Fatalf("missing hyp: err %v\n%s", err, out)
	}
}
