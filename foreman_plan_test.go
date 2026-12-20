package repo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestForemanPlansOffCriticalPathStatic checks rex/foreman.lua without needing a live Rex
// server: the planner runs as a background process (rex.exec.start), never blocks a tick,
// never overlaps a claim, and logs when running and finished.
func TestForemanPlansOffCriticalPathStatic(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if !strings.Contains(src, "rex.exec.start(") {
		t.Fatal("rex/foreman.lua must start hyp plan asynchronously with rex.exec.start")
	}
	if !strings.Contains(src, ":running()") {
		t.Fatal("rex/foreman.lua must poll the planner process with :running() instead of blocking")
	}
	if !strings.Contains(src, "plan: running") {
		t.Fatal("rex/foreman.lua must log when a plan is running")
	}
	if !strings.Contains(src, "plan finished:") {
		t.Fatal("rex/foreman.lua must log when a plan finishes")
	}
	tickIdx := strings.Index(src, "local function tick()")
	if tickIdx < 0 {
		t.Fatal("no tick() in rex/foreman.lua")
	}
	tickBody := src[tickIdx:]
	pollIdx := strings.Index(tickBody, "poll_plan()")
	claimIdx := strings.Index(tickBody, "claim_free_slots(")
	startIdx := strings.Index(tickBody, "start_plan()")
	if pollIdx < 0 || claimIdx < 0 || startIdx < 0 {
		t.Fatalf("tick() must call poll_plan(), claim_free_slots(), and start_plan() (got %d, %d, %d)", pollIdx, claimIdx, startIdx)
	}
	if !(pollIdx < claimIdx && claimIdx < startIdx) {
		t.Fatalf("tick() must poll existing plan, then claim only if idle, then start the next plan (got poll=%d claim=%d start=%d)", pollIdx, claimIdx, startIdx)
	}
}

// TestForemanSlowPlannerDoesNotBlockTickOrOverlapClaim runs rex/foreman.lua against a fake
// hyp whose `plan` takes longer than one tick interval (7s vs 5s). It verifies:
//   - tick 2 watches lanes while the slow plan is still running (no waiting)
//   - no second plan starts while the first is still running
//   - no claim runs while a plan is running; the claim runs on the tick after the plan finishes
//   - the foreman logs when the plan is running and when it finishes
func TestForemanSlowPlannerDoesNotBlockTickOrOverlapClaim(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer probeCancel()
	if err := exec.CommandContext(probeCtx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}

	tmp := t.TempDir()
	projectDir := filepath.Join(tmp, "project")
	stateDir := filepath.Join(tmp, "state")
	for _, d := range []string{projectDir, stateDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	eventsFile := filepath.Join(stateDir, "events.log")
	planActiveFile := filepath.Join(stateDir, "plan.active")
	planCountFile := filepath.Join(stateDir, "plan.count")
	tickCountFile := filepath.Join(stateDir, "tick.count")

	fakeHyp := filepath.Join(tmp, "hyp")
	hypScript := `#!/bin/sh
set -eu
EVENTS='` + eventsFile + `'
ACTIVE='` + planActiveFile + `'
PCOUNT='` + planCountFile + `'
TCOUNT='` + tickCountFile + `'

cmd="${1:-}"
shift || true

case "$cmd" in
  status)
    printf '[{"item":"PVTI_1","ref":"acme/widgets#1","status":"In progress","lane":"1","host":"local","activity":"working","title":"Work"}]\n'
    ;;
  foreman)
    if [ "${1:-}" = "can-claim" ]; then
      printf '{"allow":true}\n'
    else
      exit 1
    fi
    ;;
  fetch)
    exit 0
    ;;
  tick)
    n=0
    if [ -f "$TCOUNT" ]; then
      n=$(cat "$TCOUNT")
    fi
    n=$((n + 1))
    printf '%s' "$n" > "$TCOUNT"
    active=0
    if [ -f "$ACTIVE" ]; then
      active=1
    fi
    printf 'tick %s active=%s\n' "$n" "$active" >> "$EVENTS"
    # On tick 2 (while the slow planner is still running), ask to claim the next item.
    if [ "$n" -eq 2 ]; then
      printf '{"item":"PVTI_1","ref":"acme/widgets#1","action":"close","kind":"merged","reason":"merged","claim_next":true,"ops":[]}\n'
    else
      printf '{"item":"PVTI_1","ref":"acme/widgets#1","action":"none","reason":"working","ops":[]}\n'
    fi
    ;;
  plan)
    if [ -f "$ACTIVE" ]; then
      printf 'plan_overlap\n' >> "$EVENTS"
      echo "another claim or plan is running for this project" >&2
      exit 1
    fi
    n=0
    if [ -f "$PCOUNT" ]; then
      n=$(cat "$PCOUNT")
    fi
    n=$((n + 1))
    printf '%s' "$n" > "$PCOUNT"
    if [ "$n" -eq 1 ]; then
      : > "$ACTIVE"
      printf 'plan_start %s\n' "$n" >> "$EVENTS"
      sleep 7
      printf 'plan_end %s\n' "$n" >> "$EVENTS"
      rm -f "$ACTIVE"
      printf '{"source":"planner","called":true,"cached":false,"up_to_date":false,"acts":[{"op":"reorder","done":true}],"failed":0}\n'
    else
      printf 'plan_cached %s\n' "$n" >> "$EVENTS"
      printf '{"source":"cache","called":false,"cached":true,"up_to_date":true,"acts":[],"failed":0}\n'
    fi
    ;;
  *)
    echo "unexpected hyp command: $cmd $*" >&2
    exit 1
    ;;
esac
`
	if err := os.WriteFile(fakeHyp, []byte(hypScript), 0o755); err != nil {
		t.Fatal(err)
	}

	fakeLane := filepath.Join(tmp, "lane.lua")
	laneScript := `
local active_path = '` + planActiveFile + `'
local events_path = '` + eventsFile + `'
local f = io.open(active_path, 'r')
local active = 0
if f then
  f:close()
  active = 1
end
local ef = assert(io.open(events_path, 'a'))
ef:write('claim active=' .. tostring(active) .. '\n')
ef:close()
if active == 1 then
  error('claim ran while plan was active', 0)
end
return { item = 'PVTI_2', ref = 'acme/widgets#2' }
`
	if err := os.WriteFile(fakeLane, []byte(laneScript), 0o644); err != nil {
		t.Fatal(err)
	}

	// interval=5 is the foreman's minimum; 14s gives tick 1 (~0s), tick 2 (~5s, while the 7s
	// plan is still running), plan finish (~7s), and tick 3 (~10s, reaps plan and claims).
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "rex", "--autostart=false", "do",
		filepath.Join("rex", "foreman.lua"),
		"project="+projectDir,
		"lane="+fakeLane,
		"hyp="+fakeHyp,
		"model=test-model",
		"interval=5",
		"--for", "14s",
	)
	outBytes, err := cmd.CombinedOutput()
	out := string(outBytes)
	if err != nil && !strings.Contains(out, "started:") {
		t.Fatalf("foreman failed to start: %v\n%s", err, out)
	}

	evBytes, err := os.ReadFile(eventsFile)
	if err != nil {
		t.Fatalf("read events: %v\nforeman output:\n%s", err, out)
	}
	events := strings.Split(strings.TrimSpace(string(evBytes)), "\n")
	t.Logf("events:\n%s\nforeman output:\n%s", strings.Join(events, "\n"), out)

	if strings.Contains(string(evBytes), "plan_overlap") {
		t.Fatalf("a second plan started while the first was still running:\n%s", evBytes)
	}
	if strings.Contains(string(evBytes), "claim active=1") {
		t.Fatalf("a claim ran while the planner was still running:\n%s", evBytes)
	}

	idxOf := func(prefix string) int {
		for i, line := range events {
			if strings.HasPrefix(line, prefix) {
				return i
			}
		}
		return -1
	}

	planStart := idxOf("plan_start 1")
	tick2 := idxOf("tick 2 active=1")
	planEnd := idxOf("plan_end 1")
	claimIdx := idxOf("claim active=0")

	if planStart < 0 || planEnd < 0 {
		t.Fatalf("missing plan_start/plan_end in events:\n%s", evBytes)
	}
	if tick2 < 0 || !(planStart < tick2 && tick2 < planEnd) {
		t.Fatalf("expected tick 2 to watch lanes while plan 1 was still running (plan_start=%d tick2=%d plan_end=%d):\n%s", planStart, tick2, planEnd, evBytes)
	}
	if claimIdx < 0 || claimIdx < planEnd {
		t.Fatalf("expected claim to run only after plan 1 finished (plan_end=%d claim=%d):\n%s", planEnd, claimIdx, evBytes)
	}
	if !strings.Contains(out, "plan: running") {
		t.Errorf("foreman log should say when a plan is running:\n%s", out)
	}
	if !strings.Contains(out, "plan finished: planner, one call; 1 writes, 0 failed") {
		t.Errorf("foreman log should say when a plan finished:\n%s", out)
	}
}
