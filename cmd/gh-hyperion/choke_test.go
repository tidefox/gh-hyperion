package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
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
