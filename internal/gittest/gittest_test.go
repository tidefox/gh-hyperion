package gittest

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	ClearEnv()
	os.Exit(m.Run())
}

func TestClearEnv(t *testing.T) {
	vars := []string{
		"GIT_DIR",
		"GIT_WORK_TREE",
		"GIT_INDEX_FILE",
		"GIT_COMMON_DIR",
		"GIT_OBJECT_DIRECTORY",
		"GIT_CONFIG_GLOBAL",
		"GIT_AUTHOR_NAME",
	}
	for _, k := range vars {
		t.Setenv(k, "/tmp/should-be-cleared")
	}
	t.Setenv("HYP_GITTEST_KEEP", "keep")

	ClearEnv()

	for _, k := range vars {
		if v, ok := os.LookupEnv(k); ok {
			t.Errorf("%s still set to %q after ClearEnv", k, v)
		}
	}
	if got := os.Getenv("HYP_GITTEST_KEEP"); got != "keep" {
		t.Errorf("non-GIT variable changed: got %q, want %q", got, "keep")
	}
}

// TestEveryGitTestPackageClearsGitEnv checks that every package in the repository whose tests
// invoke git clears inherited GIT_* variables in TestMain before any test runs.
func TestEveryGitTestPackageClearsGitEnv(t *testing.T) {
	root := repoRoot(t)
	pkgFiles := map[string][]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "testdata" || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), "_test.go") {
			dir := filepath.Dir(path)
			pkgFiles[dir] = append(pkgFiles[dir], path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	dirs := make([]string, 0, len(pkgFiles))
	for d := range pkgFiles {
		dirs = append(dirs, d)
	}
	slices.Sort(dirs)

	for _, dir := range dirs {
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, pkg := range inspectTestDir(t, pkgFiles[dir]) {
			if pkg.runsGit && !pkg.clearsInMain {
				t.Errorf("package %s (%s) runs git in tests without calling gittest.ClearEnv() in TestMain", filepath.ToSlash(rel), pkg.name)
			}
		}
	}
}

// TestSentinelRepoUntouchedUnderGitEnv runs representative git-using tests from every
// git-running package with GIT_DIR (and GIT_WORK_TREE / GIT_INDEX_FILE) pointed at a sentinel
// repository and checks that the tests pass and leave the sentinel's config and refs unchanged.
func TestSentinelRepoUntouchedUnderGitEnv(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}

	root := repoRoot(t)
	cases := []struct {
		name  string
		extra func(sentinel string) []string
	}{
		{
			name: "GIT_DIR only",
			extra: func(sentinel string) []string {
				return []string{"GIT_DIR=" + filepath.Join(sentinel, ".git")}
			},
		},
		{
			name: "GIT_DIR, GIT_WORK_TREE and GIT_INDEX_FILE",
			extra: func(sentinel string) []string {
				gitDir := filepath.Join(sentinel, ".git")
				return []string{
					"GIT_DIR=" + gitDir,
					"GIT_WORK_TREE=" + sentinel,
					"GIT_INDEX_FILE=" + filepath.Join(gitDir, "index"),
				}
			},
		},
	}

	pkgs := []string{
		"./cmd/gh-hyperion",
		"./internal/attribution",
		"./internal/checkfix",
		"./internal/lane",
		"./internal/planner",
		"./internal/push",
	}
	pattern := "^(" + strings.Join([]string{
		"TestCommitMsgHookWithoutTheCheck",
		"TestHookWithACommitTemplateCoauthor",
		"TestCheckSkipsMergeCommitsAndNoFixRange",
		"TestCheckClaudeTrustMatchesExactAncestorSymlinkAndWorktree",
		"TestReadTreeListsTheWholeRepositoryAtBase",
		"TestStagePushIgnoresTheLanesConfigAndHooks",
	}, "|") + ")$"

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sentinel := makeSentinelRepo(t)
			cfgPath := filepath.Join(sentinel, ".git", "config")
			cfgBefore, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			refsBefore := runGit(t, sentinel, "show-ref")

			args := append([]string{"test", "-count=1", "-run=" + pattern}, pkgs...)
			cmd := exec.Command("go", args...)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), tc.extra(sentinel)...)
			out, err := cmd.CombinedOutput()

			cfgAfter, rerr := os.ReadFile(cfgPath)
			if rerr != nil {
				t.Fatalf("read sentinel config after tests: %v", rerr)
			}
			refsAfter := runGit(t, sentinel, "show-ref")
			statusAfter := runGit(t, sentinel, "status", "--porcelain")

			if !bytes.Equal(cfgBefore, cfgAfter) {
				t.Errorf("sentinel .git/config changed:\nbefore:\n%s\nafter:\n%s", cfgBefore, cfgAfter)
			}
			if refsBefore != refsAfter {
				t.Errorf("sentinel refs changed:\nbefore:\n%s\nafter:\n%s", refsBefore, refsAfter)
			}
			if statusAfter != "" {
				t.Errorf("sentinel working tree dirtied:\n%s", statusAfter)
			}
			if err != nil {
				t.Fatalf("go %v failed: %v\n%s", args, err, out)
			}
			if strings.Contains(string(out), "no tests to run") {
				t.Fatalf("a sentinel target test was not matched:\n%s", out)
			}
		})
	}
}

func makeSentinelRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "sentinel")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "config", "user.name", "Sentinel")
	runGit(t, dir, "config", "user.email", "sentinel@example.com")
	runGit(t, dir, "commit", "-q", "--allow-empty", "-m", "chore: sentinel")
	return dir
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not find go.mod")
		}
		dir = parent
	}
}

type testPkgInfo struct {
	name         string
	runsGit      bool
	clearsInMain bool
}

func inspectTestDir(t *testing.T, files []string) []testPkgInfo {
	t.Helper()
	fset := token.NewFileSet()
	byPkg := map[string]*testPkgInfo{}
	for _, path := range files {
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		info, ok := byPkg[f.Name.Name]
		if !ok {
			info = &testPkgInfo{name: f.Name.Name}
			byPkg[f.Name.Name] = info
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				if isGitTestCall(node) {
					info.runsGit = true
				}
			case *ast.CompositeLit:
				if sel, ok := node.Type.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "lane" && sel.Sel.Name == "Repo" {
						info.runsGit = true
					}
				}
			case *ast.FuncDecl:
				if node.Name.Name == "TestMain" && node.Recv == nil && node.Body != nil {
					if callsClearEnv(node.Body) {
						info.clearsInMain = true
					}
				}
			}
			return true
		})
	}
	names := make([]string, 0, len(byPkg))
	for name := range byPkg {
		names = append(names, name)
	}
	slices.Sort(names)
	out := make([]testPkgInfo, 0, len(names))
	for _, name := range names {
		out = append(out, *byPkg[name])
	}
	return out
}

func isGitTestCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	switch pkg.Name {
	case "exec":
		switch sel.Sel.Name {
		case "Command", "LookPath":
			return len(call.Args) > 0 && isStringLit(call.Args[0], "git")
		case "CommandContext":
			return len(call.Args) > 1 && isStringLit(call.Args[1], "git")
		}
	case "lane":
		return sel.Sel.Name == "Git"
	case "attribution":
		return sel.Sel.Name == "Log" || sel.Sel.Name == "Unpushed"
	case "agentctx":
		return sel.Sel.Name == "ReadLocalTree" || sel.Sel.Name == "ResolveLocalCommit"
	}
	return false
}

func isStringLit(e ast.Expr, want string) bool {
	lit, ok := e.(*ast.BasicLit)
	return ok && lit.Kind == token.STRING && lit.Value == `"`+want+`"`
}

func callsClearEnv(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fn := call.Fun.(type) {
		case *ast.Ident:
			if fn.Name == "ClearEnv" {
				found = true
			}
		case *ast.SelectorExpr:
			if id, ok := fn.X.(*ast.Ident); ok && id.Name == "gittest" && fn.Sel.Name == "ClearEnv" {
				found = true
			}
		}
		return !found
	})
	return found
}
