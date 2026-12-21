package repo

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Rex refuses `rex block ls --json` without a session (-s), and --all with --json too. The
// foreman must list the sessions and then each session's blocks, so it finds a lane's pane
// whichever session opened it. The fake below refuses a session-less listing the way Rex
// does, keeps lane PVTI_1 in one session and PVTI_2 in another, and records the pane state
// the foreman hands `hyp tick` for each lane.
func TestForemanFindsPanesInEverySession(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}

	harness := `
local logs = {}
local pane_states = {}
local tick_fn, probe_fn, exit_cb = nil, nil, nil

local function flag(argv, name)
  for i = 1, #argv - 1 do
    if argv[i] == name then return argv[i + 1] end
  end
  return nil
end

local blocks = {
  ["session:a"] = '{"blocks":[{"label":"hyp:PVTI_1","block_id":"blk1"},{"label":"other","block_id":"blk9"}]}',
  ["session:b"] = '{"blocks":[{"label":"hyp:PVTI_2","block_id":"blk2"}]}',
}

local fake_rex = {
  args = { project = "/tmp/acme", lane = "/tmp/lane.lua", hyp = "hyp", model = "claude-sonnet-5-5", interval = 5, plan = false, logfile = false },
  json = rex.json,
  on = function(ev, fn) if ev == "terminal.child_exited" then exit_cb = fn end end,
  session = {
    new_window = function() return { window_id = "w0", block_ids = { "b0" } } end,
    close_window = function() return true end,
  },
  layout = { block = function(t) return t end },
  every = function(sec, fn)
    if sec == 0.5 then probe_fn = fn else tick_fn = fn end
    return { cancel = function() end }
  end,
  after = function(_, fn) fn() end,
  sleep = function() end,
  stop = function() end,
  exec = function(argv)
    if argv[1] == "rex" and argv[2] == "session" and argv[3] == "ls" then
      return { ok = true, code = 0, stdout = '{"sessions":[{"session_id":"session:a","label":"one"},{"session_id":"session:b","label":"two"}]}', stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "block" and argv[3] == "ls" then
      local s = flag(argv, "-s") or flag(argv, "--session")
      if not s then
        return { ok = false, code = 1, stdout = "", stderr = "Error: rex block ls --json requires one session. Pass -s SESSION" }
      end
      return { ok = true, code = 0, stdout = blocks[s] or '{"blocks":[]}', stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "block" and argv[3] == "call" then
      return { ok = true, code = 0, stdout = '{"child":true}', stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "capture" then
      return { ok = true, code = 0, stdout = "working\n", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "status" then
      return { ok = true, code = 0, stdout = '[{"item":"PVTI_1","ref":"acme/widgets#1","host":"local"},{"item":"PVTI_2","ref":"acme/widgets#2","host":"local"}]', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "tick" then
      local item = argv[#argv]
      pane_states[item] = flag(argv, "--pane")
      return { ok = true, code = 0, stdout = '{"item":"' .. item .. '","action":"none","reason":"working","ops":[]}', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "adapter" and argv[3] == "check" then
      return { ok = true, code = 0, stdout = "adapter: ok\n", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "fetch" then
      return { ok = true, code = 0, stdout = "", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "foreman" and argv[3] == "can-claim" then
      return { ok = true, code = 0, stdout = '{"allow":false,"stopped_by":"quota","reason":"held for the test","quota":{"pool":"claude","window":"seven_day","gate":"weekly pace"}}', stderr = "" }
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
if tick_fn then tick_fn() end

return { logs = logs, pane_states = pane_states }
`
	args := `{"path": "` + filepath.ToSlash(filepath.Join("rex", "foreman.lua")) + `"}`
	out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "do", "-e", harness, "--args", args, "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("rex harness failed: %v\n%s", err, out)
	}
	var res struct {
		Logs       []string          `json:"logs"`
		PaneStates map[string]string `json:"pane_states"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode harness output: %v\nraw: %s", err, out)
	}
	want := map[string]string{"PVTI_1": "alive", "PVTI_2": "alive"}
	if !reflect.DeepEqual(res.PaneStates, want) {
		t.Errorf("pane states = %v, want %v\nlogs:\n%s", res.PaneStates, want, strings.Join(res.Logs, "\n"))
	}
	for _, l := range res.Logs {
		if strings.Contains(l, "rex block ls failed") || strings.Contains(l, "rex session ls failed") {
			t.Errorf("foreman logged a listing failure: %s", l)
		}
	}
}
