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

// The Lua here cannot be run without Rex, so this holds the ordering that matters: a claim
// fetches and fast-forwards the default branch first (`hyp fetch --ff`), a refused checkout
// (exit 3: dirty, other branch, or diverged) stops the claim without clearing want_claim, and
// a transient fetch error is logged and goes on. `hyp fetch --ff` itself is tested against
// fake responses in cmd/gh-hyperion.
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
	if !strings.Contains(body[:claim], "if not fetch_base() then") {
		t.Fatal("claim_one must stop before claiming when fetch_base() refuses the checkout")
	}
	i := strings.Index(src, "local function fetch_base()")
	j := strings.Index(src, "local function claim_one()")
	if i < 0 || j < i {
		t.Fatal("no fetch_base before claim_one")
	}
	fetchBody := src[i:j]
	if !strings.Contains(fetchBody, `"fetch", "--ff"`) {
		t.Fatal("fetch_base must run hyp fetch --ff")
	}
	if !strings.Contains(fetchBody, "return false") {
		t.Fatal("fetch_base must return false when --ff refuses the checkout")
	}
	if strings.Contains(fetchBody, "error(") {
		t.Fatal("fetch_base must log failures, never error()")
	}
}

func TestForemanAllowsRebaseOpWithLongTimeout(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	start := strings.Index(src, "local ALLOWED = {")
	end := strings.Index(src[start:], "}")
	if start < 0 || end < 0 {
		t.Fatal("no ALLOWED table in rex/foreman.lua")
	}
	allowed := src[start : start+end]
	if !strings.Contains(allowed, "rebase = true") {
		t.Fatalf("ALLOWED must include rebase = true: %s", allowed)
	}
	if !strings.Contains(src, `op.argv[1] == "push" or op.argv[1] == "rebase"`) {
		t.Fatal("run_ops must give rebase the long PUSH_TIMEOUT")
	}
}

func TestRexScriptsForwardMaxLanes(t *testing.T) {
	laneSrc, err := os.ReadFile(filepath.Join("rex", "lane.lua"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(laneSrc), `"--max-lanes"`) || !strings.Contains(string(laneSrc), "args.max_lanes") {
		t.Fatal("rex/lane.lua must forward max_lanes as --max-lanes to hyp claim")
	}

	foremanSrc, err := os.ReadFile(filepath.Join("rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(foremanSrc)
	if !strings.Contains(src, "args.max_lanes") || !strings.Contains(src, `"--max-lanes"`) {
		t.Fatal("rex/foreman.lua must pass max_lanes as --max-lanes to hyp status so startup validates against project.max_lanes")
	}
	start := strings.Index(src, "local function claim_one()")
	if start < 0 {
		t.Fatal("no claim_one in rex/foreman.lua")
	}
	if !strings.Contains(src[start:], `"max_lanes="`) {
		t.Fatal("claim_one must forward max_lanes= to rex/lane.lua")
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
