// Package checkfix checks that each fix commit's tests fail without its fix.
//
// For every non-merge commit in base..head whose conventional-commit type is "fix",
// Check checks out the commit in a temporary worktree, restores its non-test files to
// their state in the commit's parent, and runs `go test` on the Go packages the commit
// touched. At least one test must fail. A commit with no test file changed, or whose
// tests pass without the fix, fails the check. A commit that cannot be built without
// the fix (for example, because its test references a new symbol) is reported rather
// than failed.
package checkfix

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/cmdenv"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
)

// Status is the verdict for one fix commit.
type Status string

const (
	// StatusPass means at least one test failed without the fix.
	StatusPass Status = "pass"
	// StatusFail means no test file changed, or all touched package tests passed without the fix.
	StatusFail Status = "fail"
	// StatusUnbuildable means the touched packages could not be built without the fix.
	StatusUnbuildable Status = "unbuildable"
)

// Result is the outcome of checking one fix commit.
type Result struct {
	SHA        string
	Subject    string
	Status     Status
	Reason     string   // why it failed or could not build
	Packages   []string // Go packages tested, if any
	FailedTest []string // failing test names when Status == StatusPass
}

// fixSubject matches a conventional-commit subject whose type is "fix", with an optional
// scope and breaking-change mark ("fix: ...", "fix(scope): ...", "fix!: ...").
var fixSubject = regexp.MustCompile(`^fix(\([^)\r\n]+\))?!?: \S`)

// IsFix reports whether commit message msg has the conventional-commit type "fix".
func IsFix(msg string) bool {
	return fixSubject.MatchString(Subject(msg))
}

// Subject returns the first line of commit message msg.
func Subject(msg string) string {
	s, _, _ := strings.Cut(strings.ReplaceAll(msg, "\r\n", "\n"), "\n")
	return strings.TrimSpace(s)
}

type commit struct {
	sha     string
	parent  string // first parent SHA, empty for a root commit
	subject string
}

type fileChange struct {
	status string // single-letter git diff-tree status with --no-renames (A, M, D, T, ...)
	path   string // slash-separated path relative to the repository root
}

// Check inspects every non-merge fix commit in base..head in the git repository at dir.
// It uses a temporary worktree when any fix commit needs tests run, and always removes it.
func Check(ctx context.Context, dir, base, head string) ([]Result, error) {
	repoRootBytes, err := gitBytes(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	repoRoot := strings.TrimSpace(string(repoRootBytes))

	commits, err := logFixCommits(ctx, repoRoot, base, head)
	if err != nil {
		return nil, err
	}
	if len(commits) == 0 {
		return nil, nil
	}

	// Collect each fix commit's diff against its parent before creating a worktree,
	// so commits with no test file changed fail immediately without a checkout.
	type planned struct {
		c       commit
		changes []fileChange
		preset  *Result // set when decided without running tests
	}
	plan := make([]planned, len(commits))
	needWorktree := ""
	for i, c := range commits {
		p := planned{c: c}
		if c.parent == "" {
			r := Result{
				SHA:     c.sha,
				Subject: c.subject,
				Status:  StatusUnbuildable,
				Reason:  "root commit has no parent",
			}
			p.preset = &r
			plan[i] = p
			continue
		}
		changes, err := diffTree(ctx, repoRoot, c.parent, c.sha)
		if err != nil {
			return nil, err
		}
		p.changes = changes
		if !hasChangedTestFile(changes) {
			r := Result{
				SHA:     c.sha,
				Subject: c.subject,
				Status:  StatusFail,
				Reason:  "no test file changed",
			}
			p.preset = &r
		} else if needWorktree == "" {
			needWorktree = c.sha
		}
		plan[i] = p
	}

	var wt string
	if needWorktree != "" {
		tmpDir, err := os.MkdirTemp("", "hyperion-check-fix-*")
		if err != nil {
			return nil, fmt.Errorf("create temp dir: %w", err)
		}
		wt = filepath.Join(tmpDir, "wt")
		if _, err := gitBytes(ctx, repoRoot, "-c", "core.hooksPath=/dev/null",
			"worktree", "add", "--detach", "--quiet", wt, needWorktree); err != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, err
		}
		defer func() {
			cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, _ = gitBytes(cleanCtx, repoRoot, "worktree", "remove", "--force", wt)
			_ = os.RemoveAll(tmpDir)
			_, _ = gitBytes(cleanCtx, repoRoot, "worktree", "prune")
		}()
	}

	results := make([]Result, 0, len(plan))
	for _, p := range plan {
		if p.preset != nil {
			results = append(results, *p.preset)
			continue
		}
		r, err := checkOne(ctx, wt, p.c, p.changes)
		if err != nil {
			return nil, err
		}
		results = append(results, r)
	}
	return results, nil
}

func checkOne(ctx context.Context, wt string, c commit, changes []fileChange) (Result, error) {
	if _, err := gitBytes(ctx, wt, "-c", "core.hooksPath=/dev/null",
		"checkout", "--detach", "--force", "--quiet", c.sha); err != nil {
		return Result{}, err
	}
	if _, err := gitBytes(ctx, wt, "clean", "-fdx", "-q"); err != nil {
		return Result{}, err
	}
	if err := restoreNonTestFiles(ctx, wt, c.parent, changes); err != nil {
		return Result{}, err
	}

	pkgDirs := touchedGoDirs(wt, changes)
	if len(pkgDirs) == 0 {
		return Result{
			SHA:     c.sha,
			Subject: c.subject,
			Status:  StatusFail,
			Reason:  "no Go packages to test",
		}, nil
	}

	groups := groupByModule(wt, pkgDirs)
	var allPkgs []string
	for _, g := range groups {
		allPkgs = append(allPkgs, g.pkgs...)
	}

	var unbuildableReason string
	for _, g := range groups {
		status, reason, failedTests, err := runGoTest(ctx, g.modDir, g.pkgs)
		if err != nil {
			return Result{}, err
		}
		switch status {
		case StatusPass:
			return Result{
				SHA:        c.sha,
				Subject:    c.subject,
				Status:     StatusPass,
				Packages:   allPkgs,
				FailedTest: failedTests,
			}, nil
		case StatusUnbuildable:
			if unbuildableReason == "" {
				unbuildableReason = reason
			}
		}
	}
	if unbuildableReason != "" {
		return Result{
			SHA:      c.sha,
			Subject:  c.subject,
			Status:   StatusUnbuildable,
			Reason:   unbuildableReason,
			Packages: allPkgs,
		}, nil
	}
	return Result{
		SHA:      c.sha,
		Subject:  c.subject,
		Status:   StatusFail,
		Reason:   "tests passed without the fix",
		Packages: allPkgs,
	}, nil
}

// restoreNonTestFiles reverts every non-test, non-testdata file touched by the commit
// back to its state in parent: files added in the commit are removed, and files that
// existed in parent (modified, deleted, type-changed) are checked out from parent.
func restoreNonTestFiles(ctx context.Context, wt, parent string, changes []fileChange) error {
	var restore []string
	for _, ch := range changes {
		if isTestFile(ch.path) || isTestData(ch.path) {
			continue
		}
		if ch.status == "A" {
			if err := os.Remove(filepath.Join(wt, filepath.FromSlash(ch.path))); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("remove added non-test file %s: %w", ch.path, err)
			}
			continue
		}
		if ch.status == "T" {
			_ = os.Remove(filepath.Join(wt, filepath.FromSlash(ch.path)))
		}
		restore = append(restore, ch.path)
	}
	// Chunk git checkout calls to stay well under argv limits on large commits.
	const chunkSize = 200
	for i := 0; i < len(restore); i += chunkSize {
		end := i + chunkSize
		if end > len(restore) {
			end = len(restore)
		}
		args := make([]string, 0, 5+(end-i))
		args = append(args, "-c", "core.hooksPath=/dev/null", "checkout", parent, "--")
		args = append(args, restore[i:end]...)
		if _, err := gitBytes(ctx, wt, args...); err != nil {
			return err
		}
	}
	return nil
}

// isTestData reports whether slash-separated path p lies inside a Go testdata directory.
func isTestData(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == "testdata" {
			return true
		}
	}
	return false
}

// isTestFile reports whether slash-separated path p is a Go test file outside testdata.
func isTestFile(p string) bool {
	if isTestData(p) {
		return false
	}
	base := path.Base(p)
	return strings.HasSuffix(base, "_test.go") && !strings.HasPrefix(base, ".") && !strings.HasPrefix(base, "_")
}

func hasChangedTestFile(changes []fileChange) bool {
	for _, ch := range changes {
		if isTestFile(ch.path) && ch.status != "D" {
			return true
		}
	}
	return false
}

// touchedGoDirs returns sorted repository-relative directories touched by changes (excluding
// testdata) that currently contain at least one Go source file in wt.
func touchedGoDirs(wt string, changes []fileChange) []string {
	seen := map[string]bool{}
	var dirs []string
	for _, ch := range changes {
		if isTestData(ch.path) {
			continue
		}
		d := path.Dir(ch.path)
		if seen[d] {
			continue
		}
		seen[d] = true
		if hasGoFiles(filepath.Join(wt, filepath.FromSlash(d))) {
			dirs = append(dirs, d)
		}
	}
	sort.Strings(dirs)
	return dirs
}

func hasGoFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".go") && !strings.HasPrefix(name, ".") && !strings.HasPrefix(name, "_") {
			return true
		}
	}
	return false
}

type moduleGroup struct {
	modDir string
	pkgs   []string
}

// groupByModule groups repository-relative package directories by their nearest enclosing
// go.mod directory within wt (falling back to wt when no go.mod exists).
func groupByModule(wt string, dirs []string) []moduleGroup {
	byMod := map[string][]string{}
	for _, d := range dirs {
		abs := filepath.Join(wt, filepath.FromSlash(d))
		modDir := findModuleDir(wt, abs)
		rel, err := filepath.Rel(modDir, abs)
		if err != nil {
			rel = d
		}
		rel = filepath.ToSlash(rel)
		pkg := "."
		if rel != "." {
			pkg = "./" + rel
		}
		byMod[modDir] = append(byMod[modDir], pkg)
	}
	modDirs := make([]string, 0, len(byMod))
	for m := range byMod {
		modDirs = append(modDirs, m)
	}
	sort.Strings(modDirs)
	out := make([]moduleGroup, 0, len(modDirs))
	for _, m := range modDirs {
		pkgs := byMod[m]
		sort.Strings(pkgs)
		out = append(out, moduleGroup{modDir: m, pkgs: pkgs})
	}
	return out
}

func findModuleDir(wt, absDir string) string {
	wtClean := filepath.Clean(wt)
	cur := filepath.Clean(absDir)
	for {
		if _, err := os.Stat(filepath.Join(cur, "go.mod")); err == nil {
			return cur
		}
		if cur == wtClean {
			return wtClean
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return wtClean
		}
		cur = parent
	}
}

type testEvent struct {
	Action      string `json:"Action"`
	Package     string `json:"Package"`
	Test        string `json:"Test"`
	Output      string `json:"Output"`
	FailedBuild string `json:"FailedBuild"`
}

func runGoTest(ctx context.Context, modDir string, pkgs []string) (Status, string, []string, error) {
	args := make([]string, 0, 4+len(pkgs))
	args = append(args, "test", "-json", "-count=1", "-vet=off")
	args = append(args, pkgs...)
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = modDir
	cmd.Env = cmdenv.Adapter(lane.LaneEnv(os.Environ()))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", "", nil, fmt.Errorf("go test: %w", ctx.Err())
	}
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return "", "", nil, fmt.Errorf("go test: %w", err)
		}
	}
	status, reason, failedTests := parseGoTest(stdout.Bytes(), stderr.Bytes(), err != nil)
	return status, reason, failedTests, nil
}

// parseGoTest classifies the output of `go test -json -count=1 -vet=off`.
// Precedence: at least one test failure -> StatusPass; else any build/load failure ->
// StatusUnbuildable; else exit 0 -> StatusFail (all tests passed without the fix).
func parseGoTest(stdout, stderr []byte, nonZero bool) (Status, string, []string) {
	var (
		testFailed  bool
		buildFailed bool
		failedTests []string
		seenTest    = map[string]bool{}
		buildLines  []string
		pkgOutput   = map[string][]string{}
	)

	sc := bufio.NewScanner(bytes.NewReader(stdout))
	// Allow long output lines from verbose test logs.
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev testEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		switch ev.Action {
		case "build-fail":
			buildFailed = true
		case "build-output":
			if s := firstMeaningfulLine(ev.Output); s != "" {
				buildLines = append(buildLines, s)
			}
		case "output":
			if ev.Package != "" && ev.Test == "" {
				pkgOutput[ev.Package] = append(pkgOutput[ev.Package], ev.Output)
			}
		case "fail":
			if ev.FailedBuild != "" || (ev.Test == "" && isBuildFailOutput(pkgOutput[ev.Package])) {
				buildFailed = true
				continue
			}
			testFailed = true
			if ev.Test != "" {
				name := ev.Test
				if ev.Package != "" {
					name = ev.Package + "." + ev.Test
				}
				if !seenTest[name] {
					seenTest[name] = true
					failedTests = append(failedTests, name)
				}
			}
		}
	}

	if testFailed {
		return StatusPass, "", failedTests
	}
	if buildFailed || nonZero {
		reason := ""
		if len(buildLines) > 0 {
			reason = buildLines[0]
		}
		if reason == "" {
			reason = firstMeaningfulLine(string(stderr))
		}
		if reason == "" {
			reason = firstMeaningfulLine(string(stdout))
		}
		if reason == "" {
			reason = "build failed"
		}
		return StatusUnbuildable, reason, nil
	}
	return StatusFail, "tests passed without the fix", nil
}

func isBuildFailOutput(lines []string) bool {
	for _, l := range lines {
		if strings.Contains(l, "[build failed]") || strings.Contains(l, "[setup failed]") {
			return true
		}
	}
	return false
}

func firstMeaningfulLine(s string) string {
	for _, raw := range strings.Split(s, "\n") {
		l := strings.TrimSpace(raw)
		if l == "" || strings.HasPrefix(l, "# ") {
			continue
		}
		return l
	}
	return ""
}

// logFixCommits returns non-merge fix commits in base..head in chronological order.
func logFixCommits(ctx context.Context, dir, base, head string) ([]commit, error) {
	// %H = SHA, %P = space-separated parent SHAs, %B = raw commit message.
	out, err := gitBytes(ctx, dir, "log", "-z", "--reverse", "--no-merges",
		"--format=%H%n%P%n%B", base+".."+head, "--")
	if err != nil {
		return nil, err
	}
	var commits []commit
	for _, rec := range strings.Split(string(out), "\x00") {
		if rec == "" {
			continue
		}
		f := strings.SplitN(rec, "\n", 3)
		if len(f) != 3 {
			return nil, fmt.Errorf("git log: unexpected record %q", rec)
		}
		sha, parents, msg := f[0], strings.TrimSpace(f[1]), f[2]
		if !IsFix(msg) {
			continue
		}
		parent, _, _ := strings.Cut(parents, " ")
		commits = append(commits, commit{
			sha:     sha,
			parent:  parent,
			subject: Subject(msg),
		})
	}
	return commits, nil
}

// diffTree returns the files changed between parent and sha with renames disabled so
// every entry is a single status and path.
func diffTree(ctx context.Context, dir, parent, sha string) ([]fileChange, error) {
	out, err := gitBytes(ctx, dir, "diff-tree", "--no-commit-id", "--name-status",
		"--no-renames", "-r", "-z", parent, sha)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	parts := strings.Split(string(out), "\x00")
	// Trailing NUL produces a final empty string.
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if len(parts)%2 != 0 {
		return nil, fmt.Errorf("git diff-tree: unexpected field count %d", len(parts))
	}
	changes := make([]fileChange, 0, len(parts)/2)
	for i := 0; i < len(parts); i += 2 {
		changes = append(changes, fileChange{
			status: parts[i],
			path:   parts[i+1],
		})
	}
	return changes, nil
}

func gitBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", clonedir.Args(dir, args...)...)
	cmd.Dir = dir
	cmd.Env = lane.LaneEnv(os.Environ())
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", gitSubcommand(args), msg)
	}
	return out.Bytes(), nil
}

func gitSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "-c" && i+1 < len(args) {
			i++
			continue
		}
		return args[i]
	}
	return ""
}
