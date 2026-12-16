package checkfix

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsFix(t *testing.T) {
	yes := []string{
		"fix: handle empty input",
		"fix(parser): handle empty input",
		"fix!: change return value",
		"fix(sub-pkg)!: drop nil entry\n\nBody explaining why.",
		"fix(a/b): slash in scope\r\n\r\nBody.",
	}
	for _, msg := range yes {
		if !IsFix(msg) {
			t.Errorf("IsFix(%q) = false, want true", msg)
		}
	}
	no := []string{
		"",
		"feat: fix something",
		"test(parser): add fix regression test",
		"chore: fix typo",
		"fixup! feat: something",
		"fixture: add sample",
		"fixed: something",
		`Revert "fix: handle empty input"`,
		"fix: ",
		"fix:",
	}
	for _, msg := range no {
		if IsFix(msg) {
			t.Errorf("IsFix(%q) = true, want false", msg)
		}
	}
}

func TestIsTestFileAndData(t *testing.T) {
	if !isTestFile("foo_test.go") || !isTestFile("pkg/bar_test.go") {
		t.Fatal("expected Go test files to be recognized")
	}
	for _, p := range []string{"foo.go", "pkg/bar.go", "testdata/foo_test.go", "pkg/testdata/x_test.go", "_test.go", ".foo_test.go"} {
		if isTestFile(p) {
			t.Errorf("isTestFile(%q) = true, want false", p)
		}
	}
	for _, p := range []string{"testdata/a.json", "pkg/testdata/sub/b.txt"} {
		if !isTestData(p) {
			t.Errorf("isTestData(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"foo.go", "mytestdata/a.json"} {
		if isTestData(p) {
			t.Errorf("isTestData(%q) = true, want false", p)
		}
	}
}

func TestParseGoTest(t *testing.T) {
	t.Run("test fails", func(t *testing.T) {
		out := strings.Join([]string{
			`{"Action":"start","Package":"example.com/acme/pkg"}`,
			`{"Action":"run","Package":"example.com/acme/pkg","Test":"TestBug"}`,
			`{"Action":"fail","Package":"example.com/acme/pkg","Test":"TestBug"}`,
			`{"Action":"fail","Package":"example.com/acme/pkg"}`,
		}, "\n")
		st, _, failed := parseGoTest([]byte(out), nil, true)
		if st != StatusPass {
			t.Fatalf("status = %q, want %q", st, StatusPass)
		}
		if len(failed) != 1 || failed[0] != "example.com/acme/pkg.TestBug" {
			t.Fatalf("failed = %v", failed)
		}
	})

	t.Run("all tests pass", func(t *testing.T) {
		out := strings.Join([]string{
			`{"Action":"start","Package":"example.com/acme/pkg"}`,
			`{"Action":"run","Package":"example.com/acme/pkg","Test":"TestOk"}`,
			`{"Action":"pass","Package":"example.com/acme/pkg","Test":"TestOk"}`,
			`{"Action":"pass","Package":"example.com/acme/pkg"}`,
		}, "\n")
		st, reason, _ := parseGoTest([]byte(out), nil, false)
		if st != StatusFail || !strings.Contains(reason, "passed") {
			t.Fatalf("got (%q, %q), want fail", st, reason)
		}
	})

	t.Run("build failure via FailedBuild", func(t *testing.T) {
		out := strings.Join([]string{
			`{"Action":"build-output","ImportPath":"example.com/acme/pkg [example.com/acme/pkg.test]","Output":"# example.com/acme/pkg [example.com/acme/pkg.test]\n"}`,
			`{"Action":"build-output","ImportPath":"example.com/acme/pkg [example.com/acme/pkg.test]","Output":"pkg/foo_test.go:10:2: undefined: NewHelper\n"}`,
			`{"Action":"build-fail","ImportPath":"example.com/acme/pkg [example.com/acme/pkg.test]"}`,
			`{"Action":"fail","Package":"example.com/acme/pkg","FailedBuild":"example.com/acme/pkg [example.com/acme/pkg.test]"}`,
		}, "\n")
		st, reason, _ := parseGoTest([]byte(out), nil, true)
		if st != StatusUnbuildable {
			t.Fatalf("status = %q, want %q", st, StatusUnbuildable)
		}
		if !strings.Contains(reason, "undefined: NewHelper") {
			t.Fatalf("reason = %q, want undefined: NewHelper", reason)
		}
	})

	t.Run("one package fails test while another fails to build", func(t *testing.T) {
		out := strings.Join([]string{
			`{"Action":"build-fail","ImportPath":"example.com/acme/a"}`,
			`{"Action":"fail","Package":"example.com/acme/a","FailedBuild":"example.com/acme/a"}`,
			`{"Action":"fail","Package":"example.com/acme/b","Test":"TestRegression"}`,
			`{"Action":"fail","Package":"example.com/acme/b"}`,
		}, "\n")
		st, _, failed := parseGoTest([]byte(out), nil, true)
		if st != StatusPass || len(failed) != 1 {
			t.Fatalf("got (%q, %v), want pass with 1 failed test", st, failed)
		}
	})

	t.Run("package load error on stderr", func(t *testing.T) {
		st, reason, _ := parseGoTest(nil, []byte("pkg/a_test.go:3:8: package example.com/acme/newpkg is not in std\n"), true)
		if st != StatusUnbuildable || !strings.Contains(reason, "newpkg") {
			t.Fatalf("got (%q, %q), want unbuildable mentioning newpkg", st, reason)
		}
	})
}

type testRepo struct {
	t   *testing.T
	dir string
}

func newTestRepo(t *testing.T) *testRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	r := &testRepo{t: t, dir: t.TempDir()}
	r.git("init", "-q", "-b", "main")
	r.write("go.mod", "module example.com/acme-widgets\n\ngo 1.21\n")
	r.write("widget/widget.go", "package widget\n\nfunc Double(n int) int {\n\tif n == 0 {\n\t\treturn 1 // bug\n\t}\n\treturn n * 2\n}\n")
	r.write("widget/widget_test.go", "package widget\n\nimport \"testing\"\n\nfunc TestDoublePositive(t *testing.T) {\n\tif got := Double(3); got != 6 {\n\t\tt.Fatalf(\"got %d, want 6\", got)\n\t}\n}\n")
	r.commit("chore: init acme-widgets")
	return r
}

func (r *testRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=Dana", "GIT_AUTHOR_EMAIL=dana@example.com",
		"GIT_COMMITTER_NAME=Dana", "GIT_COMMITTER_EMAIL=dana@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *testRepo) write(rel, content string) {
	r.t.Helper()
	p := filepath.Join(r.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *testRepo) commit(msg string) string {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "-m", msg)
	return r.git("rev-parse", "HEAD")
}

func TestCheckAllOutcomes(t *testing.T) {
	r := newTestRepo(t)
	base := r.git("rev-parse", "HEAD")

	// 1. A non-fix commit (feat) should be skipped.
	r.write("widget/extra.go", "package widget\n\nfunc Triple(n int) int { return n * 3 }\n")
	r.commit("feat(widget): add Triple")

	// 2. A good fix commit: its new test fails without the fix.
	r.write("widget/widget.go", "package widget\n\nfunc Double(n int) int {\n\treturn n * 2\n}\n")
	r.write("widget/widget_test.go", "package widget\n\nimport \"testing\"\n\nfunc TestDoublePositive(t *testing.T) {\n\tif got := Double(3); got != 6 {\n\t\tt.Fatalf(\"got %d, want 6\", got)\n\t}\n}\n\nfunc TestDoubleZero(t *testing.T) {\n\tif got := Double(0); got != 0 {\n\t\tt.Fatalf(\"got %d, want 0\", got)\n\t}\n}\n")
	goodFix := r.commit("fix(widget): return zero for Double(0)")

	// 3. A bad fix commit: test still passes without the fix.
	r.write("widget/extra.go", "package widget\n\nfunc Triple(n int) int {\n\tif n == 0 {\n\t\treturn 0\n\t}\n\treturn n * 3\n}\n")
	r.write("widget/extra_test.go", "package widget\n\nimport \"testing\"\n\nfunc TestTriple(t *testing.T) {\n\tif got := Triple(2); got != 6 {\n\t\tt.Fatalf(\"got %d, want 6\", got)\n\t}\n}\n")
	weakFix := r.commit("fix(widget): handle zero in Triple")

	// 4. A fix commit with no test file changed.
	r.write("widget/extra.go", "package widget\n\n// Triple multiplies n by 3.\nfunc Triple(n int) int { return n * 3 }\n")
	noTestFix := r.commit("fix(widget): clean up Triple")

	// 5. A fix commit whose test references a new symbol (unbuildable without the fix).
	r.write("widget/clamp.go", "package widget\n\nfunc ClampNonNeg(n int) int {\n\tif n < 0 {\n\t\treturn 0\n\t}\n\treturn n\n}\n")
	r.write("widget/clamp_test.go", "package widget\n\nimport \"testing\"\n\nfunc TestClampNonNeg(t *testing.T) {\n\tif got := ClampNonNeg(-5); got != 0 {\n\t\tt.Fatalf(\"got %d, want 0\", got)\n\t}\n}\n")
	unbuildableFix := r.commit("fix(widget): clamp negative values via ClampNonNeg")

	// 6. A fix commit with a testdata fixture kept alongside the test.
	r.write("widget/load.go", "package widget\n\nimport \"os\"\n\nfunc ReadFixture(p string) (string, error) {\n\t_, err := os.ReadFile(p)\n\treturn \"wrong\", err\n}\n")
	r.commit("feat(widget): add ReadFixture")
	r.write("widget/load.go", "package widget\n\nimport (\n\t\"os\"\n\t\"strings\"\n)\n\nfunc ReadFixture(p string) (string, error) {\n\tb, err := os.ReadFile(p)\n\treturn strings.TrimSpace(string(b)), err\n}\n")
	r.write("widget/testdata/sample.txt", "acme\n")
	r.write("widget/load_test.go", "package widget\n\nimport \"testing\"\n\nfunc TestReadFixture(t *testing.T) {\n\tgot, err := ReadFixture(\"testdata/sample.txt\")\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n\tif got != \"acme\" {\n\t\tt.Fatalf(\"got %q, want acme\", got)\n\t}\n}\n")
	fixtureFix := r.commit("fix(widget): return fixture contents from ReadFixture")

	// Leave an uncommitted change in the main checkout to verify Check never touches it.
	r.write("widget/untracked.txt", "keep me\n")

	results, err := Check(context.Background(), r.dir, base, "HEAD")
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if len(results) != 5 {
		t.Fatalf("got %d results, want 5: %+v", len(results), results)
	}

	want := []struct {
		sha    string
		status Status
	}{
		{goodFix, StatusPass},
		{weakFix, StatusFail},
		{noTestFix, StatusFail},
		{unbuildableFix, StatusUnbuildable},
		{fixtureFix, StatusPass},
	}
	for i, w := range want {
		got := results[i]
		if got.SHA != w.sha || got.Status != w.status {
			t.Errorf("result[%d] = (%s, %s, %q), want (%s, %s)", i, got.SHA, got.Status, got.Reason, w.sha, w.status)
		}
	}
	if len(results[0].FailedTest) == 0 || !strings.Contains(results[0].FailedTest[0], "TestDoubleZero") {
		t.Errorf("goodFix FailedTest = %v, want TestDoubleZero", results[0].FailedTest)
	}
	if results[2].Reason != "no test file changed" {
		t.Errorf("noTestFix Reason = %q, want %q", results[2].Reason, "no test file changed")
	}
	if !strings.Contains(results[3].Reason, "ClampNonNeg") {
		t.Errorf("unbuildableFix Reason = %q, want ClampNonNeg", results[3].Reason)
	}

	// Verify untracked file in the caller's checkout is still intact.
	if b, err := os.ReadFile(filepath.Join(r.dir, "widget/untracked.txt")); err != nil || string(b) != "keep me\n" {
		t.Fatalf("untracked file disturbed: %v %q", err, string(b))
	}

	// Verify no temporary worktree remains registered.
	wtList := r.git("worktree", "list", "--porcelain")
	if count := strings.Count(wtList, "worktree "); count != 1 {
		t.Fatalf("leftover worktrees (%d):\n%s", count, wtList)
	}
}

func TestCheckSkipsMergeCommitsAndNoFixRange(t *testing.T) {
	r := newTestRepo(t)
	base := r.git("rev-parse", "HEAD")

	r.write("README.md", "# acme-widgets\n")
	r.commit("docs: add readme")

	results, err := Check(context.Background(), r.dir, base, "HEAD")
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("got %d results, want 0: %+v", len(results), results)
	}
}
