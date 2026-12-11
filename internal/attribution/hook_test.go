package attribution

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// hookRepo makes a repository whose commit-msg hook is scripts/commit-msg and whose bots
// file lists the test bot.
func hookRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	hook, err := filepath.Abs("../../scripts/commit-msg")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	hooks := filepath.Join(dir, ".hooks")
	if err := os.MkdirAll(filepath.Join(dir, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(hook, filepath.Join(hooks, "commit-msg")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".github", "hyperion-bots.txt"), []byte("# bots\n"+bot+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, nil, "init", "-q", "-b", "main")
	git(t, dir, nil, "config", "core.hooksPath", hooks)
	return dir
}

func lane(extra ...string) []string {
	return append([]string{"HYPERION_HARNESS=claude-code", "HYPERION_MODEL=claude-opus-5-5"}, extra...)
}

var noLane = []string{"HYPERION_HARNESS=", "HYPERION_MODEL=", "HYPERION_HUMAN_COAUTHOR="}

func lastMessage(t *testing.T, dir string) string {
	return git(t, dir, nil, "log", "-1", "--format=%B")
}

func TestHookStampsBotCommit(t *testing.T) {
	dir := hookRepo(t)
	env := append(append(as("Acme Bot", bot), noLane...), lane()...)
	git(t, dir, env, "commit", "-q", "--allow-empty", "-m", "feat: add widget\n\nBody.")
	msg := lastMessage(t, dir)
	if !strings.HasSuffix(msg, "Body.\n\nAssisted-by: claude-code:claude-opus-5-5") {
		t.Fatalf("not stamped as a trailer:\n%s", msg)
	}
	if v := Check(policy(), []Commit{{SHA: "x", AuthorEmail: bot, Message: msg}}); len(v) != 0 {
		t.Fatalf("stamped commit fails the check: %+v", v)
	}

	git(t, dir, env, "commit", "-q", "--amend", "--allow-empty", "-m", msg)
	if n := strings.Count(lastMessage(t, dir), "Assisted-by:"); n != 1 {
		t.Fatalf("amend left %d Assisted-by lines, want 1", n)
	}
}

func TestHookAddsHumanCoauthor(t *testing.T) {
	dir := hookRepo(t)
	env := append(append(as("Acme Bot", bot), noLane...), lane("HYPERION_HUMAN_COAUTHOR=Dana <dana@example.com>")...)
	git(t, dir, env, "commit", "-q", "--allow-empty", "-m", "feat: add widget")
	want := "feat: add widget\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-authored-by: Dana <dana@example.com>"
	if got := lastMessage(t, dir); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestHookLeavesOthersAlone(t *testing.T) {
	for name, env := range map[string][]string{
		"human in a lane":    append(append(as("Dana", "dana@example.com"), noLane...), lane()...),
		"bot outside a lane": append(as("Acme Bot", bot), noLane...),
	} {
		t.Run(name, func(t *testing.T) {
			dir := hookRepo(t)
			git(t, dir, env, "commit", "-q", "--allow-empty", "-m", "fix: typo")
			if got := lastMessage(t, dir); got != "fix: typo" {
				t.Fatalf("message changed:\n%s", got)
			}
		})
	}
}

func TestHookRejectsBadModel(t *testing.T) {
	dir := hookRepo(t)
	cmd := exec.Command("git", "commit", "-q", "--allow-empty", "-m", "feat: x")
	cmd.Dir = dir
	cmd.Env = append(append(append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null"),
		as("Acme Bot", bot)...), "HYPERION_HARNESS=claude-code", "HYPERION_MODEL=opus 5")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("commit with a bad model succeeded:\n%s", out)
	}
}
