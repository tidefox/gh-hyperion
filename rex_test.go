// Checks the Rex scripts in rex/: Lua 5.1, and only what Rex lets a script do.
package repo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var (
	// Rex blocks both: a script runs commands through rex.exec.
	blockedCalls = regexp.MustCompile(`\b(io\.popen|os\.execute)\b`)
	// Lua 5.2 and later, which Rex does not run.
	newerLua = regexp.MustCompile(`(^|[^\w.])(goto\s+\w+|::\w+::)|\bbit32\.`)
)

func luaScripts(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("rex", "*.lua"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no scripts in rex/: %v", err)
	}
	return files
}

func TestRexScriptsStayWithinRex(t *testing.T) {
	for _, f := range luaScripts(t) {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for n, line := range strings.Split(string(src), "\n") {
			code, _, _ := strings.Cut(line, "--")
			if blockedCalls.MatchString(code) {
				t.Errorf("%s:%d: io.popen and os.execute are blocked in Rex; use rex.exec", f, n+1)
			}
			if newerLua.MatchString(code) {
				t.Errorf("%s:%d: not Lua 5.1: %s", f, n+1, strings.TrimSpace(line))
			}
		}
	}
}

// The Lua here cannot be run without Rex, so this holds the one ordering that matters: a claim
// fetches the default branch first, and a failed fetch is only logged (the claim function never
// returns on it). `hyp fetch` itself is tested against fake responses in cmd/gh-hyperion.
func TestForemanFetchesBeforeClaim(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	start := strings.Index(src, "local function claim_one()")
	if start < 0 {
		t.Fatal("no claim_one in rex/foreman.lua")
	}
	body := src[start:]
	fetch, claim := strings.Index(body, "fetch_base()"), strings.Index(body, `"rex", "do", lane_script`)
	if fetch < 0 || claim < 0 || fetch > claim {
		t.Fatal("claim_one must call fetch_base() before it starts the claim")
	}
	i := strings.Index(src, "local function fetch_base()")
	j := strings.Index(src, "local function claim_one()")
	if i < 0 || j < i {
		t.Fatal("no fetch_base before claim_one")
	}
	if strings.Contains(src[i:j], "return false") || strings.Contains(src[i:j], "error(") {
		t.Fatal("fetch_base must log a failed fetch and go on, not stop the claim")
	}
}

// Rex runs Lua 5.1, so its own interpreter is the syntax check. It needs a running Rex
// server; without one the test skips, and the static check above still ran.
func TestRexScriptsParse(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}
	for _, f := range luaScripts(t) {
		code := `local f, err = loadfile(rex.args.path); if not f then error(err, 0) end; return "ok"`
		args := `{"path": "` + filepath.ToSlash(f) + `"}`
		out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "do", "-e", code, "--args", args).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "ok") {
			t.Errorf("%s does not parse as Lua 5.1: %v\n%s", f, err, out)
		}
	}
}
