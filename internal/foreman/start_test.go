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
