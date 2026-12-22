package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// TestPushHoldsItsLaneAgainstTickAndSecondPush: while one `hyp push` of a lane is in
// commands.pre_pr, `hyp tick` plans nothing for the lane and a second push (a restarted
// foreman's, or a person's) is refused without being journaled as a failed push. The kernel
// holds the lock, so it is gone with the process that took it.
func TestPushHoldsItsLaneAgainstTickAndSecondPush(t *testing.T) {
	dir := t.TempDir()
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	prePR := ": >" + started + "; i=0; while [ ! -f " + release + " ] && [ $i -lt 600 ]; do sleep 0.05; i=$((i+1)); done; exit 1"
	adapter := strings.Replace(claimAdapter, "[commands]\n", "[commands]\npre_pr = "+strconv.Quote(prePR)+"\n", 1)
	if adapter == claimAdapter {
		t.Fatal("claimAdapter has no [commands] table")
	}
	e := newLaneEnvWith(t, adapter)
	head := e.commit(t)
	// The item is tier M: with its head already read by the reviewer step, the next act is the push.
	if _, err := e.jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindReviewerSkipped, map[string]any{"sha": head, "why": "off"}); err != nil {
		t.Fatal(err)
	}
	e.beat(t, hook.Beat{Event: "Stop"})

	if s := e.tick(t, "alive", "done\n"); s.Action != foreman.ActPush {
		t.Fatalf("before the push: %+v", s)
	}

	push := func() (int, string) {
		var out, errb bytes.Buffer
		code := run([]string{"push", "-C", e.info.Worktree}, &out, &errb)
		return code, errb.String()
	}
	type result struct {
		code int
		err  string
	}
	done := make(chan result, 1)
	go func() {
		code, errText := push()
		done <- result{code, errText}
	}()
	defer os.WriteFile(release, nil, 0o644)
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case res := <-done:
			t.Fatalf("the push ended before commands.pre_pr ran: code %d, err %q", res.code, res.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("commands.pre_pr did not start")
		}
	}

	if s := e.tick(t, "alive", "done\n"); s.Action != foreman.ActNone || len(s.Ops) != 0 || !strings.Contains(s.Reason, "push is running") {
		t.Errorf("tick during the push: %+v", s)
	}
	journaled := func() string {
		es, err := e.jr.Read("acme-widgets", "PVTI_claim0102")
		if err != nil {
			t.Fatal(err)
		}
		var kinds []string
		for _, en := range es {
			kinds = append(kinds, en.Kind)
		}
		return strings.Join(kinds, " ")
	}
	before := journaled()
	if code, errText := push(); code != 1 || !strings.Contains(errText, "another push of this lane is running") {
		t.Errorf("second push: code %d, err %q", code, errText)
	}
	if after := journaled(); after != before {
		t.Errorf("the refused push was journaled: %q, then %q", before, after)
	}

	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	res := <-done
	if res.code != 1 || !strings.Contains(res.err, "commands.pre_pr failed") {
		t.Fatalf("first push: code %d, err %q", res.code, res.err)
	}
	// The push is over, so the lane is planned again: its failed pre_pr wakes it.
	if s := e.tick(t, "alive", "done\n"); strings.Contains(s.Reason, "push is running") || s.Action == foreman.ActNone {
		t.Errorf("tick after the push: %+v", s)
	}
}

// ---- the foreman's script, under Rex's Lua with a stubbed rex table ----

func needRex(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}
}

// pushHarness loads rex/foreman.lua against a fake rex. Lanes PVTI_1..PVTI_n each plan a
// push until theirs has succeeded. A background process runs until the scenario finishes it,
// or until it is waited for. rex.after only queues: `timers()` runs what is due.
const pushHarness = `
local real_json = rex.json
local lanes, once = rex.args.lanes, rex.args.once
local events, logs, procs = {}, {}, {}
local pushed, queued = {}, {}
local tick_fn, probe_fn, exit_cb

local function event(s) events[#events + 1] = s end
local function ok(stdout) return { ok = true, code = 0, stdout = stdout, stderr = "" } end

local function run(argv)
  local cmd = argv[1] .. " " .. tostring(argv[2])
  if cmd == "rex session" then return ok('{"sessions":[{"session_id":"session:a"}]}') end
  if cmd == "rex block" then
    if argv[3] == "call" then return ok('{"child":true}') end
    return ok('{"blocks":[]}')
  end
  if cmd == "rex do" then event("claim") return ok('{"item":"PVTI_9"}') end
  if cmd == "hyp status" then
    local rows = {}
    for i = 1, lanes do rows[i] = '{"item":"PVTI_' .. i .. '","ref":"acme/widgets#' .. i .. '","host":"local"}' end
    return ok("[" .. table.concat(rows, ",") .. "]")
  end
  if cmd == "hyp foreman" then
    local running, armed = false, false
    for _, a in ipairs(argv) do
      running = running or a == "--running"
      armed = armed or a == "--armed"
    end
    return ok('{"allow":true,"claim_on_start":true' .. (running and (',"try_claim":' .. tostring(armed)) or "") .. '}')
  end
  if cmd == "hyp fetch" or cmd == "hyp adapter" then return ok("") end
  if cmd == "hyp tick" then
    local item = argv[#argv]
    event("tick " .. item)
    if pushed[item] and not rex.args.always_push then
      return ok('{"item":"' .. item .. '","action":"none","reason":"checks pending","ops":[]}')
    end
    return ok('{"item":"' .. item .. '","action":"push","reason":"commits not pushed","ops":[{"op":"hyp","argv":["push","-C","/tmp/' .. item .. '"]}]}')
  end
  error("unexpected blocking exec: " .. table.concat(argv, " "), 0)
end

local function start(argv, opts)
  if argv[2] ~= "push" then error("unexpected start: " .. table.concat(argv, " "), 0) end
  local item = argv[4]:sub(6)
  event("start " .. item .. " timeout=" .. tostring(opts and opts.timeout))
  local proc = { pid = 1, item = item }
  local result = nil
  function proc.finish(r)
    result = r or ok("push: opened #7\n")
    if result.ok then pushed[item] = true end
    event("end " .. item)
  end
  function proc:running() return result == nil end
  function proc:wait()
    if result == nil then proc.finish() end
    return result
  end
  procs[item] = proc
  return proc
end

local fake_rex = {
  args = { project = "/tmp/acme", lane = "/tmp/lane.lua", hyp = "hyp", model = "m", interval = 5,
    plan = false, logfile = false, once = once },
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
  after = function(_, fn) queued[#queued + 1] = fn end,
  sleep = function() end,
  stop = function() event("stop") end,
  exec = setmetatable({ start = start }, { __call = function(_, argv) return run(argv) end }),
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

local function timers()
  local due = queued
  queued = {}
  for _, f in ipairs(due) do f() end
end
local function tick() tick_fn() end
local function finish(item, r) procs[item].finish(r) end
local function mark(s) event("-- " .. s) end

probe_fn()
`

type scriptRun struct {
	Events []string `json:"events"`
	Logs   []string `json:"logs"`
}

// section is the events between the mark named from and the next mark.
func (r scriptRun) section(from string) []string {
	var out []string
	in := from == ""
	for _, ev := range r.Events {
		if strings.HasPrefix(ev, "-- ") {
			if in {
				break
			}
			in = ev == "-- "+from
			continue
		}
		if in {
			out = append(out, ev)
		}
	}
	return out
}

func (r scriptRun) log() string { return strings.Join(r.Logs, "\n") }

func runPushScript(t *testing.T, args map[string]any, steps string) scriptRun {
	t.Helper()
	needRex(t)
	args["path"] = filepath.ToSlash(filepath.Join("..", "..", "rex", "foreman.lua"))
	b, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	script := pushHarness + steps + "\nreturn { events = events, logs = logs }\n"
	out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "do", "-e", script, "--args", string(b), "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("rex harness failed: %v\n%s", err, out)
	}
	var res scriptRun
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode harness output: %v\n%s", err, out)
	}
	return res
}

func wantEvents(t *testing.T, r scriptRun, section string, want ...string) {
	t.Helper()
	got := r.section(section)
	if strings.Join(got, "; ") != strings.Join(want, "; ") {
		t.Errorf("%q: events\n  got  %s\n  want %s", section, strings.Join(got, "; "), strings.Join(want, "; "))
	}
}

// Pushes start in the background, two at most; the tick goes on to the other lanes and the
// claim; a lane whose push runs is not looked at; a finished push frees its slot at once.
func TestForemanRunsPushesInTheBackground(t *testing.T) {
	r := runPushScript(t, map[string]any{"lanes": 3}, `
mark("second tick")
tick()
mark("nothing finished")
timers()
mark("one finished")
finish("PVTI_1")
timers()
mark("the rest finished")
finish("PVTI_2", { ok = false, code = 1, stdout = "", stderr = "push: refused by the fake\n" })
finish("PVTI_3", { ok = false, code = -1, stdout = "", stderr = "", timed_out = true })
timers()
`)
	wantEvents(t, r, "",
		"tick PVTI_1", "start PVTI_1 timeout=7500",
		"tick PVTI_2", "start PVTI_2 timeout=7500",
		"tick PVTI_3", // two pushes run already
		"claim")
	wantEvents(t, r, "second tick", "tick PVTI_3")
	wantEvents(t, r, "nothing finished")
	// The finished lane is looked at again at once (to arm auto-merge), and the waiting one
	// takes the free slot without waiting for the interval.
	wantEvents(t, r, "one finished", "end PVTI_1", "tick PVTI_1", "tick PVTI_3", "start PVTI_3 timeout=7500")
	wantEvents(t, r, "the rest finished", "end PVTI_2", "end PVTI_3")

	log := r.log()
	for _, want := range []string{
		"PVTI_2 stopped: op 1 (hyp) failed: push: refused by the fake",
		"PVTI_3 stopped: op 1 (hyp) failed: timed out after 7500s",
		"PVTI_1 push finished",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	if n := strings.Count(log, "PVTI_3 push waits"); n != 1 {
		t.Errorf("the wait is logged %d times, want once:\n%s", n, log)
	}
}

// A tick reaps a finished push itself and then looks at its lane again.
func TestForemanTickReapsAFinishedPush(t *testing.T) {
	r := runPushScript(t, map[string]any{"lanes": 1}, `
mark("after")
finish("PVTI_1")
tick()
`)
	wantEvents(t, r, "after", "end PVTI_1", "tick PVTI_1")
}

// The look right after a push never starts the next one: that is left to the interval, so a
// push that hyp tick keeps asking for cannot run in a tight loop.
func TestForemanFollowUpDoesNotPushAgain(t *testing.T) {
	r := runPushScript(t, map[string]any{"lanes": 1, "always_push": true}, `
mark("finished")
finish("PVTI_1")
timers()
mark("interval")
tick()
`)
	wantEvents(t, r, "finished", "end PVTI_1", "tick PVTI_1")
	wantEvents(t, r, "interval", "tick PVTI_1", "start PVTI_1 timeout=7500")
}

// once=true waits for every push, the waiting one included, before the script stops: Rex
// stops a script's commands with it.
func TestForemanOnceWaitsForItsPushes(t *testing.T) {
	r := runPushScript(t, map[string]any{"lanes": 3, "once": true}, "")
	got := strings.Join(r.section(""), "; ")
	for _, item := range []string{"PVTI_1", "PVTI_2", "PVTI_3"} {
		if strings.Count(got, "start "+item) != 1 || strings.Count(got, "end "+item) != 1 {
			t.Errorf("%s: want one push, started and ended: %s", item, got)
		}
	}
	if !strings.HasSuffix(got, "; stop") || strings.Index(got, "start PVTI_3") < strings.Index(got, "end PVTI_1") {
		t.Errorf("events: %s", got)
	}
}

// ---- the foreman's script, under the real rex ----

// TestForemanSlowPushDoesNotHoldUpOtherLanesOrClaims runs rex/foreman.lua against a fake hyp
// whose `push` takes longer than the interval (7s vs 5s): the other lane is ticked and the
// free slot claimed while it runs, its own lane is not ticked, and it is looked at again when
// it ends.
func TestForemanSlowPushDoesNotHoldUpOtherLanesOrClaims(t *testing.T) {
	needRex(t)
	tmp := t.TempDir()
	events := filepath.Join(tmp, "events.log")
	donePush := filepath.Join(tmp, "pushed")

	fakeHyp := filepath.Join(tmp, "hyp")
	hypScript := `#!/bin/sh
set -eu
E='` + events + `'
D='` + donePush + `'
case "$1" in
  status) printf '[{"item":"PVTI_1","host":"local"},{"item":"PVTI_2","host":"local"}]\n' ;;
  foreman)
    case " $* " in
      *" --armed "*) printf '{"allow":true,"claim_on_start":true,"try_claim":true}\n' ;;
      *" --running "*) printf '{"allow":true,"claim_on_start":true,"try_claim":false}\n' ;;
      *) printf '{"allow":true}\n' ;;
    esac ;;
  fetch|adapter) ;;
  tick)
    for item in "$@"; do :; done
    echo "tick $item" >>"$E"
    if [ "$item" = PVTI_1 ] && [ ! -f "$D" ]; then
      printf '{"item":"PVTI_1","action":"push","ops":[{"op":"hyp","argv":["push","-C","/tmp/acme-1"]}]}\n'
    else
      printf '{"item":"%s","action":"none","ops":[]}\n' "$item"
    fi ;;
  push)
    echo "push_start" >>"$E"
    sleep 7
    : >"$D"
    echo "push_end" >>"$E" ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(fakeHyp, []byte(hypScript), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeLane := filepath.Join(tmp, "lane.lua")
	laneScript := `
local f = assert(io.open('` + events + `', 'a'))
f:write('claim\n')
f:close()
return { item = 'PVTI_3' }
`
	if err := os.WriteFile(fakeLane, []byte(laneScript), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "do",
		filepath.Join("..", "..", "rex", "foreman.lua"),
		"project="+tmp, "lane="+fakeLane, "hyp="+fakeHyp, "model=m", "interval=5", "plan=false", "logfile=false",
		"--for", "14s").CombinedOutput()
	if err != nil && !strings.Contains(string(out), "started:") {
		t.Fatalf("foreman failed to start: %v\n%s", err, out)
	}
	b, err := os.ReadFile(events)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("events:\n%s\nforeman:\n%s", b, out)
	all := string(b)
	start, end := strings.Index(all, "push_start\n"), strings.Index(all, "push_end\n")
	if start < 0 || end < start || strings.Count(all, "push_start") != 1 {
		t.Fatalf("want one push, started and ended:\n%s", all)
	}
	during, after := all[start:end], all[end:]
	// Tick 1 goes on to lane 2 and the claim, and tick 2 (~5s) still finds the push running.
	if strings.Count(during, "tick PVTI_2") < 2 || !strings.Contains(during, "claim") {
		t.Errorf("lane 2 and the claim were held up by the push:\n%s", all)
	}
	if strings.Contains(during, "tick PVTI_1") {
		t.Errorf("the pushing lane was ticked while its push ran:\n%s", all)
	}
	if !strings.Contains(after, "tick PVTI_1") {
		t.Errorf("the lane was not looked at again after its push:\n%s", all)
	}
}
