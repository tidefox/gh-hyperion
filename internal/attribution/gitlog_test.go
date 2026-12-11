package attribution

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func as(name, email string) []string {
	return []string{
		"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + email,
		"GIT_COMMITTER_NAME=" + name, "GIT_COMMITTER_EMAIL=" + email,
	}
}

func TestLogAndCheck(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	human := as("Dana", "dana@example.com")
	agent := as("Acme Bot", bot)
	git(t, dir, nil, "init", "-q", "-b", "main")
	git(t, dir, human, "commit", "-q", "--allow-empty", "-m", "chore: start")
	base := git(t, dir, nil, "rev-parse", "HEAD")
	git(t, dir, agent, "commit", "-q", "--allow-empty", "-m",
		"feat: good\n\nBody with a\x1e stray separator.\n\nAssisted-by: claude-code:claude-opus-5-5")
	git(t, dir, agent, "commit", "-q", "--allow-empty", "-m", "feat: missing trailer")
	bad := git(t, dir, nil, "rev-parse", "HEAD")
	git(t, dir, human, "commit", "-q", "--allow-empty", "-m", "fix: human edit")

	commits, err := Log(dir, base, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 3 {
		t.Fatalf("want 3 commits, got %d: %+v", len(commits), commits)
	}
	got := Check(policy(), commits)
	if len(got) != 1 || got[0].SHA != bad {
		t.Fatalf("want one violation on %s, got %+v", bad, got)
	}
}

func TestLogBadRange(t *testing.T) {
	if _, err := Log(t.TempDir(), "nope", "HEAD"); err == nil {
		t.Fatal("want an error outside a repository")
	}
}
