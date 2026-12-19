package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// mergedRepo makes a repository whose HEAD is a squash-shaped commit by a bot, with message.
func mergedRepo(t *testing.T, bot, message string) string {
	t.Helper()
	dir, _ := setupAttributionRepo(t, bot, "squash")
	toml := "[project]\nboard = \"acme/3\"\n[commands]\nverify = \"true\"\n[attribution]\nbots = [\"" + bot + "\"]\n[merge]\nauto = \"squash\"\n"
	if err := os.WriteFile(dir+"/.hyperion.toml", []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "commit", "-q", "--allow-empty", "-m", message)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=Acme Bot", "GIT_AUTHOR_EMAIL="+bot, "GIT_COMMITTER_NAME=Acme Bot", "GIT_COMMITTER_EMAIL="+bot)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	return dir
}

func TestAttributionCheckMergedReportsASquashWithoutTrailer(t *testing.T) {
	const bot = "acme-bot@example.com"
	cases := []struct {
		name, msg string
		code      int
		want      string
	}{
		{"one final block", "feat: a widget (#9)\n\nAssisted-by: claude-code:model-x\n", 0, "ok"},
		{"no trailer", "feat: a widget (#9)\n", 1, "no Assisted-by trailer"},
		{"github block after it", "feat: a widget (#9)\n\nAssisted-by: claude-code:model-x\n\nCo-authored-by: Acme Bot <acme-bot@example.com>\n", 1, "earlier paragraph"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := mergedRepo(t, bot, tc.msg)
			var out, errb bytes.Buffer
			code := run([]string{"attribution", "check", "-C", dir, "--merged", "HEAD"}, &out, &errb)
			if code != tc.code || !strings.Contains(out.String(), tc.want) {
				t.Fatalf("code %d (want %d), out %q, err %q; want %q in output", code, tc.code, out.String(), errb.String(), tc.want)
			}
		})
	}
}

func TestAttributionCheckMergedTakesNoRange(t *testing.T) {
	const bot = "acme-bot@example.com"
	dir := mergedRepo(t, bot, "feat: a widget (#9)\n\nAssisted-by: claude-code:model-x\n")
	var out, errb bytes.Buffer
	if code := run([]string{"attribution", "check", "-C", dir, "--merged", "HEAD", "HEAD~1", "HEAD"}, &out, &errb); code != 2 {
		t.Fatalf("code %d, want 2 for --merged with a range; out %q err %q", code, out.String(), errb.String())
	}
}
