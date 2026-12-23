package main

import (
	"encoding/json"
	"os"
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
