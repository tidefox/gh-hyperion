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

func TestForemanLogsQuotaGateOnceStatic(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{
		`gate.stopped_by == "quota"`,
		`announced_quota`,
		`quota gates open; claiming resumed`,
		`gate.stopped_by ~= "quota"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("rex/foreman.lua missing %q", want)
		}
	}
}

// TestForemanQuotaGateLogOnceAndReopen runs the real rex/foreman.lua chunk under Rex's
// Lua 5.1 interpreter with an in-memory stub rex table (no terminal windows opened):
//   - when a lane merges and a quota gate closes, the foreman logs once
//     "not claiming: <pool> <window> <n>% used, pace <m>%, resets <time>" and keeps running
//     lanes untouched;
//   - repeated ticks while the same gate remains closed log nothing (even if pace drifts);
//   - when a different gate closes, it logs once for the new gate;
//   - when the gates open, it logs once more and claims the next item.
func TestForemanQuotaGateLogOnceAndReopen(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}

	harness := `
local real_json = rex.json
local logs = {}
local claims = 0
local closed_panes = {}
local tick_fn = nil
local probe_fn = nil
local exit_cb = nil
local tick_num = 0

local fake_rex = {
  args = {
    project = "/tmp/acme",
    lane = "/tmp/lane.lua",
    hyp = "hyp",
    model = "claude-sonnet-5-5",
    interval = 5,
    plan = false, logfile = false,
  },
  json = real_json,
  on = function(ev, fn)
    if ev == "terminal.child_exited" then exit_cb = fn end
  end,
  session = {
    new_window = function() return { window_id = "w0", block_ids = { "b0" } } end,
    close_window = function() return true end,
  },
  layout = {
    block = function(t) return t end,
  },
  every = function(sec, fn)
    if sec == 0.5 then
      probe_fn = fn
      return { cancel = function() end }
    end
    tick_fn = fn
    return { cancel = function() end }
  end,
  after = function(_, fn) fn() end,
  sleep = function() end,
  stop = function() end,
  exec = function(argv)
    if argv[1] == "rex" and argv[2] == "session" and argv[3] == "ls" then
      return { ok = true, code = 0, stdout = '{"sessions":[{"session_id":"session:a"}]}', stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "block" and argv[3] == "ls" then
      return { ok = true, code = 0, stdout = '{"blocks":[{"label":"hyp:PVTI_1","block_id":"blk1"},{"label":"hyp:PVTI_2","block_id":"blk2"}]}', stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "block" and argv[3] == "call" then
      return { ok = true, code = 0, stdout = '{"child":true}', stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "capture" then
      return { ok = true, code = 0, stdout = "working\n", stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "block" and argv[3] == "close" then
      closed_panes[#closed_panes + 1] = argv[4]
      return { ok = true, code = 0, stdout = "", stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "do" and argv[3] == "/tmp/lane.lua" then
      claims = claims + 1
      return { ok = true, code = 0, stdout = '{"item":"PVTI_3","branch":"feat/next"}', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "status" then
      if tick_num == 0 or tick_num == 1 then
        return { ok = true, code = 0, stdout = '[{"item":"PVTI_1","ref":"acme/widgets#1","host":"local"},{"item":"PVTI_2","ref":"acme/widgets#2","host":"local"}]', stderr = "" }
      end
      return { ok = true, code = 0, stdout = '[{"item":"PVTI_2","ref":"acme/widgets#2","host":"local"}]', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "tick" then
      local item = argv[#argv]
      if item == "PVTI_1" and tick_num == 1 then
        return { ok = true, code = 0, stdout = '{"item":"PVTI_1","action":"close","reason":"merged","claim_next":true,"ops":[{"op":"close_pane"}]}', stderr = "" }
      end
      return { ok = true, code = 0, stdout = '{"item":"' .. item .. '","action":"none","reason":"working","ops":[]}', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "adapter" and argv[3] == "check" then
      return { ok = true, code = 0, stdout = "adapter: ok\n", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "fetch" then
      return { ok = true, code = 0, stdout = "", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "foreman" and argv[3] == "can-claim" then
      if tick_num == 0 then
        -- Startup with a closed quota gate must not set announced_stop.
        return { ok = true, code = 0, stdout = '{"allow":false,"stopped_by":"quota","reason":"claude seven_day 22% used, pace 35%, resets 2026-12-20T22:00:00Z","quota":{"pool":"claude","window":"seven_day","gate":"weekly pace"}}', stderr = "" }
      elseif tick_num == 1 then
        return { ok = true, code = 0, stdout = '{"allow":false,"stopped_by":"quota","reason":"claude seven_day 22% used, pace 35%, resets 2026-12-20T22:00:00Z","quota":{"pool":"claude","window":"seven_day","gate":"weekly pace"}}', stderr = "" }
      elseif tick_num == 2 then
        -- Same gate still closed with pace slightly higher: must NOT log again.
        return { ok = true, code = 0, stdout = '{"allow":false,"stopped_by":"quota","reason":"claude seven_day 22% used, pace 35.5%, resets 2026-12-20T22:00:00Z","quota":{"pool":"claude","window":"seven_day","gate":"weekly pace"}}', stderr = "" }
      elseif tick_num == 3 then
        -- Different gate closes (window reserve): logs once for the new gate.
        return { ok = true, code = 0, stdout = '{"allow":false,"stopped_by":"quota","reason":"claude five_hour 67% used, limit 80%, resets 2026-12-17T12:00:00Z","quota":{"pool":"claude","window":"five_hour","gate":"window reserve"}}', stderr = "" }
      elseif tick_num == 4 then
        -- Same window reserve still closed: must NOT log again.
        return { ok = true, code = 0, stdout = '{"allow":false,"stopped_by":"quota","reason":"claude five_hour 67% used, limit 80%, resets 2026-12-17T12:00:00Z","quota":{"pool":"claude","window":"five_hour","gate":"window reserve"}}', stderr = "" }
      else
        -- Gates open: logs once more and claims again.
        return { ok = true, code = 0, stdout = '{"allow":true,"reason":"ok"}', stderr = "" }
      end
    end
    error("unexpected exec: " .. table.concat(argv, " "))
  end,
}

local env = setmetatable({
  rex = fake_rex,
  print = function(s) logs[#logs + 1] = tostring(s) end,
}, { __index = _G })

local fn, err = loadfile(rex.args.path)
if not fn then error(err, 0) end
setfenv(fn, env)
fn()

-- Complete selftest and run tick 1 (called inside probe).
exit_cb({ block_id = "b0" })
tick_num = 0
-- Startup calls can-claim (tick_num == 0), then runs tick 1. Advance tick_num on status? No, wrap tick_fn!
-- Note: probe_fn calls can-claim once for startup (tick_num == 0), then calls tick() synchronously.
-- Bump tick_num right before tick() by detecting status call #2.
local status_calls = 0
local orig_exec = fake_rex.exec
fake_rex.exec = function(argv)
  if argv[1] == "hyp" and argv[2] == "status" then
    status_calls = status_calls + 1
    if status_calls >= 2 then
      tick_num = status_calls - 1
    end
  end
  return orig_exec(argv)
end

probe_fn()
for _ = 2, 6 do
  tick_fn()
end

return { logs = logs, claims = claims, closed_panes = closed_panes }
`
	args := `{"path": "` + filepath.ToSlash(filepath.Join("rex", "foreman.lua")) + `"}`
	out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "do", "-e", harness, "--args", args, "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("rex harness failed: %v\n%s", err, out)
	}
	var res struct {
		Logs        []string `json:"logs"`
		Claims      int      `json:"claims"`
		ClosedPanes []string `json:"closed_panes"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode harness output: %v\nraw: %s", err, out)
	}

	if res.Claims != 1 {
		t.Errorf("claims = %d, want 1 (logs:\n%s)", res.Claims, strings.Join(res.Logs, "\n"))
	}
	// Only merged PVTI_1 (blk1) was closed; running PVTI_2 (blk2) was never stopped.
	if !reflect.DeepEqual(res.ClosedPanes, []string{"blk1"}) {
		t.Errorf("closed_panes = %v, want [blk1] (running lane must never be stopped)", res.ClosedPanes)
	}

	count := func(sub string) int {
		n := 0
		for _, l := range res.Logs {
			if strings.Contains(l, sub) {
				n++
			}
		}
		return n
	}
	for _, tc := range []struct {
		sub  string
		want int
	}{
		{"not claiming: claude seven_day 22% used, pace 35%, resets 2026-12-20T22:00:00Z", 1},
		{"not claiming: claude seven_day 22% used, pace 35.5%", 0},
		{"not claiming: claude five_hour 67% used, limit 80%, resets 2026-12-17T12:00:00Z", 1},
		{"quota gates open; claiming resumed", 1},
		{"claimed:", 1},
	} {
		if got := count(tc.sub); got != tc.want {
			t.Errorf("log count for %q = %d, want %d\nall logs:\n%s", tc.sub, got, tc.want, strings.Join(res.Logs, "\n"))
		}
	}
}

// TestForemanClaimFallbackQuotaGateLogOnce verifies the secondary path: when can-claim
// allows (for instance because only another host's board lane pushed cost over the limit)
// and lane.lua/hyp claim refuses on a quota gate, the foreman keeps want_claim set, logs
// the refusal once across ticks, and logs once more when the claim succeeds.
func TestForemanClaimFallbackQuotaGateLogOnce(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}

	harness := `
local real_json = rex.json
local logs = {}
local lane_calls = 0
local tick_fn = nil
local probe_fn = nil
local exit_cb = nil
local status_calls = 0
local tick_num = 0

local fake_rex = {
  args = {
    project = "/tmp/acme",
    lane = "/tmp/lane.lua",
    hyp = "hyp",
    model = "claude-sonnet-5-5",
    interval = 5,
    plan = false, logfile = false,
  },
  json = real_json,
  on = function(ev, fn)
    if ev == "terminal.child_exited" then exit_cb = fn end
  end,
  session = {
    new_window = function() return { window_id = "w0", block_ids = { "b0" } } end,
    close_window = function() return true end,
  },
  layout = { block = function(t) return t end },
  every = function(sec, fn)
    if sec == 0.5 then
      probe_fn = fn
      return { cancel = function() end }
    end
    tick_fn = fn
    return { cancel = function() end }
  end,
  after = function(_, fn) fn() end,
  sleep = function() end,
  stop = function() end,
  exec = function(argv)
    if argv[1] == "rex" and argv[2] == "session" and argv[3] == "ls" then
      return { ok = true, code = 0, stdout = '{"sessions":[{"session_id":"session:a"}]}', stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "block" and argv[3] == "ls" then
      return { ok = true, code = 0, stdout = '{"blocks":[{"label":"hyp:PVTI_1","block_id":"blk1"}]}', stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "block" and argv[3] == "call" then
      return { ok = true, code = 0, stdout = '{"child":true}', stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "capture" then
      return { ok = true, code = 0, stdout = "working\n", stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "block" and argv[3] == "close" then
      return { ok = true, code = 0, stdout = "", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "status" then
      status_calls = status_calls + 1
      if status_calls >= 2 then tick_num = status_calls - 1 end
      if tick_num <= 1 then
        return { ok = true, code = 0, stdout = '[{"item":"PVTI_1","ref":"acme/widgets#1","host":"local"}]', stderr = "" }
      end
      return { ok = true, code = 0, stdout = '[]', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "tick" then
      return { ok = true, code = 0, stdout = '{"item":"PVTI_1","action":"close","reason":"merged","claim_next":true,"ops":[{"op":"close_pane"}]}', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "foreman" and argv[3] == "can-claim" then
      return { ok = true, code = 0, stdout = '{"allow":true,"reason":"ok"}', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "adapter" and argv[3] == "check" then
      return { ok = true, code = 0, stdout = "adapter: ok\n", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "fetch" then
      return { ok = true, code = 0, stdout = "", stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "do" and argv[3] == "/tmp/lane.lua" then
      lane_calls = lane_calls + 1
      if lane_calls <= 2 then
        return { ok = false, code = 1, stdout = "", stderr = "claim: pool claude: seven_day (weekly pace): 22.0% used + 14.0% cost (36.0%) exceeds 35.0% pace (resets 2026-12-20T22:00:00Z)" }
      end
      return { ok = true, code = 0, stdout = '{"item":"PVTI_2","branch":"feat/next"}', stderr = "" }
    end
    error("unexpected exec: " .. table.concat(argv, " "))
  end,
}

local env = setmetatable({
  rex = fake_rex,
  print = function(s) logs[#logs + 1] = tostring(s) end,
}, { __index = _G })

local fn, err = loadfile(rex.args.path)
if not fn then error(err, 0) end
setfenv(fn, env)
fn()
exit_cb({ block_id = "b0" })
probe_fn()
for _ = 2, 4 do
  tick_fn()
end
return { logs = logs, lane_calls = lane_calls }
`
	args := `{"path": "` + filepath.ToSlash(filepath.Join("rex", "foreman.lua")) + `"}`
	out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "do", "-e", harness, "--args", args, "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("rex harness failed: %v\n%s", err, out)
	}
	var res struct {
		Logs      []string `json:"logs"`
		LaneCalls int      `json:"lane_calls"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode harness output: %v\nraw: %s", err, out)
	}
	if res.LaneCalls != 3 {
		t.Errorf("lane_calls = %d, want 3 (logs:\n%s)", res.LaneCalls, strings.Join(res.Logs, "\n"))
	}
	count := func(sub string) int {
		n := 0
		for _, l := range res.Logs {
			if strings.Contains(l, sub) {
				n++
			}
		}
		return n
	}
	for _, tc := range []struct {
		sub  string
		want int
	}{
		{"not claiming: claim: pool claude: seven_day (weekly pace)", 1},
		{"quota gates open; claiming resumed", 1},
		{"claimed:", 1},
	} {
		if got := count(tc.sub); got != tc.want {
			t.Errorf("log count for %q = %d, want %d\nall logs:\n%s", tc.sub, got, tc.want, strings.Join(res.Logs, "\n"))
		}
	}
}

func TestForemanParkSupportStatic(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{
		`state == "alive" or state == "exited"`,
		`msg:find("(parked)", 1, true)`,
		`q.gate == "parked"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("rex/foreman.lua missing %q", want)
		}
	}
}

// TestForemanParksResumesAndWaitsOnParkedPool runs rex/foreman.lua under Rex's Lua 5.1
// interpreter with an in-memory stub rex table and verifies:
//   - an exited pane is captured and passed to hyp tick so a limit message can park it;
//   - hyp lane park runs without closing the pane or spending a wake;
//   - while the pool is parked, claims wait and log once;
//   - after the reset, the parked lane resumes (reopen + hyp lane resume) and claiming resumes.
func TestForemanParksResumesAndWaitsOnParkedPool(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}

	harness := `
local real_json = rex.json
local logs = {}
local parked_calls = 0
local resumed_calls = 0
local reopen_calls = 0
local claim_calls = 0
local captured_exited = false
local tick_fn = nil
local probe_fn = nil
local exit_cb = nil
local status_calls = 0
local tick_num = 0

local fake_rex = {
  args = {
    project = "/tmp/acme",
    lane = "/tmp/lane.lua",
    hyp = "hyp",
    model = "claude-sonnet-5-5",
    interval = 5,
    plan = false, logfile = false,
  },
  json = real_json,
  on = function(ev, fn)
    if ev == "terminal.child_exited" then exit_cb = fn end
  end,
  session = {
    new_window = function() return { window_id = "w0", block_ids = { "b0" } } end,
    close_window = function() return true end,
  },
  layout = { block = function(t) return t end },
  every = function(sec, fn)
    if sec == 0.5 then
      probe_fn = fn
      return { cancel = function() end }
    end
    tick_fn = fn
    return { cancel = function() end }
  end,
  after = function(_, fn) fn() end,
  sleep = function() end,
  stop = function() end,
  exec = function(argv, opts)
    if argv[1] == "rex" and argv[2] == "session" and argv[3] == "ls" then
      return { ok = true, code = 0, stdout = '{"sessions":[{"session_id":"session:a"}]}', stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "block" and argv[3] == "ls" then
      return { ok = true, code = 0, stdout = '{"blocks":[{"label":"hyp:PVTI_1","block_id":"blk1"},{"label":"hyp:PVTI_2","block_id":"blk2"}]}', stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "block" and argv[3] == "call" then
      if argv[5] == "blk1" then
        return { ok = true, code = 0, stdout = '{"child":false}', stderr = "" }
      end
      return { ok = true, code = 0, stdout = '{"child":true}', stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "capture" then
      if argv[4] == "blk1" then
        captured_exited = true
        return { ok = true, code = 0, stdout = "You've hit your limit · resets 5pm (UTC)\n", stderr = "" }
      end
      return { ok = true, code = 0, stdout = "working\n", stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "block" and argv[3] == "close" then
      return { ok = true, code = 0, stdout = "", stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "do" and argv[3] == "/tmp/lane.lua" then
      if argv[4] and argv[4]:sub(1, 7) == "reopen=" then
        reopen_calls = reopen_calls + 1
        return { ok = true, code = 0, stdout = '{"item":"PVTI_1"}', stderr = "" }
      end
      claim_calls = claim_calls + 1
      return { ok = true, code = 0, stdout = '{"item":"PVTI_3","branch":"feat/next"}', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "status" then
      status_calls = status_calls + 1
      if status_calls >= 2 then tick_num = status_calls - 1 end
      if tick_num <= 2 then
        return { ok = true, code = 0, stdout = '[{"item":"PVTI_1","ref":"acme/widgets#1","host":"local"},{"item":"PVTI_2","ref":"acme/widgets#2","host":"local"}]', stderr = "" }
      end
      return { ok = true, code = 0, stdout = '[{"item":"PVTI_1","ref":"acme/widgets#1","host":"local"}]', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "tick" then
      local item = argv[#argv]
      if item == "PVTI_1" and tick_num == 1 then
        if not (opts and opts.stdin and opts.stdin:find("You've hit your limit", 1, true)) then
          error("expected exited pane screen on stdin for PVTI_1")
        end
        return { ok = true, code = 0, stdout = '{"item":"PVTI_1","action":"park","reason":"hit usage limit on pool claude; parked until 2026-12-17T17:00:00Z","ops":[{"op":"hyp","argv":["lane","park","-C","/tmp/acme","--pool","claude","--reset-at","2026-12-17T17:00:00Z","PVTI_1"]}]}', stderr = "" }
      end
      if item == "PVTI_2" and tick_num == 2 then
        return { ok = true, code = 0, stdout = '{"item":"PVTI_2","action":"close","reason":"merged","claim_next":true,"ops":[{"op":"close_pane"}]}', stderr = "" }
      end
      if item == "PVTI_1" and tick_num == 4 then
        return { ok = true, code = 0, stdout = '{"item":"PVTI_1","action":"resume","reason":"usage limit reset passed (2026-12-17T17:00:00Z, pool claude): resuming session","ops":[{"op":"reopen","prompt":"Hyperion resumed you"},{"op":"hyp","argv":["lane","resume","-C","/tmp/acme","--pool","claude","--reset-at","2026-12-17T17:00:00Z","PVTI_1"]}]}', stderr = "" }
      end
      return { ok = true, code = 0, stdout = '{"item":"' .. item .. '","action":"none","reason":"parked","ops":[]}', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "lane" and argv[3] == "park" then
      parked_calls = parked_calls + 1
      return { ok = true, code = 0, stdout = "PVTI_1 parked\n", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "lane" and argv[3] == "resume" then
      resumed_calls = resumed_calls + 1
      return { ok = true, code = 0, stdout = "PVTI_1 resumed\n", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "adapter" and argv[3] == "check" then
      return { ok = true, code = 0, stdout = "adapter: ok\n", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "fetch" then
      return { ok = true, code = 0, stdout = "", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "foreman" and argv[3] == "can-claim" then
      if tick_num == 0 or tick_num >= 4 then
        return { ok = true, code = 0, stdout = '{"allow":true,"reason":"ok"}', stderr = "" }
      end
      return { ok = true, code = 0, stdout = '{"allow":false,"stopped_by":"quota","reason":"claude parked until 2026-12-17T17:00:00Z","quota":{"pool":"claude","window":"limit","gate":"parked","resets_at":"2026-12-17T17:00:00Z"}}', stderr = "" }
    end
    error("unexpected exec: " .. table.concat(argv, " "))
  end,
}

local env = setmetatable({
  rex = fake_rex,
  print = function(s) logs[#logs + 1] = tostring(s) end,
}, { __index = _G })

local fn, err = loadfile(rex.args.path)
if not fn then error(err, 0) end
setfenv(fn, env)
fn()
exit_cb({ block_id = "b0" })
probe_fn()
for _ = 2, 4 do
  tick_fn()
end
return {
  logs = logs,
  parked_calls = parked_calls,
  resumed_calls = resumed_calls,
  reopen_calls = reopen_calls,
  claim_calls = claim_calls,
  captured_exited = captured_exited,
}
`
	args := `{"path": "` + filepath.ToSlash(filepath.Join("rex", "foreman.lua")) + `"}`
	out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "do", "-e", harness, "--args", args, "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("rex harness failed: %v\n%s", err, out)
	}
	var res struct {
		Logs           []string `json:"logs"`
		ParkedCalls    int      `json:"parked_calls"`
		ResumedCalls   int      `json:"resumed_calls"`
		ReopenCalls    int      `json:"reopen_calls"`
		ClaimCalls     int      `json:"claim_calls"`
		CapturedExited bool     `json:"captured_exited"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode harness output: %v\nraw: %s", err, out)
	}
	if !res.CapturedExited || res.ParkedCalls != 1 || res.ReopenCalls != 1 || res.ResumedCalls != 1 || res.ClaimCalls != 1 {
		t.Fatalf("unexpected counts: %+v\nlogs:\n%s", res, strings.Join(res.Logs, "\n"))
	}
	count := func(sub string) int {
		n := 0
		for _, l := range res.Logs {
			if strings.Contains(l, sub) {
				n++
			}
		}
		return n
	}
	for _, tc := range []struct {
		sub  string
		want int
	}{
		{"not claiming: claude parked until 2026-12-17T17:00:00Z", 1},
		{"quota gates open; claiming resumed", 1},
		{"claimed:", 1},
	} {
		if got := count(tc.sub); got != tc.want {
			t.Errorf("log count for %q = %d, want %d\nall logs:\n%s", tc.sub, got, tc.want, strings.Join(res.Logs, "\n"))
		}
	}
}
