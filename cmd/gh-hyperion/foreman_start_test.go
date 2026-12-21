package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lane"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

func TestForemanCanClaimStartSlot(t *testing.T) {
	now := time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)

	t.Run("free slot and full slots against project max_lanes", func(t *testing.T) {
		setClaimClock(t, now)
		e := newLaneEnv(t) // claimAdapter sets max_lanes = 2
		t.Setenv(lane.MaxLanesEnv, "")

		// 0 running of 2: slot_free=true, claim_on_start=true, free_slots=2.
		code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--running", "0", "--json")
		if code != 0 {
			t.Fatalf("running=0: code %d, err %q", code, errb)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("unmarshal: %v in %q", err, out)
		}
		if !d.Allow || d.SlotFree == nil || !*d.SlotFree || d.ClaimOnStart == nil || !*d.ClaimOnStart {
			t.Fatalf("running=0: got %+v in %q", d, out)
		}
		if d.Running == nil || *d.Running != 0 || d.MaxLanes != 2 || d.FreeSlots == nil || *d.FreeSlots != 2 {
			t.Fatalf("running=0 counts: got %+v in %q", d, out)
		}

		// Plain output reports free slots when --running is set.
		code, plain, errb := hyp("foreman", "can-claim", "-C", e.root, "--running", "1")
		if code != 0 || !strings.Contains(plain, "allow") || !strings.Contains(plain, "1 of 2") {
			t.Fatalf("plain running=1: code %d, out %q, err %q", code, plain, errb)
		}

		// 2 running of 2: slot_free=false, claim_on_start=false, free_slots=0.
		code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--running", "2", "--json")
		if code != 0 {
			t.Fatalf("running=2: code %d, err %q", code, errb)
		}
		d = claimGateDecision{}
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("unmarshal: %v in %q", err, out)
		}
		if !d.Allow || d.SlotFree == nil || *d.SlotFree || d.ClaimOnStart == nil || *d.ClaimOnStart {
			t.Fatalf("running=2: got %+v in %q", d, out)
		}
		if d.FreeSlots == nil || *d.FreeSlots != 0 {
			t.Fatalf("running=2 free_slots: got %+v in %q", d, out)
		}

		// Without --running, slot fields are omitted from JSON.
		code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("no --running: code %d, err %q", code, errb)
		}
		if strings.Contains(out, "slot_free") || strings.Contains(out, "claim_on_start") {
			t.Fatalf("unexpected slot fields without --running:\n%s", out)
		}
	})

	t.Run("honours --max-lanes and HYPERION_MAX_LANES", func(t *testing.T) {
		setClaimClock(t, now)
		e := newLaneEnv(t) // project.max_lanes = 2

		// Flag narrows to 1: 1 running means full.
		t.Setenv(lane.MaxLanesEnv, "")
		code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--running", "1", "--max-lanes", "1", "--json")
		if code != 0 {
			t.Fatalf("max-lanes=1: code %d, err %q", code, errb)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if d.SlotFree == nil || *d.SlotFree || d.ClaimOnStart == nil || *d.ClaimOnStart || d.MaxLanes != 1 {
			t.Fatalf("max-lanes=1 with running=1: got %+v", d)
		}

		// Env narrows to 1 when flag omitted: 1 running means full, 0 running means free.
		t.Setenv(lane.MaxLanesEnv, "1")
		code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--running", "1", "--json")
		if code != 0 {
			t.Fatalf("env max_lanes=1: code %d, err %q", code, errb)
		}
		d = claimGateDecision{}
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if d.SlotFree == nil || *d.SlotFree || d.MaxLanes != 1 {
			t.Fatalf("env max_lanes=1 with running=1: got %+v", d)
		}

		// Flag above project ceiling fails.
		code, _, errb = hyp("foreman", "can-claim", "-C", e.root, "--running", "0", "--max-lanes", "3", "--json")
		if code == 0 || !strings.Contains(errb, "exceeds project.max_lanes") {
			t.Fatalf("max-lanes > ceiling: code %d, err %q", code, errb)
		}
		// Negative --running is a usage error (exit 2).
		if code, _, _ := hyp("foreman", "can-claim", "-C", e.root, "--running", "-1"); code != 2 {
			t.Fatalf("running=-1: code %d, want 2", code)
		}
	})

	t.Run("gates on startup: pause, quota, max_claims and until", func(t *testing.T) {
		setClaimClock(t, now)
		e := newLaneEnv(t)
		t.Setenv(lane.MaxLanesEnv, "")

		// Past until: slot_free=true, allow=false, claim_on_start=false.
		code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--running", "0", "--until", now.Add(-time.Minute).Format(time.RFC3339), "--json")
		if code != 0 {
			t.Fatalf("past until: code %d, err %q", code, errb)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if d.Allow || d.StoppedBy != foreman.StopUntil || d.SlotFree == nil || !*d.SlotFree || d.ClaimOnStart == nil || *d.ClaimOnStart {
			t.Fatalf("past until: got %+v in %q", d, out)
		}

		// Budget reached (claims == max_claims): claim_on_start=false.
		code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--running", "0", "--claims", "1", "--max-claims", "1", "--json")
		if code != 0 {
			t.Fatalf("max_claims: code %d, err %q", code, errb)
		}
		d = claimGateDecision{}
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if d.Allow || d.StoppedBy != foreman.StopMaxClaims || d.ClaimOnStart == nil || *d.ClaimOnStart {
			t.Fatalf("max_claims reached: got %+v in %q", d, out)
		}

		// Paused with free slot: allow=false, stopped_by=paused, slot_free=true, claim_on_start=true.
		if code, _, errb := hyp("foreman", "pause", "-C", e.root, "--reason", "release"); code != 0 {
			t.Fatalf("pause: code %d, err %q", code, errb)
		}
		code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--running", "0", "--json")
		if code != 0 {
			t.Fatalf("paused: code %d, err %q", code, errb)
		}
		d = claimGateDecision{}
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if d.Allow || d.StoppedBy != foreman.StopPaused || d.SlotFree == nil || !*d.SlotFree || d.ClaimOnStart == nil || !*d.ClaimOnStart {
			t.Fatalf("paused with free slot: got %+v in %q", d, out)
		}
		if code, _, errb := hyp("foreman", "resume", "-C", e.root); code != 0 {
			t.Fatalf("resume: code %d, err %q", code, errb)
		}

		// Quota closed with free slot: allow=false, stopped_by=quota, slot_free=true, claim_on_start=true.
		poolsBody, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
		if err != nil {
			t.Fatal(err)
		}
		writePoolsConfig(t, string(poolsBody))
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.22, ResetsAt: now.Add(84 * time.Hour), SeenAt: now.Add(-time.Minute), Source: quota.ClaudeSource},
			"five_hour": {Used: 0.10, ResetsAt: now.Add(2 * time.Hour), SeenAt: now.Add(-time.Minute), Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		code, out, errb = hyp("foreman", "can-claim", "-C", e.root, "--running", "0", "--json")
		if code != 0 {
			t.Fatalf("quota closed: code %d, err %q", code, errb)
		}
		d = claimGateDecision{}
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if d.Allow || d.StoppedBy != foreman.StopQuota || d.SlotFree == nil || !*d.SlotFree || d.ClaimOnStart == nil || !*d.ClaimOnStart {
			t.Fatalf("quota closed with free slot: got %+v in %q", d, out)
		}
	})
}

// TestForemanStartClaimStatic verifies that rex/foreman.lua delegates the start-up free-slot
// decision to Go (`hyp foreman can-claim --running ...`) rather than comparing lane counts in Lua.
func TestForemanStartClaimStatic(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{
		`"--running"`,
		`"--max-lanes"`,
		`can_claim_args(true, #rows)`,
		`gate.claim_on_start`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("rex/foreman.lua missing %q", want)
		}
	}
	if strings.Contains(src, "#rows < max_lanes") || strings.Contains(src, "#rows <=") {
		t.Errorf("rex/foreman.lua must not decide free slots with a Lua comparison on #rows")
	}
}

// TestForemanStartClaimLua runs rex/foreman.lua under Rex's Lua 5.1 interpreter with an
// in-memory stub rex table to verify all start-up claiming behaviours:
//   - claim=true with a free slot claims on tick 1 and logs the claim;
//   - claim=false or full slots claims nothing on start;
//   - pause, quota, until and max_claims gates behave identically to post-merge claims;
//   - nothing Ready logs one "nothing claimed" line and goes on watching.
func TestForemanStartClaimLua(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}

	type scenarioResult struct {
		Logs          []string `json:"logs"`
		LaneCalls     int      `json:"lane_calls"`
		FetchCalls    int      `json:"fetch_calls"`
		StartCanClaim []string `json:"start_can_claim"`
	}

	runScenario := func(t *testing.T, luaSnippet string) scenarioResult {
		t.Helper()
		harness := `
local real_json = rex.json
local logs = {}
local lane_calls = 0
local fetch_calls = 0
local start_can_claim = nil
local tick_fn = nil
local probe_fn = nil
local exit_cb = nil
local status_calls = 0
local tick_num = 0
local extra_ticks = 2

local scenario = (function()
` + luaSnippet + `
end)()

local fake_rex = {
  args = scenario.args,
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
      return { ok = true, code = 0, stdout = '{"blocks":[{"label":"hyp:PVTI_1","block_id":"blk1"},{"label":"hyp:PVTI_2","block_id":"blk2"}]}', stderr = "" }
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
      return { ok = true, code = 0, stdout = scenario.status(tick_num), stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "tick" then
      if scenario.tick then
        return { ok = true, code = 0, stdout = scenario.tick(tick_num, argv[#argv]), stderr = "" }
      end
      return { ok = true, code = 0, stdout = '{"item":"' .. argv[#argv] .. '","action":"none","reason":"working","ops":[]}', stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "foreman" and argv[3] == "can-claim" then
      if start_can_claim == nil then
        start_can_claim = argv
      end
      return { ok = true, code = 0, stdout = scenario.can_claim(tick_num, argv), stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "adapter" and argv[3] == "check" then
      return { ok = true, code = 0, stdout = "adapter: ok\n", stderr = "" }
    end
    if argv[1] == "hyp" and argv[2] == "fetch" then
      fetch_calls = fetch_calls + 1
      return { ok = true, code = 0, stdout = "", stderr = "" }
    end
    if argv[1] == "rex" and argv[2] == "do" and argv[3] == "/tmp/lane.lua" then
      lane_calls = lane_calls + 1
      return scenario.lane(tick_num, lane_calls)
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
for _ = 1, (scenario.extra_ticks or extra_ticks) do
  tick_fn()
end
return {
  logs = logs,
  lane_calls = lane_calls,
  fetch_calls = fetch_calls,
  start_can_claim = start_can_claim,
}
`
		foremanPath := filepath.ToSlash(filepath.Join("..", "..", "rex", "foreman.lua"))
		args := `{"path": "` + foremanPath + `"}`
		out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "do", "-e", harness, "--args", args, "--json").CombinedOutput()
		if err != nil {
			t.Fatalf("rex harness failed: %v\n%s", err, out)
		}
		var res scenarioResult
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatalf("decode harness output: %v\nraw: %s", err, out)
		}
		return res
	}

	countLogs := func(logs []string, sub string) int {
		n := 0
		for _, l := range logs {
			if strings.Contains(l, sub) {
				n++
			}
		}
		return n
	}

	hasFlag := func(argv []string, flag, val string) bool {
		for i := 0; i+1 < len(argv); i++ {
			if argv[i] == flag && argv[i+1] == val {
				return true
			}
		}
		return false
	}

	t.Run("claim on start with free slot and Ready item", func(t *testing.T) {
		res := runScenario(t, `
return {
  args = { project = "/tmp/acme", lane = "/tmp/lane.lua", hyp = "hyp", model = "test-model", interval = 5, plan = false, logfile = false, claim = true, max_lanes = 2 },
  status = function(n)
    if n <= 1 then return '[]' end
    return '[{"item":"PVTI_1","ref":"acme/widgets#1","host":"local"}]'
  end,
  can_claim = function(n)
    if n == 0 then return '{"allow":true,"reason":"ok","slot_free":true,"claim_on_start":true,"running":0,"max_lanes":2,"free_slots":2}' end
    return '{"allow":true,"reason":"ok"}'
  end,
  lane = function()
    return { ok = true, code = 0, stdout = '{"item":"PVTI_1","ref":"acme/widgets#1","branch":"feat/first"}', stderr = "" }
  end,
}
`)
		if !hasFlag(res.StartCanClaim, "--running", "0") || !hasFlag(res.StartCanClaim, "--max-lanes", "2") {
			t.Errorf("startup can-claim argv = %v, want --running 0 --max-lanes 2", res.StartCanClaim)
		}
		if res.LaneCalls != 1 || res.FetchCalls != 1 {
			t.Errorf("lane_calls=%d fetch_calls=%d, want 1/1\nlogs:\n%s", res.LaneCalls, res.FetchCalls, strings.Join(res.Logs, "\n"))
		}
		if got := countLogs(res.Logs, "claimed:"); got != 1 {
			t.Errorf("claimed log count = %d, want 1\nlogs:\n%s", got, strings.Join(res.Logs, "\n"))
		}
	})

	t.Run("no claim when claim=false", func(t *testing.T) {
		res := runScenario(t, `
return {
  args = { project = "/tmp/acme", hyp = "hyp", interval = 5, plan = false, logfile = false, claim = false },
  status = function() return '[]' end,
  can_claim = function()
    return '{"allow":true,"reason":"ok","slot_free":true,"claim_on_start":true,"running":0,"max_lanes":2,"free_slots":2}'
  end,
  lane = function() error("must not claim when claim=false") end,
}
`)
		if res.LaneCalls != 0 || res.FetchCalls != 0 {
			t.Errorf("claim=false: lane_calls=%d fetch_calls=%d, want 0/0\nlogs:\n%s", res.LaneCalls, res.FetchCalls, strings.Join(res.Logs, "\n"))
		}
	})

	t.Run("no claim when every slot is taken", func(t *testing.T) {
		res := runScenario(t, `
return {
  args = { project = "/tmp/acme", lane = "/tmp/lane.lua", hyp = "hyp", model = "test-model", interval = 5, plan = false, logfile = false, claim = true },
  status = function()
    return '[{"item":"PVTI_1","ref":"acme/widgets#1","host":"local"},{"item":"PVTI_2","ref":"acme/widgets#2","host":"local"}]'
  end,
  can_claim = function(n)
    if n == 0 then return '{"allow":true,"reason":"ok","slot_free":false,"claim_on_start":false,"running":2,"max_lanes":2,"free_slots":0}' end
    return '{"allow":true,"reason":"ok"}'
  end,
  lane = function() error("must not claim when slots are full") end,
}
`)
		if !hasFlag(res.StartCanClaim, "--running", "2") {
			t.Errorf("startup can-claim argv = %v, want --running 2", res.StartCanClaim)
		}
		if res.LaneCalls != 0 || res.FetchCalls != 0 {
			t.Errorf("slots full: lane_calls=%d fetch_calls=%d, want 0/0\nlogs:\n%s", res.LaneCalls, res.FetchCalls, strings.Join(res.Logs, "\n"))
		}
	})

	t.Run("gated start: paused then resumed", func(t *testing.T) {
		res := runScenario(t, `
return {
  args = { project = "/tmp/acme", lane = "/tmp/lane.lua", hyp = "hyp", model = "test-model", interval = 5, plan = false, logfile = false, claim = true },
  extra_ticks = 2,
  status = function(n)
    if n <= 2 then return '[]' end
    return '[{"item":"PVTI_1","ref":"acme/widgets#1","host":"local"}]'
  end,
  can_claim = function(n)
    if n == 0 then
      return '{"allow":false,"stopped_by":"paused","reason":"paused since 2026-12-19T06:00:00Z: hold","paused":{"since":"2026-12-19T06:00:00Z","reason":"hold"},"slot_free":true,"claim_on_start":true,"running":0,"max_lanes":2,"free_slots":2}'
    elseif n == 1 then
      return '{"allow":false,"stopped_by":"paused","reason":"paused since 2026-12-19T06:00:00Z: hold","paused":{"since":"2026-12-19T06:00:00Z","reason":"hold"}}'
    end
    return '{"allow":true,"reason":"ok"}'
  end,
  lane = function(n)
    if n < 2 then error("claimed while paused on tick " .. tostring(n)) end
    return { ok = true, code = 0, stdout = '{"item":"PVTI_1","ref":"acme/widgets#1"}', stderr = "" }
  end,
}
`)
		if res.LaneCalls != 1 || res.FetchCalls != 1 {
			t.Errorf("paused->resumed: lane_calls=%d fetch_calls=%d, want 1/1\nlogs:\n%s", res.LaneCalls, res.FetchCalls, strings.Join(res.Logs, "\n"))
		}
		if got := countLogs(res.Logs, "pause cleared; claiming resumed"); got != 1 {
			t.Errorf("resume log count = %d, want 1\nlogs:\n%s", got, strings.Join(res.Logs, "\n"))
		}
		if got := countLogs(res.Logs, "claimed:"); got != 1 {
			t.Errorf("claimed log count = %d, want 1\nlogs:\n%s", got, strings.Join(res.Logs, "\n"))
		}
	})

	t.Run("gated start: quota closed logs once then claims on reopen", func(t *testing.T) {
		res := runScenario(t, `
return {
  args = { project = "/tmp/acme", lane = "/tmp/lane.lua", hyp = "hyp", model = "test-model", interval = 5, plan = false, logfile = false, claim = true },
  extra_ticks = 3,
  status = function(n)
    if n <= 3 then return '[]' end
    return '[{"item":"PVTI_1","ref":"acme/widgets#1","host":"local"}]'
  end,
  can_claim = function(n)
    if n == 0 then
      return '{"allow":false,"stopped_by":"quota","reason":"claude seven_day 22% used, pace 35%, resets 2026-12-20T22:00:00Z","quota":{"pool":"claude","window":"seven_day","gate":"weekly pace"},"slot_free":true,"claim_on_start":true,"running":0,"max_lanes":2,"free_slots":2}'
    elseif n <= 2 then
      return '{"allow":false,"stopped_by":"quota","reason":"claude seven_day 22% used, pace 35%, resets 2026-12-20T22:00:00Z","quota":{"pool":"claude","window":"seven_day","gate":"weekly pace"}}'
    end
    return '{"allow":true,"reason":"ok"}'
  end,
  lane = function(n)
    if n < 3 then error("claimed while quota closed on tick " .. tostring(n)) end
    return { ok = true, code = 0, stdout = '{"item":"PVTI_1","ref":"acme/widgets#1"}', stderr = "" }
  end,
}
`)
		if res.LaneCalls != 1 || res.FetchCalls != 1 {
			t.Errorf("quota->reopen: lane_calls=%d fetch_calls=%d, want 1/1\nlogs:\n%s", res.LaneCalls, res.FetchCalls, strings.Join(res.Logs, "\n"))
		}
		if got := countLogs(res.Logs, "not claiming: claude seven_day 22% used, pace 35%"); got != 1 {
			t.Errorf("quota log count = %d, want 1\nlogs:\n%s", got, strings.Join(res.Logs, "\n"))
		}
		if got := countLogs(res.Logs, "quota gates open; claiming resumed"); got != 1 {
			t.Errorf("quota reopen log count = %d, want 1\nlogs:\n%s", got, strings.Join(res.Logs, "\n"))
		}
	})

	t.Run("gated start: until already ended claims nothing", func(t *testing.T) {
		res := runScenario(t, `
return {
  args = { project = "/tmp/acme", lane = "/tmp/lane.lua", hyp = "hyp", model = "test-model", interval = 5, plan = false, logfile = false, claim = true, ["until"] = "2026-12-19T05:00:00Z" },
  status = function() return '[]' end,
  can_claim = function()
    return '{"allow":false,"stopped_by":"until","reason":"claim window ended at 2026-12-19T05:00:00Z","until":"2026-12-19T05:00:00Z","slot_free":true,"claim_on_start":false,"running":0,"max_lanes":2,"free_slots":2}'
  end,
  lane = function() error("must not claim past until") end,
}
`)
		if res.LaneCalls != 0 || res.FetchCalls != 0 {
			t.Errorf("past until: lane_calls=%d fetch_calls=%d, want 0/0\nlogs:\n%s", res.LaneCalls, res.FetchCalls, strings.Join(res.Logs, "\n"))
		}
	})

	t.Run("gated start: max_claims=1 counts the start-up claim", func(t *testing.T) {
		res := runScenario(t, `
return {
  args = { project = "/tmp/acme", lane = "/tmp/lane.lua", hyp = "hyp", model = "test-model", interval = 5, plan = false, logfile = false, claim = true, max_claims = 1 },
  extra_ticks = 2,
  status = function(n)
    if n <= 1 then return '[]' end
    if n == 2 then return '[{"item":"PVTI_1","ref":"acme/widgets#1","host":"local"}]' end
    return '[]'
  end,
  tick = function(n, item)
    if n == 2 and item == "PVTI_1" then
      return '{"item":"PVTI_1","action":"close","reason":"merged","claim_next":false,"claim_blocked":"max_claims","no_claim_reason":"claim budget reached (1 of 1 claims used)","ops":[{"op":"close_pane"}]}'
    end
    return '{"item":"' .. item .. '","action":"none","reason":"working","ops":[]}'
  end,
  can_claim = function(n)
    if n == 0 then return '{"allow":true,"reason":"ok","slot_free":true,"claim_on_start":true,"running":0,"max_lanes":2,"free_slots":2}' end
    if n == 1 then return '{"allow":true,"reason":"ok"}' end
    return '{"allow":false,"stopped_by":"max_claims","reason":"claim budget reached (1 of 1 claims used)"}'
  end,
  lane = function()
    return { ok = true, code = 0, stdout = '{"item":"PVTI_1","ref":"acme/widgets#1"}', stderr = "" }
  end,
}
`)
		if res.LaneCalls != 1 {
			t.Errorf("max_claims=1: lane_calls=%d, want 1\nlogs:\n%s", res.LaneCalls, strings.Join(res.Logs, "\n"))
		}
		if got := countLogs(res.Logs, "claim budget reached (1 of 1 claims used)"); got != 1 {
			t.Errorf("budget reached log count = %d, want 1\nlogs:\n%s", got, strings.Join(res.Logs, "\n"))
		}
	})

	t.Run("nothing Ready logs once and goes on watching", func(t *testing.T) {
		res := runScenario(t, `
return {
  args = { project = "/tmp/acme", lane = "/tmp/lane.lua", hyp = "hyp", model = "test-model", interval = 5, plan = false, logfile = false, claim = true },
  extra_ticks = 3,
  status = function() return '[]' end,
  can_claim = function(n)
    if n == 0 then return '{"allow":true,"reason":"ok","slot_free":true,"claim_on_start":true,"running":0,"max_lanes":2,"free_slots":2}' end
    return '{"allow":true,"reason":"ok"}'
  end,
  lane = function()
    return { ok = false, code = 1, stdout = "", stderr = "claim: nothing to claim: no item is Ready" }
  end,
}
`)
		if res.LaneCalls != 1 {
			t.Errorf("nothing Ready: lane_calls=%d, want 1\nlogs:\n%s", res.LaneCalls, strings.Join(res.Logs, "\n"))
		}
		if got := countLogs(res.Logs, "nothing claimed:"); got != 1 {
			t.Errorf("nothing claimed log count = %d, want 1\nlogs:\n%s", got, strings.Join(res.Logs, "\n"))
		}
	})
}
