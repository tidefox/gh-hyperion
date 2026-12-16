package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommitsCheckFixUsage(t *testing.T) {
	for _, args := range [][]string{
		{"commits", "check-fix"},
		{"commits", "check-fix", "onlybase"},
		{"commits", "check-fix", "a", "b", "c"},
		{"commits", "check-fix", "--unknown", "a", "b"},
	} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("run(%q) = %d, want 2 (err=%q)", args, code, errb.String())
		}
	}
}

func TestCommitsCheckFixCLI(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}

	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=Dana", "GIT_AUTHOR_EMAIL=dana@example.com",
			"GIT_COMMITTER_NAME=Dana", "GIT_COMMITTER_EMAIL=dana@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(msg string) string {
		t.Helper()
		git("add", "-A")
		git("commit", "-q", "-m", msg)
		return git("rev-parse", "HEAD")
	}

	git("init", "-q", "-b", "main")
	write("go.mod", "module example.com/acme-widgets\n\ngo 1.21\n")
	write("calc/calc.go", "package calc\n\nfunc Abs(n int) int {\n\tif n < 0 {\n\t\treturn n // bug: forgot negation\n\t}\n\treturn n\n}\n")
	write("calc/calc_test.go", "package calc\n\nimport \"testing\"\n\nfunc TestAbsPositive(t *testing.T) {\n\tif got := Abs(4); got != 4 {\n\t\tt.Fatalf(\"got %d, want 4\", got)\n\t}\n}\n")
	base := commit("chore: start")

	// 1. Passing fix commit: new test fails without the fix.
	write("calc/calc.go", "package calc\n\nfunc Abs(n int) int {\n\tif n < 0 {\n\t\treturn -n\n\t}\n\treturn n\n}\n")
	write("calc/calc_test.go", "package calc\n\nimport \"testing\"\n\nfunc TestAbsNegative(t *testing.T) {\n\tif got := Abs(-4); got != 4 {\n\t\tt.Fatalf(\"got %d, want 4\", got)\n\t}\n}\n")
	goodFix := commit("fix(calc): negate negative inputs in Abs")

	var out, errb bytes.Buffer
	if code := run([]string{"commits", "check-fix", base, goodFix, "-C", dir}, &out, &errb); code != 0 {
		t.Fatalf("good fix: code %d, want 0 (out=%q err=%q)", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), "1 fix commits ok") {
		t.Errorf("good fix stdout = %q", out.String())
	}

	// 2. Unbuildable fix commit (new symbol): reported, exit 0.
	write("calc/sign.go", "package calc\n\nfunc Sign(n int) int {\n\tif n < 0 {\n\t\treturn -1\n\t}\n\treturn 1\n}\n")
	write("calc/sign_test.go", "package calc\n\nimport \"testing\"\n\nfunc TestSign(t *testing.T) {\n\tif got := Sign(-2); got != -1 {\n\t\tt.Fatalf(\"got %d, want -1\", got)\n\t}\n}\n")
	unbuildable := commit("fix(calc): add Sign helper")

	out.Reset()
	errb.Reset()
	if code := run([]string{"commits", "check-fix", "-C", dir, base, unbuildable}, &out, &errb); code != 0 {
		t.Fatalf("unbuildable fix: code %d, want 0 (out=%q err=%q)", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), unbuildable+": cannot build without the fix") {
		t.Errorf("unbuildable stdout = %q, want it to report %s", out.String(), unbuildable)
	}

	// 3. Failing fix commit: tests pass without the fix.
	// Also verify HYPERION_* from the caller does not leak into go test (if it leaked,
	// TestAbsZero would fail and check-fix would wrongly pass with exit 0).
	t.Setenv("HYPERION_MODEL", "should-not-leak")
	write("calc/calc.go", "package calc\n\n// Abs returns the absolute value of n.\nfunc Abs(n int) int {\n\tif n < 0 {\n\t\treturn -n\n\t}\n\treturn n\n}\n")
	write("calc/calc_test.go", "package calc\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestAbsZero(t *testing.T) {\n\tif v := os.Getenv(\"HYPERION_MODEL\"); v != \"\" {\n\t\tt.Fatalf(\"HYPERION_MODEL leaked: %q\", v)\n\t}\n\tif got := Abs(0); got != 0 {\n\t\tt.Fatalf(\"got %d, want 0\", got)\n\t}\n}\n")
	weakFix := commit("fix(calc): handle zero in Abs")

	out.Reset()
	errb.Reset()
	if code := run([]string{"commits", "check-fix", "-C", dir, unbuildable, weakFix}, &out, &errb); code != 1 {
		t.Fatalf("weak fix: code %d, want 1 (out=%q err=%q)", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), weakFix+": tests passed without the fix") {
		t.Errorf("weak fix stdout = %q, want it to name %s", out.String(), weakFix)
	}

	// 4. Failing fix commit: no test file changed.
	write("calc/calc.go", "package calc\n\n// Abs returns |n|.\nfunc Abs(n int) int {\n\tif n < 0 {\n\t\treturn -n\n\t}\n\treturn n\n}\n")
	noTestFix := commit("fix(calc): tweak comment")

	out.Reset()
	errb.Reset()
	if code := run([]string{"commits", "check-fix", "-C", dir, weakFix, noTestFix}, &out, &errb); code != 1 {
		t.Fatalf("no-test fix: code %d, want 1 (out=%q err=%q)", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), noTestFix+": no test file changed") {
		t.Errorf("no-test fix stdout = %q, want it to name %s", out.String(), noTestFix)
	}

	// Ensure no temporary worktrees were left behind.
	if wt := git("worktree", "list", "--porcelain"); strings.Count(wt, "worktree ") != 1 {
		t.Fatalf("leftover worktrees:\n%s", wt)
	}
}
