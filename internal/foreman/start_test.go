package foreman

import (
	"testing"
	"time"
)

func TestCheckStartClaim(t *testing.T) {
	now := time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)
	allow := ClaimDecision{Allow: true, Reason: "ok"}
	paused := ClaimDecision{Allow: false, StoppedBy: StopPaused, Reason: "paused", Paused: &Pause{Since: now}}
	quota := ClaimDecision{Allow: false, StoppedBy: StopQuota, Reason: "claude seven_day 22% used, pace 35%"}
	maxClaims := ClaimDecision{Allow: false, StoppedBy: StopMaxClaims, Reason: "claim budget reached"}
	until := ClaimDecision{Allow: false, StoppedBy: StopUntil, Reason: "claim window ended"}

	cases := []struct {
		name      string
		in        StartClaimInput
		slotFree  bool
		claimInit bool
		freeSlots int
	}{
		{
			name:      "zero running with free slots allows start claim",
			in:        StartClaimInput{Running: 0, MaxLanes: 2, Gate: allow},
			slotFree:  true,
			claimInit: true,
			freeSlots: 2,
		},
		{
			name:      "one running of two still has one free slot",
			in:        StartClaimInput{Running: 1, MaxLanes: 2, Gate: allow},
			slotFree:  true,
			claimInit: true,
			freeSlots: 1,
		},
		{
			name:      "slots full does not claim on start",
			in:        StartClaimInput{Running: 2, MaxLanes: 2, Gate: allow},
			slotFree:  false,
			claimInit: false,
			freeSlots: 0,
		},
		{
			name:      "running above narrowed max_lanes does not claim on start",
			in:        StartClaimInput{Running: 3, MaxLanes: 1, Gate: allow},
			slotFree:  false,
			claimInit: false,
			freeSlots: 0,
		},
		{
			name:      "free slot while paused arms start claim so resume can claim",
			in:        StartClaimInput{Running: 0, MaxLanes: 2, Gate: paused},
			slotFree:  true,
			claimInit: true,
			freeSlots: 2,
		},
		{
			name:      "free slot while quota closed arms start claim so reopen can claim",
			in:        StartClaimInput{Running: 0, MaxLanes: 2, Gate: quota},
			slotFree:  true,
			claimInit: true,
			freeSlots: 2,
		},
		{
			name:      "free slot past max_claims does not arm start claim",
			in:        StartClaimInput{Running: 0, MaxLanes: 2, Gate: maxClaims},
			slotFree:  true,
			claimInit: false,
			freeSlots: 2,
		},
		{
			name:      "free slot past until does not arm start claim",
			in:        StartClaimInput{Running: 0, MaxLanes: 2, Gate: until},
			slotFree:  true,
			claimInit: false,
			freeSlots: 2,
		},
		{
			name:      "slots full while paused does not arm start claim",
			in:        StartClaimInput{Running: 2, MaxLanes: 2, Gate: paused},
			slotFree:  false,
			claimInit: false,
			freeSlots: 0,
		},
		{
			name:      "slots full while quota closed does not arm start claim",
			in:        StartClaimInput{Running: 2, MaxLanes: 2, Gate: quota},
			slotFree:  false,
			claimInit: false,
			freeSlots: 0,
		},
		{
			name:      "negative running fails closed",
			in:        StartClaimInput{Running: -1, MaxLanes: 2, Gate: allow},
			slotFree:  false,
			claimInit: false,
			freeSlots: 0,
		},
		{
			name:      "zero max_lanes fails closed",
			in:        StartClaimInput{Running: 0, MaxLanes: 0, Gate: allow},
			slotFree:  false,
			claimInit: false,
			freeSlots: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CheckStartClaim(tc.in)
			if got.SlotFree != tc.slotFree || got.ClaimOnStart != tc.claimInit || got.FreeSlots != tc.freeSlots {
				t.Fatalf("CheckStartClaim(%+v) = %+v, want slot_free=%v claim_on_start=%v free_slots=%d",
					tc.in, got, tc.slotFree, tc.claimInit, tc.freeSlots)
			}
			if got.Running != tc.in.Running || got.MaxLanes != tc.in.MaxLanes {
				t.Fatalf("CheckStartClaim echoed running=%d max_lanes=%d, want %d/%d",
					got.Running, got.MaxLanes, tc.in.Running, tc.in.MaxLanes)
			}
		})
	}
}

func TestTryClaim(t *testing.T) {
	now := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		in   TryClaimInput
		try  bool
	}{
		{"no free slot", TryClaimInput{FreeSlots: 0, Armed: true, Now: now}, false},
		{"armed by a start or a close", TryClaimInput{FreeSlots: 1, Armed: true, IdleSince: now.Add(-time.Minute), IdleReady: "a", Ready: "a", Now: now}, true},
		{"free slot, not idle", TryClaimInput{FreeSlots: 2, Now: now}, true},
		{"idle, Ready unchanged, inside the backoff", TryClaimInput{FreeSlots: 1, IdleSince: now.Add(-time.Minute), IdleReady: "a", Ready: "a", Now: now}, false},
		{"idle, Ready unknown, inside the backoff", TryClaimInput{FreeSlots: 1, IdleSince: now.Add(-time.Minute), IdleReady: "a", Now: now}, false},
		{"idle, Ready changed", TryClaimInput{FreeSlots: 1, IdleSince: now.Add(-time.Minute), IdleReady: "a", Ready: "b", Now: now}, true},
		{"idle, backoff over", TryClaimInput{FreeSlots: 1, IdleSince: now.Add(-ClaimIdleBackoff), IdleReady: "a", Ready: "a", Now: now}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := TryClaim(c.in)
			if d.Try != c.try || d.Reason == "" {
				t.Fatalf("TryClaim(%+v) = %+v, want try=%v with a reason", c.in, d, c.try)
			}
		})
	}
}

func TestReadyKey(t *testing.T) {
	s := Snapshot{Items: []SnapshotItem{{ID: "B", Status: "Ready"}, {ID: "A", Status: "Ready"}, {ID: "C", Status: "Inbox"}}}
	same := Snapshot{Items: []SnapshotItem{{ID: "A", Status: "Ready"}, {ID: "B", Status: "Ready"}}}
	other := Snapshot{Items: []SnapshotItem{{ID: "A", Status: "Ready"}}}
	if ReadyKey(s) == "" || ReadyKey(s) != ReadyKey(same) {
		t.Fatalf("ReadyKey must ignore order and other statuses: %q vs %q", ReadyKey(s), ReadyKey(same))
	}
	if ReadyKey(s) == ReadyKey(other) {
		t.Fatal("ReadyKey must change when Ready changes")
	}
	if ReadyKey(Snapshot{}) != ReadyKey(Snapshot{Items: []SnapshotItem{{ID: "C", Status: "Inbox"}}}) {
		t.Fatal("an empty Ready list has one key")
	}
}
