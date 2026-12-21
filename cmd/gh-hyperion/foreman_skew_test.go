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

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// skewAdapter is an adapter from a newer hyp: it names a key this binary does not know.
const skewAdapter = goodAdapter + "\n[review]\nfuture_key = \"x\"\n"

// The foreman's skew check rests on `hyp adapter check` telling an adapter this hyp cannot
// read (exit 1, the reasons on standard output) from a missing one (exit 2).
func TestAdapterCheckSaysUnknownKeyWithExitOne(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(skewAdapter), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errb := hyp("adapter", "check", "-C", root)
	if code != 1 || !strings.Contains(out, "unknown key") || !strings.Contains(out, "future_key") {
		t.Fatalf("adapter check with an unknown key: code %d, out %q, err %q", code, out, errb)
	}
}

// A lane's verify hook that cannot load the adapter because it is newer than this hyp says so,
// and it is not the lane's fault: no verify_failed entry (which counts toward the lane's
// tries), no failure entry, and the verify command never runs.
func TestHookVerifyOnNewerAdapterIsNotTheLanesFault(t *testing.T) {
	wt, jr := hookLane(t)
	rec, err := lanerec.ReadState(jr, "acme-widgets", "PVTI_h1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rec.Root, ".hyperion.toml"), []byte(skewAdapter), 0o644); err != nil {
		t.Fatal(err)
	}
	var ran []string
	old := verifyRunner
	t.Cleanup(func() { verifyRunner = old })
	verifyRunner = func(_ context.Context, dir, command string, _ time.Duration) (string, int, bool) {
		ran = append(ran, command)
		return "", 0, false
	}
	stop := hookJSON(map[string]any{"cwd": wt, "session_id": "s1", "hook_event_name": "Stop"})
	// Three stops: more than the two tries a failing verify allows.
	for i := 0; i < 3; i++ {
		code, out, _ := runHook("verify", stop)
		var ans map[string]any
		if err := json.Unmarshal([]byte(out), &ans); err != nil || code != 0 {
			t.Fatalf("stop %d: code %d, out %q, %v", i, code, out, err)
		}
		msg, _ := ans["systemMessage"].(string)
		if ans["decision"] != nil || !strings.Contains(msg, "the adapter on main is newer than this hyp, rebuild it") || !strings.Contains(msg, "future_key") {
			t.Fatalf("stop %d: %q", i, out)
		}
		if strings.Contains(msg, "failed") {
			t.Errorf("stop %d blames the lane: %q", i, msg)
		}
	}
	if len(ran) != 0 {
		t.Errorf("verify ran against an adapter that did not load: %v", ran)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_h1")
	for _, e := range es {
		if e.Kind == lanerec.KindVerifyFailed || e.Kind == lanerec.KindFailure {
			t.Errorf("a skewed adapter was counted against the lane: %+v", e)
		}
	}
}

// With the adapter readable again, the same lane verifies as before and starts with all its
// tries.
func TestHookVerifyAfterRebuildCountsTriesFromZero(t *testing.T) {
	wt, jr := hookLane(t)
	rec, _ := lanerec.ReadState(jr, "acme-widgets", "PVTI_h1")
	path := filepath.Join(rec.Root, ".hyperion.toml")
	os.WriteFile(path, []byte(skewAdapter), 0o644)
	stop := hookJSON(map[string]any{"cwd": wt, "session_id": "s1", "hook_event_name": "Stop"})
	runHook("verify", stop)
	runHook("verify", stop)
	os.WriteFile(path, []byte(goodAdapter), 0o644)
	old := verifyRunner
	t.Cleanup(func() { verifyRunner = old })
	verifyRunner = func(_ context.Context, dir, command string, _ time.Duration) (string, int, bool) {
		return "FAIL", 1, false
	}
	_, out, _ := runHook("verify", stop)
	var ans map[string]any
	if err := json.Unmarshal([]byte(out), &ans); err != nil || ans["decision"] != "block" {
		t.Fatalf("first real failure must block for a retry, not end the lane: %q (%v)", out, err)
	}
}

// The foreman, after `hyp fetch --ff`, runs `hyp adapter check`; when main's adapter does not
// load it claims nothing, says why once, and claims again once it loads.
func TestForemanHaltsClaimsWhenMainsAdapterIsNewer(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}

	harness := `
local real_json = rex.json
local logs = {}
local claims = 0
local check_calls = 0
local order = {}
local tick_fn, probe_fn, exit_cb = nil, nil, nil

local function ok(out) return { ok = true, code = 0, stdout = out or "", stderr = "" } end

local fake_rex = {
  args = { project = "/tmp/acme", lane = "/tmp/lane.lua", hyp = "hyp", model = "claude-sonnet-5-5",
    interval = 5, plan = false, logfile = false },
  json = real_json,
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
    if argv[1] == "rex" and argv[2] == "session" then return ok('{"sessions":[{"session_id":"session:a"}]}') end
    if argv[1] == "rex" and argv[2] == "block" then return ok('{"blocks":[]}') end
    if argv[1] == "rex" and argv[2] == "do" and argv[3] == "/tmp/lane.lua" then
      claims = claims + 1
      return ok('{"item":"PVTI_3","branch":"feat/next"}')
    end
    if argv[1] == "hyp" and argv[2] == "status" then return ok("[]") end
    if argv[1] == "hyp" and argv[2] == "fetch" then
      order[#order + 1] = "fetch"
      return ok()
    end
    if argv[1] == "hyp" and argv[2] == "adapter" and argv[3] == "check" then
      order[#order + 1] = "check"
      check_calls = check_calls + 1
      if check_calls <= 3 then
        return { ok = false, code = 1, stdout = "adapter: .hyperion.toml:9: review.future_key: unknown key\n", stderr = "" }
      end
      return ok("adapter: ok\n")
    end
    if argv[1] == "hyp" and argv[2] == "foreman" and argv[3] == "can-claim" then
      return ok('{"allow":true,"reason":"ok","claim_on_start":true,"try_claim":' .. tostring(claims == 0) .. ',"free_slots":1}')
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
local claims_while_skewed = claims
for _ = 1, 4 do tick_fn() end

return { logs = logs, claims = claims, claims_while_skewed = claims_while_skewed, order = order, check_calls = check_calls }
`
	args := `{"path": "` + filepath.ToSlash(script) + `"}`
	out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "do", "-e", harness, "--args", args, "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("rex harness failed: %v\n%s", err, out)
	}
	var res struct {
		Logs              []string `json:"logs"`
		Claims            int      `json:"claims"`
		ClaimsWhileSkewed int      `json:"claims_while_skewed"`
		Order             []string `json:"order"`
		CheckCalls        int      `json:"check_calls"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode harness output: %v\nraw: %s", err, out)
	}
	all := strings.Join(res.Logs, "\n")
	count := func(sub string) int { return strings.Count(all, sub) }

	if res.ClaimsWhileSkewed != 0 {
		t.Errorf("claimed %d while main's adapter did not load\n%s", res.ClaimsWhileSkewed, all)
	}
	if res.Claims != 1 {
		t.Errorf("claims = %d, want 1 once the adapter loads\n%s", res.Claims, all)
	}
	if res.CheckCalls < 4 {
		t.Errorf("adapter check ran %d times, want one per claim attempt (at least 4)\n%s", res.CheckCalls, all)
	}
	if len(res.Order) < 2 || res.Order[0] != "fetch" || res.Order[1] != "check" {
		t.Errorf("the check must follow the fetch, got %v", res.Order)
	}
	for _, tc := range []struct {
		sub  string
		want int
	}{
		{"the adapter on main is newer than this hyp, rebuild it", 1},
		{"future_key", 1},
		{"claiming resumed", 1},
		{"claimed:", 1},
	} {
		if got := count(tc.sub); got != tc.want {
			t.Errorf("log count for %q = %d, want %d\n%s", tc.sub, got, tc.want, all)
		}
	}
}
