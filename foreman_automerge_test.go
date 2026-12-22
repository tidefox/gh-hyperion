package repo

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestForemanAllowsAutomergeAndFollowsUpPushStatic(t *testing.T) {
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
	if !strings.Contains(allowed, "automerge = true") {
		t.Fatalf("ALLOWED must include automerge = true: %s", allowed)
	}
	if !strings.Contains(src, `tostring(a):lower() == "merge"`) {
		t.Fatal("op_allowed must continue refusing merge")
	}
	if !strings.Contains(src, `op.argv[1] == "automerge"`) {
		t.Fatal("run_ops must log hyp automerge output")
	}
	if !strings.Contains(src, `step.action == "push"`) {
		t.Fatal("tick() must run a follow-up tick right after a successful push")
	}
}

// TestForemanAutoMergeAfterPush runs the real rex/foreman.lua under Rex's Lua 5.1
// interpreter with an in-memory stub rex table and verifies all three cases right after
// `hyp push` opens a lane's pull request:
//   - arm: merge.auto set -> immediate follow-up tick runs `hyp automerge` and logs its output;
//   - no-arm: merge.auto unset -> follow-up tick returns none, nothing armed, no error logged;
//   - arm-failure: `hyp automerge` exits 1 -> failure is logged and the next tick still moves
//     the lane to In review without failing it.
func TestForemanAutoMergeAfterPush(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}

	runCase := func(t *testing.T, mode string) (logs []string, calls []string) {
		t.Helper()
		harness := `
local real_json = rex.json
local mode = rex.args.mode
local logs = {}
local calls = {}
local tick_fn = nil
local probe_fn = nil
local exit_cb = nil
local tick_calls = 0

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
  exec = setmetatable({
    -- hyp push runs in the background; this one has ended by the time it is looked at.
    start = function(argv)
      if argv[1] ~= "hyp" or argv[2] ~= "push" then
        error("unexpected start: " .. table.concat(argv, " "))
      end
      calls[#calls + 1] = "push"
      local r = { ok = true, code = 0, stdout = "push: opened #7 https://github.com/acme/widgets/pull/7\n", stderr = "" }
      return { running = function() return false end, wait = function() return r end }
    end,
  }, { __call = function(_, argv)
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
      return { ok = true, code = 0, stdout = "done\n", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "status" then
      return { ok = true, code = 0, stdout = '[{"item":"PVTI_1","ref":"acme/widgets#1","host":"local"}]', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "foreman" and argv[3] == "can-claim" then
      return { ok = true, code = 0, stdout = '{"allow":true}', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "tick" then
      tick_calls = tick_calls + 1
      calls[#calls + 1] = "tick:" .. tostring(tick_calls)
      if tick_calls == 1 then
        return { ok = true, code = 0, stdout = '{"item":"PVTI_1","ref":"acme/widgets#1","action":"push","reason":"commits not pushed","ops":[{"op":"hyp","argv":["push","-C","/tmp/acme-1"]}]}', stderr = "" }
      elseif tick_calls == 2 then
        if mode == "no_arm" then
          return { ok = true, code = 0, stdout = '{"item":"PVTI_1","ref":"acme/widgets#1","action":"none","reason":"checks pending","ops":[]}', stderr = "" }
        end
        return { ok = true, code = 0, stdout = '{"item":"PVTI_1","ref":"acme/widgets#1","action":"automerge","reason":"pull request #7 opened with merge.auto = rebase: arming auto-merge","ops":[{"op":"hyp","argv":["automerge","-C","/tmp/acme","--item","PVTI_1","7"]}]}', stderr = "" }
      else
        return { ok = true, code = 0, stdout = '{"item":"PVTI_1","ref":"acme/widgets#1","action":"review","reason":"CI is green","ops":[{"op":"hyp","argv":["in-review","-C","/tmp/acme","--pr","https://github.com/acme/widgets/pull/7","PVTI_1"]}]}', stderr = "" }
      end
    end
    if argv[1] == "hyp" and argv[2] == "automerge" then
      calls[#calls + 1] = "automerge"
      if mode == "fail" then
        return { ok = false, code = 1, stdout = "", stderr = "automerge: acme/widgets#7: Pull request Auto merge is not allowed for this repository\n" }
      end
      return { ok = true, code = 0, stdout = "automerge: acme/widgets#7: auto-merge is on (rebase); GitHub merges it once the branch rules are met\n", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "in-review" then
      calls[#calls + 1] = "in-review"
      return { ok = true, code = 0, stdout = "PVTI_1 moved to In review\n", stderr = "" }
    end
    error("unexpected exec: " .. table.concat(argv, " "))
  end }),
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
probe_fn() -- runs tick 1 (push + immediate follow-up tick)
tick_fn()  -- runs tick 2 (green -> in-review)

return { logs = logs, calls = calls }
`
		args, _ := json.Marshal(map[string]string{
			"path": filepath.ToSlash(filepath.Join("rex", "foreman.lua")),
			"mode": mode,
		})
		out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "do", "-e", harness, "--args", string(args), "--json").CombinedOutput()
		if err != nil {
			t.Fatalf("rex harness (%s) failed: %v\n%s", mode, err, out)
		}
		var res struct {
			Logs  []string `json:"logs"`
			Calls []string `json:"calls"`
		}
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatalf("decode harness output (%s): %v\nraw: %s", mode, err, out)
		}
		return res.Logs, res.Calls
	}

	t.Run("arm", func(t *testing.T) {
		logs, calls := runCase(t, "arm")
		joinedCalls := strings.Join(calls, ",")
		if joinedCalls != "tick:1,push,tick:2,automerge,tick:3,in-review" {
			t.Fatalf("calls = %q, want push then immediate automerge then in-review", joinedCalls)
		}
		joinedLogs := strings.Join(logs, "\n")
		if !strings.Contains(joinedLogs, "auto-merge is on (rebase)") {
			t.Errorf("foreman logs missing automerge result:\n%s", joinedLogs)
		}
	})

	t.Run("no_arm", func(t *testing.T) {
		logs, calls := runCase(t, "no_arm")
		joinedCalls := strings.Join(calls, ",")
		if joinedCalls != "tick:1,push,tick:2,tick:3,in-review" {
			t.Fatalf("calls = %q, want no automerge call", joinedCalls)
		}
		joinedLogs := strings.Join(logs, "\n")
		if strings.Contains(joinedLogs, "stopped:") || strings.Contains(joinedLogs, "error") || strings.Contains(joinedLogs, "automerge") {
			t.Errorf("no_arm logged unexpected automerge or error:\n%s", joinedLogs)
		}
	})

	t.Run("arm_failure", func(t *testing.T) {
		logs, calls := runCase(t, "fail")
		joinedCalls := strings.Join(calls, ",")
		if joinedCalls != "tick:1,push,tick:2,automerge,tick:3,in-review" {
			t.Fatalf("calls = %q, want failed automerge followed by normal in-review", joinedCalls)
		}
		joinedLogs := strings.Join(logs, "\n")
		if !strings.Contains(joinedLogs, "Pull request Auto merge is not allowed") {
			t.Errorf("arm_failure logs missing failure reason:\n%s", joinedLogs)
		}
	})
}
