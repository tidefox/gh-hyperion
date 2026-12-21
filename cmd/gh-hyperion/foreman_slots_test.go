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
)

// tryClaimOut is the part of `hyp foreman can-claim --json` the claim loop reads.
type tryClaimOut struct {
	FreeSlots *int   `json:"free_slots"`
	TryClaim  *bool  `json:"try_claim"`
	TryReason string `json:"try_reason"`
	ReadyKey  string `json:"ready_key"`
}

func canClaimTry(t *testing.T, root string, extra ...string) tryClaimOut {
	t.Helper()
	args := append([]string{"foreman", "can-claim", "-C", root, "--json"}, extra...)
	code, out, errb := hyp(args...)
	if code != 0 {
		t.Fatalf("can-claim %v: code %d, err %q", extra, code, errb)
	}
	var d tryClaimOut
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("unmarshal: %v in %q", err, out)
	}
	return d
}

// TestForemanCanClaimTryClaim checks the claim loop's question to Go: with --running, can-claim
// says whether to try a claim now, backs off after "nothing claimed" until Ready changes, the
// backoff passes or a start or close arms a claim, and reports the Ready key from the snapshot.
func TestForemanCanClaimTryClaim(t *testing.T) {
	now := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	setClaimClock(t, now)
	e := newLaneEnv(t) // claimAdapter sets max_lanes = 2
	t.Setenv(lane.MaxLanesEnv, "")

	snap := foreman.Snapshot{Version: foreman.SnapshotVersion, Project: "acme-widgets", Taken: now,
		Items: []foreman.SnapshotItem{{ID: "PVTI_a", Status: "Ready"}, {ID: "PVTI_b", Status: "In progress"}}}
	if err := foreman.WriteSnapshot(e.jr, snap); err != nil {
		t.Fatal(err)
	}
	key := foreman.ReadyKey(snap)

	d := canClaimTry(t, e.root, "--running", "0")
	if d.TryClaim == nil || !*d.TryClaim || d.FreeSlots == nil || *d.FreeSlots != 2 || d.ReadyKey != key {
		t.Fatalf("two free slots: got %+v, want try with ready_key %q", d, key)
	}
	if d = canClaimTry(t, e.root, "--running", "2", "--armed"); d.TryClaim == nil || *d.TryClaim {
		t.Fatalf("no free slot: got %+v, want no try", d)
	}
	idle := now.Add(-time.Minute).Format(time.RFC3339)
	if d = canClaimTry(t, e.root, "--running", "1", "--idle-since", idle, "--idle-ready", key); *d.TryClaim {
		t.Fatalf("idle, Ready unchanged: got %+v, want no try", d)
	}
	if d = canClaimTry(t, e.root, "--running", "1", "--idle-since", idle, "--idle-ready", "other"); !*d.TryClaim {
		t.Fatalf("idle, Ready changed: got %+v, want try", d)
	}
	if d = canClaimTry(t, e.root, "--running", "1", "--idle-since", idle, "--idle-ready", key, "--armed"); !*d.TryClaim {
		t.Fatalf("idle but armed by a close: got %+v, want try", d)
	}
	old := now.Add(-foreman.ClaimIdleBackoff).Format(time.RFC3339)
	if d = canClaimTry(t, e.root, "--running", "1", "--idle-since", old, "--idle-ready", key); !*d.TryClaim {
		t.Fatalf("idle past the backoff: got %+v, want try", d)
	}
	if code, _, _ := hyp("foreman", "can-claim", "-C", e.root, "--running", "1", "--idle-since", "yesterday"); code != 2 {
		t.Fatalf("a bad --idle-since must be a usage error, got code %d", code)
	}
}

// slotsFakeHyp is a fake hyp for the live claim-loop tests: status lists one local lane per
// claim the fake lane made, tick does nothing, and can-claim answers as Go would for a lane
// width of 2 (try while a slot is free and the loop is not idle, or a close armed it). Every
// can-claim call is written to the events file.
func slotsFakeHyp(t *testing.T, tmp, events, count string) string {
	t.Helper()
	script := `#!/bin/sh
set -eu
EVENTS='` + events + `'
COUNT='` + count + `'
n=0
if [ -f "$COUNT" ]; then n=$(cat "$COUNT"); fi
cmd="${1:-}"; shift || true
case "$cmd" in
  status)
    printf '['
    i=1
    while [ "$i" -le "$n" ]; do
      [ "$i" -gt 1 ] && printf ','
      printf '{"item":"PVTI_%s","ref":"acme/widgets#%s","status":"In progress","lane":"%s","host":"local","activity":"working","title":"Work"}' "$i" "$i" "$i"
      i=$((i + 1))
    done
    printf ']\n'
    ;;
  tick)
    printf '{"item":"PVTI_1","ref":"acme/widgets#1","action":"none","reason":"working","ops":[]}\n'
    ;;
  fetch)
    exit 0
    ;;
  foreman)
    [ "${1:-}" = "can-claim" ] || exit 1
    shift
    running=""; armed=0; idle=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --running) running="$2"; shift ;;
        --armed) armed=1 ;;
        --idle-since) idle="$2"; shift ;;
      esac
      shift
    done
    if [ -z "$running" ]; then printf '{"allow":true}\n'; exit 0; fi
    free=$((2 - running)); [ "$free" -lt 0 ] && free=0
    try=false
    if [ "$free" -gt 0 ] && { [ "$armed" = 1 ] || [ -z "$idle" ]; }; then try=true; fi
    start=false; [ "$free" -gt 0 ] && start=true
    printf 'can-claim running=%s armed=%s idle=%s try=%s\n' "$running" "$armed" "${idle:+yes}" "$try" >> "$EVENTS"
    printf '{"allow":true,"slot_free":%s,"claim_on_start":%s,"running":%s,"max_lanes":2,"free_slots":%s,"try_claim":%s,"try_reason":"fake","ready_key":"k"}\n' "$start" "$start" "$running" "$free" "$try"
    ;;
  *)
    echo "unexpected hyp command: $cmd $*" >&2
    exit 1
    ;;
esac
`
	p := filepath.Join(tmp, "hyp")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// runSlotsForeman runs rex/foreman.lua with the fake hyp and lane script for about two ticks.
func runSlotsForeman(t *testing.T, tmp, fakeHyp, laneScript string) string {
	t.Helper()
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	probe, cancelProbe := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelProbe()
	if err := exec.CommandContext(probe, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}
	project := filepath.Join(tmp, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	lanePath := filepath.Join(tmp, "lane.lua")
	if err := os.WriteFile(lanePath, []byte(laneScript), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "rex", "--autostart=false", "do",
		filepath.Join("..", "..", "rex", "foreman.lua"),
		"project="+project, "lane="+lanePath, "hyp="+fakeHyp,
		"model=test-model", "plan=false", "logfile=false", "max_lanes=2", "interval=5",
		"--for", "12s",
	)
	out, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(out), "started:") {
		t.Fatalf("foreman failed to start: %v\n%s", err, out)
	}
	return string(out)
}

func readEvents(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// countLines counts the event lines that start with prefix.
func countLines(events, prefix string) int {
	n := 0
	for _, l := range strings.Split(events, "\n") {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

// TestForemanFillsEveryFreeSlot: with two free slots at start, the foreman claims twice, then
// stops at the lane width.
func TestForemanFillsEveryFreeSlot(t *testing.T) {
	tmp := t.TempDir()
	events := filepath.Join(tmp, "events.log")
	count := filepath.Join(tmp, "count")
	fakeHyp := slotsFakeHyp(t, tmp, events, count)
	laneScript := `
local count_path, events_path = '` + count + `', '` + events + `'
local f = io.open(count_path, 'r')
local n = 0
if f then n = tonumber(f:read('*a')) or 0; f:close() end
n = n + 1
f = assert(io.open(count_path, 'w')); f:write(tostring(n)); f:close()
local ef = assert(io.open(events_path, 'a')); ef:write('claim ' .. n .. '\n'); ef:close()
return { item = 'PVTI_' .. n, ref = 'acme/widgets#' .. n }
`
	out := runSlotsForeman(t, tmp, fakeHyp, laneScript)
	ev := readEvents(t, events)
	t.Logf("events:\n%s\nforeman output:\n%s", ev, out)
	if got := countLines(ev, "claim "); got != 2 {
		t.Fatalf("want 2 claims for 2 free slots, got %d", got)
	}
	if countLines(ev, "claim 3") != 0 {
		t.Fatal("claimed past the lane width")
	}
}

// TestForemanBacksOffAfterNothingClaimed: after "nothing claimed", later ticks pass
// --idle-since to can-claim and make no further claim while Go says not to try.
func TestForemanBacksOffAfterNothingClaimed(t *testing.T) {
	tmp := t.TempDir()
	events := filepath.Join(tmp, "events.log")
	count := filepath.Join(tmp, "count")
	fakeHyp := slotsFakeHyp(t, tmp, events, count)
	laneScript := `
local ef = assert(io.open('` + events + `', 'a')); ef:write('attempt\n'); ef:close()
error('hyp claim: nothing to claim: no item is Ready', 0)
`
	out := runSlotsForeman(t, tmp, fakeHyp, laneScript)
	ev := readEvents(t, events)
	t.Logf("events:\n%s\nforeman output:\n%s", ev, out)
	if got := countLines(ev, "attempt"); got != 1 {
		t.Fatalf("want 1 claim attempt, then a backoff; got %d", got)
	}
	if !strings.Contains(ev, "idle=yes try=false") {
		t.Fatal("a tick after 'nothing claimed' must ask can-claim with --idle-since")
	}
}

// TestForemanRetriesAfterAClaimError: a claim that fails for any reason but "nothing to claim"
// (an adapter or board error, say) is not an idle answer: the foreman does not back off, and
// claims on the next tick.
func TestForemanRetriesAfterAClaimError(t *testing.T) {
	tmp := t.TempDir()
	events := filepath.Join(tmp, "events.log")
	count := filepath.Join(tmp, "count")
	failed := filepath.Join(tmp, "failed")
	fakeHyp := slotsFakeHyp(t, tmp, events, count)
	laneScript := `
local count_path, events_path, failed_path = '` + count + `', '` + events + `', '` + failed + `'
local ff = io.open(failed_path, 'r')
if not ff then
  ff = assert(io.open(failed_path, 'w')); ff:write('x'); ff:close()
  local ef = assert(io.open(events_path, 'a')); ef:write('error\n'); ef:close()
  error('hyp claim: load adapter: .hyperion.toml: unexpected end of file', 0)
end
ff:close()
local f = io.open(count_path, 'r')
local n = 0
if f then n = tonumber(f:read('*a')) or 0; f:close() end
n = n + 1
f = assert(io.open(count_path, 'w')); f:write(tostring(n)); f:close()
local ef = assert(io.open(events_path, 'a')); ef:write('claim ' .. n .. '\n'); ef:close()
return { item = 'PVTI_' .. n, ref = 'acme/widgets#' .. n }
`
	out := runSlotsForeman(t, tmp, fakeHyp, laneScript)
	ev := readEvents(t, events)
	t.Logf("events:\n%s\nforeman output:\n%s", ev, out)
	if countLines(ev, "error") != 1 {
		t.Fatalf("want 1 failed claim, got events:\n%s", ev)
	}
	if countLines(ev, "claim ") == 0 {
		t.Fatal("no claim on the tick after an error: the foreman backed off")
	}
	if strings.Contains(ev, "idle=yes") {
		t.Fatal("an error is not an idle answer: can-claim must not be asked with --idle-since")
	}
	if !strings.Contains(out, "claim failed") {
		t.Fatal("the error must be logged as a failure, not as 'nothing claimed'")
	}
}
