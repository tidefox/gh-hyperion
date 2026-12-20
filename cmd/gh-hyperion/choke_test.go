package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func TestChokeFromTheHeartbeatAndTheScreen(t *testing.T) {
	_, sub := project(t, goodAdapter)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, _ := journal.New("")
	now := time.Now()
	jr.Now = func() time.Time { return now.Add(-30 * time.Minute) }
	jr.Append("acme-widgets", "PVTI_x", "claim", nil)
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x"}
	hook.WriteBeat(jr, rec, hook.Beat{Time: now.Add(-20 * time.Minute), Event: "PostToolUse", Tool: "Bash"})

	ask := func(args ...string) string {
		t.Helper()
		code, out, errb := hyp(append([]string{"choke", "-C", sub}, append(args, "PVTI_x")...)...)
		if code != 0 {
			t.Fatalf("%v: code %d, err %q", args, code, errb)
		}
		return strings.TrimSpace(out)
	}
	// The first look has no history: the screen counts as just changed.
	if got := ask("--screen-hash", "h1"); got != "working" {
		t.Fatalf("first look: %s", got)
	}
	// Make the screen's history old: it has been h1 for 15 minutes.
	p, _ := jr.File("acme-widgets", "PVTI_x", ".choke")
	foreman.ObserveScreen(p, "h1", now.Add(-15*time.Minute))
	if got := ask("--screen-hash", "h1"); got != "choked" {
		t.Fatalf("frozen: %s", got)
	}
	if got := ask("--screen-hash", "h2"); got != "working" {
		t.Fatalf("the screen moved: %s", got)
	}
	// A Stop beat is a turn ended, whatever the screen does.
	hook.WriteBeat(jr, rec, hook.Beat{Time: now.Add(-time.Minute), Event: "Stop"})
	if got := ask("--screen-hash", "h2"); got != "turn-ended" {
		t.Fatalf("stop: %s", got)
	}
	// The same, with the text on standard input, which hyp hashes itself.
	var out, errb bytes.Buffer
	if code := runWith([]string{"choke", "-C", sub, "--screen", "-", "--json", "PVTI_x"}, strings.NewReader("> done\n"), &out, &errb); code != 0 {
		t.Fatalf("code %d, err %q", code, &errb)
	}
	var c foreman.Choke
	if err := json.Unmarshal(out.Bytes(), &c); err != nil || c.State != "turn-ended" || c.BeatEvent != "Stop" || !c.ScreenChecked {
		t.Fatalf("json %q: %+v, %v", &out, c, err)
	}
	// A permission prompt notification is a human's job at once.
	hook.WriteBeat(jr, rec, hook.Beat{Time: now, Event: "Notification", NotificationType: "permission_prompt"})
	if got := ask("--screen-hash", "h3"); got != "permission-prompt" {
		t.Fatalf("prompt: %s", got)
	}
}

func TestChokeUsage(t *testing.T) {
	_, sub := project(t, goodAdapter)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, args := range [][]string{
		{}, {"PVTI_x"}, {"--screen-hash", "h"}, {"--screen-hash", "h", "--screen", "-", "PVTI_x"},
		{"--screen-hash", "h", "--frozen-minutes", "0", "PVTI_x"}, {"--screen-hash", "h", "a", "b"},
	} {
		if code, _, _ := hyp(append([]string{"choke", "-C", sub}, args...)...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
	// An item with no journal and no heartbeat is simply working: it has not started.
	if code, out, _ := hyp("choke", "-C", sub, "--screen-hash", "h", "PVTI_never"); code != 0 || out != "working\n" {
		t.Errorf("unknown item: code %d, out %q", code, out)
	}
}

func TestChokeAgyIdlePrompt(t *testing.T) {
	if got := lane.IdleMarker("agy"); got != "? for shortcuts" {
		t.Fatalf("IdleMarker(agy) = %q, want %q", got, "? for shortcuts")
	}
	if got := lane.IdleMarker("claude"); got != "" {
		t.Fatalf("IdleMarker(claude) = %q, want empty", got)
	}
	if got := lane.IdleMarker("other"); got != "" {
		t.Fatalf("IdleMarker(other) = %q, want empty", got)
	}

	agyAdapter := claimAdapter + "\n[harness]\norder = [\"agy\"]\n"
	e := newLaneEnvWith(t, agyAdapter)
	e.commit(t)

	start := time.Now()
	now := start.Add(5 * time.Minute)
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })

	choke := func(screen string) string {
		t.Helper()
		var out, errb bytes.Buffer
		if code := runWith([]string{"choke", "-C", e.root, "--screen", "-", "PVTI_claim0102"}, strings.NewReader(screen), &out, &errb); code != 0 {
			t.Fatalf("choke: code %d, err %q", code, &errb)
		}
		return strings.TrimSpace(out.String())
	}
	observeAt := func(screen string, at time.Time) {
		t.Helper()
		p, err := e.jr.File("acme-widgets", "PVTI_claim0102", ".choke")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := foreman.ObserveScreen(p, foreman.HashScreen(screen), at); err != nil {
			t.Fatal(err)
		}
	}

	idleScreen := "All tests passed.\n> \n  ? for shortcuts    auto\n"
	// First observation of the idle prompt is still working (not yet still for a short while).
	if got := choke(idleScreen); got != "working" {
		t.Fatalf("first look at idle prompt: got %s, want working", got)
	}
	// Still at the idle prompt for a minute with a clean worktree: turn-ended, so tick pushes.
	observeAt(idleScreen, now.Add(-time.Minute))
	if got := choke(idleScreen); got != "turn-ended" {
		t.Fatalf("still idle prompt with clean worktree: got %s, want turn-ended", got)
	}
	if s := tickPast(t, e, "alive", idleScreen); s.Action != "push" {
		t.Fatalf("tick on clean idle agy lane: %+v, want push", s)
	}

	// Dirty worktree at the idle prompt is not turn-ended: working inside the window, choked past it.
	dirty := filepath.Join(e.info.Worktree, "uncommitted.txt")
	if err := os.WriteFile(dirty, []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := choke(idleScreen); got != "working" {
		t.Fatalf("dirty worktree at idle prompt (1m): got %s, want working", got)
	}
	now = start.Add(20 * time.Minute)
	observeAt(idleScreen, start.Add(5*time.Minute))
	if got := choke(idleScreen); got != "choked" {
		t.Fatalf("dirty worktree at idle prompt (15m): got %s, want choked", got)
	}
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}

	// A still pane NOT at the idle prompt (even if "? for shortcuts" appeared earlier in output)
	// stays on the stall path and is judged choked.
	busyScreen := "diff: ? for shortcuts\nRunning tests...\nesc to cancel\n"
	observeAt(busyScreen, start.Add(5*time.Minute))
	if got := choke(busyScreen); got != "choked" {
		t.Fatalf("still pane not at idle prompt: got %s, want choked", got)
	}
	if s := e.tick(t, "alive", busyScreen); s.Action != "wake" || s.Kind != "choked" {
		t.Fatalf("tick on stuck agy lane: %+v, want wake/choked", s)
	}

	// A wake resets the turn: an idle prompt from before the wake does not count as turn-ended.
	observeAt(idleScreen, start.Add(15*time.Minute))
	e.jr.Now = func() time.Time { return start.Add(19 * time.Minute) }
	if _, err := e.jr.Append("acme-widgets", "PVTI_claim0102", "wake", map[string]any{"failure_kind": "ci_failed"}); err != nil {
		t.Fatal(err)
	}
	if got := choke(idleScreen); got != "working" {
		t.Fatalf("idle prompt from before a wake: got %s, want working", got)
	}

	// A harness with a Stop hook (claude) never uses the idle prompt shortcut.
	claude := newLaneEnv(t)
	claude.commit(t)
	p, _ := claude.jr.File("acme-widgets", "PVTI_claim0102", ".choke")
	foreman.ObserveScreen(p, foreman.HashScreen(idleScreen), start.Add(5*time.Minute))
	var out, errb bytes.Buffer
	if code := runWith([]string{"choke", "-C", claude.root, "--screen", "-", "PVTI_claim0102"}, strings.NewReader(idleScreen), &out, &errb); code != 0 {
		t.Fatalf("claude choke: code %d, err %q", code, &errb)
	}
	if got := strings.TrimSpace(out.String()); got != "choked" {
		t.Fatalf("claude lane at agy idle prompt: got %s, want choked", got)
	}
}
