// Checks the Rex scripts in rex/: Lua 5.1, and only what Rex lets a script do.
package repo

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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

func TestLaneReopenChecksTranscriptStatic(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("rex", "lane.lua"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	start := strings.Index(src, "local function command(info, reopening)")
	if start < 0 {
		t.Fatal("no command(info, reopening) in rex/lane.lua")
	}
	end := strings.Index(src[start:], "\nend\n")
	if end < 0 {
		t.Fatal("unterminated command(info, reopening) in rex/lane.lua")
	}
	body := src[start : start+end]
	harnessChk := strings.Index(body, `info.harness ~= "claude"`)
	transcriptChk := strings.Index(body, "has_transcript(info)")
	resumeIdx := strings.Index(body, `"--resume"`)
	if harnessChk < 0 || transcriptChk < 0 || resumeIdx < 0 {
		t.Fatalf("command() must check harness, then has_transcript(info), before building --resume")
	}
	if !(harnessChk < transcriptChk && transcriptChk < resumeIdx) {
		t.Fatalf("command() ordering wrong: harness=%d transcript=%d resume=%d", harnessChk, transcriptChk, resumeIdx)
	}
}

// TestLaneReopenTranscript runs rex/lane.lua in dry-run reopen mode against a fake hyp
// record and an isolated CLAUDE_CONFIG_DIR: a lane whose session has no transcript starts
// fresh with the claim's launch argv (--session-id), while an existing transcript resumes.
func TestLaneReopenTranscript(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}

	tmp := t.TempDir()
	projectDir := filepath.Join(tmp, "project")
	worktree := filepath.Join(tmp, "acme-widgets.wt_1")
	claudeDir := filepath.Join(tmp, "claude-config")
	for _, d := range []string{projectDir, worktree, claudeDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	sessionID := "11111111-2222-4333-8444-555555555555"
	settingsPath := filepath.Join(tmp, "lane.settings.json")
	launchArgv := []string{
		"claude", "--session-id", sessionID,
		"--model", "claude-sonnet-5-5",
		"--settings", settingsPath,
		"Read .hyperion/brief.md and carry out the work it describes.",
	}

	writeFakeHyp := func(t *testing.T, rec map[string]any) string {
		t.Helper()
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		recFile := filepath.Join(t.TempDir(), "record.json")
		if err := os.WriteFile(recFile, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		script := filepath.Join(t.TempDir(), "hyp")
		body := "#!/bin/sh\n" +
			"if [ \"$1\" = \"lane\" ] && [ \"$2\" = \"record\" ]; then\n" +
			"  cat '" + recFile + "'\n" +
			"  exit 0\n" +
			"fi\n" +
			"echo \"unexpected args: $*\" >&2\n" +
			"exit 1\n"
		if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return script
	}

	baseRecord := func(wt, harness string, argv []string) map[string]any {
		return map[string]any{
			"project":  "acme-widgets",
			"item":     "PVTI_1",
			"ref":      "acme/widgets#1",
			"branch":   "fix/widget",
			"worktree": wt,
			"lane":     "1",
			"harness":  harness,
			"model":    "claude-sonnet-5-5",
			"session":  sessionID,
			"settings": settingsPath,
			"launch": map[string]any{
				"argv":  argv,
				"env":   map[string]string{"HYPERION_HARNESS": "claude-code", "HYPERION_MODEL": "claude-sonnet-5-5"},
				"unset": []string{"GH_TOKEN"},
			},
		}
	}

	claudeSlug := func(dir string) string {
		clean := strings.TrimRight(dir, "/")
		if clean == "" {
			clean = "/"
		}
		re := regexp.MustCompile(`[^A-Za-z0-9-]`)
		return re.ReplaceAllString(clean, "-")
	}

	runReopen := func(hypPath string, extraArgs ...string) ([]byte, error) {
		argv := []string{
			"--autostart=false", "do", filepath.Join("rex", "lane.lua"),
			"reopen=PVTI_1", "project=" + projectDir, "hyp=" + hypPath, "dry=true", "--json",
		}
		argv = append(argv, extraArgs...)
		cmd := exec.CommandContext(ctx, "rex", argv...)
		var env []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
				continue
			}
			env = append(env, kv)
		}
		env = append(env, "CLAUDE_CONFIG_DIR="+claudeDir)
		cmd.Env = env
		return cmd.CombinedOutput()
	}

	parseCommand := func(t *testing.T, out []byte) []string {
		t.Helper()
		var res struct {
			Command []string `json:"command"`
		}
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatalf("decode lane.lua output: %v\nraw: %s", err, out)
		}
		return res.Command
	}

	hypPath := writeFakeHyp(t, baseRecord(worktree, "claude", launchArgv))

	t.Run("no transcript starts fresh with session-id", func(t *testing.T) {
		out, err := runReopen(hypPath)
		if err != nil {
			t.Fatalf("lane.lua failed: %v\n%s", err, out)
		}
		got := parseCommand(t, out)
		if !reflect.DeepEqual(got, launchArgv) {
			t.Fatalf("command = %q, want %q", got, launchArgv)
		}
	})

	t.Run("no transcript with wake prompt still starts fresh", func(t *testing.T) {
		out, err := runReopen(hypPath, "prompt=fix CI")
		if err != nil {
			t.Fatalf("lane.lua failed: %v\n%s", err, out)
		}
		got := parseCommand(t, out)
		if !reflect.DeepEqual(got, launchArgv) {
			t.Fatalf("command = %q, want %q", got, launchArgv)
		}
	})

	transcriptDir := filepath.Join(claudeDir, "projects", claudeSlug(worktree))
	if err := os.MkdirAll(transcriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(transcriptDir, sessionID+".jsonl"), []byte("{\"type\":\"user\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("existing transcript resumes session", func(t *testing.T) {
		out, err := runReopen(hypPath)
		if err != nil {
			t.Fatalf("lane.lua failed: %v\n%s", err, out)
		}
		got := parseCommand(t, out)
		want := []string{"claude", "--resume", sessionID, "--model", "claude-sonnet-5-5", "--settings", settingsPath}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("command = %q, want %q", got, want)
		}
	})

	t.Run("existing transcript resumes with wake prompt", func(t *testing.T) {
		out, err := runReopen(hypPath, "prompt=fix CI")
		if err != nil {
			t.Fatalf("lane.lua failed: %v\n%s", err, out)
		}
		got := parseCommand(t, out)
		want := []string{"claude", "--resume", sessionID, "--model", "claude-sonnet-5-5", "--settings", settingsPath, "--", "fix CI"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("command = %q, want %q", got, want)
		}
	})

	t.Run("symlinked worktree finds transcript under physical path", func(t *testing.T) {
		realWT := filepath.Join(tmp, "real-wt")
		if err := os.MkdirAll(realWT, 0o755); err != nil {
			t.Fatal(err)
		}
		physWT, err := filepath.EvalSymlinks(realWT)
		if err != nil {
			t.Fatal(err)
		}
		linkWT := filepath.Join(tmp, "link-wt")
		if err := os.Symlink(realWT, linkWT); err != nil {
			t.Fatal(err)
		}
		physDir := filepath.Join(claudeDir, "projects", claudeSlug(physWT))
		if err := os.MkdirAll(physDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(physDir, sessionID+".jsonl"), []byte("{\"type\":\"user\"}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		linkHyp := writeFakeHyp(t, baseRecord(linkWT, "claude", launchArgv))
		out, err := runReopen(linkHyp)
		if err != nil {
			t.Fatalf("lane.lua failed: %v\n%s", err, out)
		}
		got := parseCommand(t, out)
		want := []string{"claude", "--resume", sessionID, "--model", "claude-sonnet-5-5", "--settings", settingsPath}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("command = %q, want %q", got, want)
		}
	})

	t.Run("non-claude harness still refused without transcript", func(t *testing.T) {
		agyHyp := writeFakeHyp(t, baseRecord(filepath.Join(tmp, "other-wt"), "agy", []string{"agy", "--model", "m"}))
		out, err := runReopen(agyHyp)
		if err == nil {
			t.Fatalf("expected error for agy harness, got output: %s", out)
		}
		if !strings.Contains(string(out), "only a claude lane can be reopened") {
			t.Fatalf("unexpected error output: %s", out)
		}
	})
}
