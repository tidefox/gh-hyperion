package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func setupAttributionRepo(t *testing.T, bot, mergeAuto string) (dir, base string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir = t.TempDir()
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
	base = git("rev-parse", "HEAD")
	git("commit", "-q", "--allow-empty", "-m",
		"feat: add a widget\n\nAssisted-by: claude-code:claude-opus-5-5\nCo-authored-by: Dana <dana@example.com>")
	if mergeAuto != "" {
		toml := "[project]\nboard = \"acme/3\"\n[commands]\nverify = \"true\"\n[attribution]\nhuman_coauthor = \"Dana <dana@example.com>\"\n"
		if mergeAuto != "unset" {
			toml += "[merge]\nauto = \"" + mergeAuto + "\"\n"
		}
		if err := os.WriteFile(filepath.Join(dir, ".hyperion.toml"), []byte(toml), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, base
}

func TestAttributionCheckPRTitleSquash(t *testing.T) {
	const bot = "acme-bot@example.com"
	dir, base := setupAttributionRepo(t, bot, "squash")
	check := func(extra ...string) (int, string, string) {
		var out, errb bytes.Buffer
		args := append([]string{"attribution", "check", "-C", dir, "--bot-email", bot}, extra...)
		code := run(append(args, base, "HEAD"), &out, &errb)
		return code, out.String(), errb.String()
	}

	// Omitting --pr-title keeps checking commits as before.
	if code, out, errb := check(); code != 0 {
		t.Fatalf("without --pr-title: code %d, out %q, err %q", code, out, errb)
	}

	// Good conventional subject <= 256 chars passes.
	for _, good := range []string{
		"feat(widgets): export widgets as CSV",
		"fix!: handle empty row",
		"docs: " + strings.Repeat("a", 250),
	} {
		if code, out, errb := check("--pr-title", good); code != 0 {
			t.Fatalf("--pr-title %q: code %d, out %q, err %q", good, code, out, errb)
		}
	}

	// Bad subjects fail with pr-title reason.
	for name, bad := range map[string]string{
		"empty":            "",
		"not conventional": "Export widgets as CSV",
		"too long":         "docs: " + strings.Repeat("a", 251),
		"trailing period":  "feat: export widgets.",
		"emoji":            "feat: export widgets \U0001F680",
		"shortcode":        "feat: export :rocket: widgets",
		"multiline":        "feat: export widgets\nsecond line",
	} {
		t.Run(name, func(t *testing.T) {
			code, out, errb := check("--pr-title", bad)
			if code != 1 {
				t.Fatalf("code = %d, want 1 (out=%q err=%q)", code, out, errb)
			}
			if !strings.HasPrefix(out, "pr-title: ") {
				t.Fatalf("stdout = %q, want pr-title prefix", out)
			}
		})
	}
}

func TestAttributionCheckPRTitleWithoutMergeAuto(t *testing.T) {
	const bot = "acme-bot@example.com"
	for name, mode := range map[string]string{
		"no adapter":       "",
		"merge.auto unset": "unset",
	} {
		t.Run(name, func(t *testing.T) {
			dir, base := setupAttributionRepo(t, bot, mode)
			check := func(title string) (int, string) {
				var out, errb bytes.Buffer
				args := []string{"attribution", "check", "-C", dir, "--bot-email", bot, "--coauthor", "Dana <dana@example.com>", "--pr-title", title, base, "HEAD"}
				code := run(args, &out, &errb)
				return code, out.String() + errb.String()
			}
			if code, out := check("feat(widgets): add widget"); code != 0 {
				t.Fatalf("good title: code %d, out %q", code, out)
			}
			if code, out := check("Added widgets."); code != 1 || !strings.Contains(out, "pr-title: ") {
				t.Fatalf("bad title: code %d, out %q", code, out)
			}
		})
	}
}

func TestAttributionCheckPRTitleIgnoredForRebaseAndMerge(t *testing.T) {
	const bot = "acme-bot@example.com"
	for _, method := range []string{"rebase", "merge"} {
		t.Run(method, func(t *testing.T) {
			dir, base := setupAttributionRepo(t, bot, method)
			var out, errb bytes.Buffer
			code := run([]string{"attribution", "check", "-C", dir, "--bot-email", bot, "--pr-title", "Not conventional.", base, "HEAD"}, &out, &errb)
			if code != 0 {
				t.Fatalf("method %s should keep per-commit checks unchanged: code %d, out %q, err %q", method, code, out.String(), errb.String())
			}

			// Explicit --merge-method squash overrides the adapter and checks the title.
			out.Reset()
			errb.Reset()
			code = run([]string{"attribution", "check", "-C", dir, "--bot-email", bot, "--merge-method", "squash", "--pr-title", "Not conventional.", base, "HEAD"}, &out, &errb)
			if code != 1 || !strings.Contains(out.String(), "pr-title: ") {
				t.Fatalf("--merge-method squash override: code %d, out %q, err %q", code, out.String(), errb.String())
			}
		})
	}
}

func TestAttributionCheckPRTitleReportsCommitAndTitleFailuresTogether(t *testing.T) {
	const bot = "acme-bot@example.com"
	dir, base := setupAttributionRepo(t, bot, "squash")
	cmd := exec.Command("git", "commit", "-q", "--allow-empty", "-m", "fix: missing trailer")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=Acme Bot", "GIT_AUTHOR_EMAIL="+bot,
		"GIT_COMMITTER_NAME=Acme Bot", "GIT_COMMITTER_EMAIL="+bot)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	var out, errb bytes.Buffer
	code := run([]string{"attribution", "check", "-C", dir, "--bot-email", bot, "--pr-title", "Bad title.", base, "HEAD"}, &out, &errb)
	if code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	if !strings.Contains(out.String(), "no Assisted-by trailer") || !strings.Contains(out.String(), "pr-title: ") {
		t.Fatalf("want both commit and title violations, got %q", out.String())
	}
}

func TestAttributionCheckInvalidMergeMethod(t *testing.T) {
	const bot = "acme-bot@example.com"
	dir, base := setupAttributionRepo(t, bot, "squash")
	var out, errb bytes.Buffer
	code := run([]string{"attribution", "check", "-C", dir, "--bot-email", bot, "--merge-method", "fast-forward", base, "HEAD"}, &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "--merge-method") {
		t.Fatalf("code = %d, err = %q, want 2 naming --merge-method", code, errb.String())
	}
}
