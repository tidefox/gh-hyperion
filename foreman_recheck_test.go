package repo

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestForemanRechecksALaneWhenTickSaysSo runs the real rex/foreman.lua under Rex's Lua 5.1
// interpreter with a stub rex table. `hyp tick` answers "none" with recheck_seconds on the
// first look; the foreman schedules one more look at that lane, a second past the time named,
// and makes it. A lane that names no time is not looked at again before the interval.
func TestForemanRechecksALaneWhenTickSaysSo(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}

	run := func(t *testing.T, first string) (calls []string, delays string) {
		t.Helper()
		harness := `
local real_json = rex.json
local first = rex.args.first
local calls = {}
local delays = {}
local later = {}
local probe_fn = nil
local exit_cb = nil
local tick_calls = 0

local fake_rex = {
  args = { project = "/tmp/acme", lane = "/tmp/lane.lua", hyp = "hyp", model = "claude-sonnet-5-5",
           interval = 60, plan = false, logfile = false },
  json = real_json,
  on = function(ev, fn) if ev == "terminal.child_exited" then exit_cb = fn end end,
  session = {
    new_window = function() return { window_id = "w0", block_ids = { "b0" } } end,
    close_window = function() return true end,
  },
  layout = { block = function(t) return t end },
  every = function(sec, fn)
    if sec == 0.5 then probe_fn = fn end
    return { cancel = function() end }
  end,
  after = function(sec, fn) delays[#delays + 1] = sec; later[#later + 1] = fn end,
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
      return { ok = true, code = 0, stdout = "done\n? for shortcuts\n", stderr = "" }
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
        return { ok = true, code = 0, stdout = first, stderr = "" }
      end
      return { ok = true, code = 0, stdout = '{"item":"PVTI_1","action":"none","reason":"working","ops":[]}', stderr = "" }
    end
    error("unexpected exec: " .. table.concat(argv, " "))
  end,
}

local env = setmetatable({ rex = fake_rex, print = function() end }, { __index = _G })
local fn, err = loadfile(rex.args.path)
if not fn then error(err, 0) end
setfenv(fn, env)
fn()

exit_cb({ block_id = "b0" })
probe_fn() -- the start-up tick
-- Whatever was scheduled with rex.after is run now, in order.
local seen = table.concat(delays, ",")
for i = 1, #later do later[i]() end
return { calls = calls, delays = seen }
`
		args, _ := json.Marshal(map[string]string{
			"path":  filepath.ToSlash(filepath.Join("rex", "foreman.lua")),
			"first": first,
		})
		out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "do", "-e", harness, "--args", string(args), "--json").CombinedOutput()
		if err != nil {
			t.Fatalf("rex harness failed: %v\n%s", err, out)
		}
		var res struct {
			Calls  []string `json:"calls"`
			Delays string   `json:"delays"`
		}
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatalf("decode harness output: %v\nraw: %s", err, out)
		}
		return res.Calls, res.Delays
	}

	t.Run("recheck", func(t *testing.T) {
		calls, delays := run(t, `{"item":"PVTI_1","action":"none","reason":"working","recheck_seconds":12,"ops":[]}`)
		if delays != "13" {
			t.Fatalf("delays = %q, want one look at 13 s (12 s and one more)", delays)
		}
		if got := strings.Join(calls, ","); got != "tick:1,tick:2" {
			t.Fatalf("calls = %q, want the lane looked at once more", got)
		}
	})

	t.Run("no recheck", func(t *testing.T) {
		calls, delays := run(t, `{"item":"PVTI_1","action":"none","reason":"working","ops":[]}`)
		if delays != "" {
			t.Fatalf("delays = %q, want none", delays)
		}
		if got := strings.Join(calls, ","); got != "tick:1" {
			t.Fatalf("calls = %q, want a single look", got)
		}
	})
}
