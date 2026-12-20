package foreman

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"time"
)

// StartClaimInput is everything that decides whether the foreman has a free lane slot on
// startup and should arm a claim on its first tick.
type StartClaimInput struct {
	Running  int           // lanes currently occupying slots on the board
	MaxLanes int           // effective lane width in force (1 to project.max_lanes)
	Gate     ClaimDecision // startup claim-gate decision (pause, max_claims, until, quota)
}

// StartClaimDecision reports whether a lane slot is free at startup and whether the foreman
// should arm a first-tick claim.
type StartClaimDecision struct {
	SlotFree     bool `json:"slot_free"`
	ClaimOnStart bool `json:"claim_on_start"`
	Running      int  `json:"running"`
	MaxLanes     int  `json:"max_lanes"`
	FreeSlots    int  `json:"free_slots"`
}

// CheckStartClaim decides whether a lane slot is free when the foreman starts and whether to
// arm a first-tick claim. Negative counts or a non-positive lane width fail closed. When a
// slot is free and a temporary gate (pause, halt or quota) is closed, ClaimOnStart stays true so
// the foreman holds on the gate and claims once it opens, matching a claim after a merge; a
// run-ending budget stop (max_claims or until) leaves ClaimOnStart false.
func CheckStartClaim(in StartClaimInput) StartClaimDecision {
	d := StartClaimDecision{
		Running:  in.Running,
		MaxLanes: in.MaxLanes,
	}
	if in.Running < 0 || in.MaxLanes < 1 || in.Running >= in.MaxLanes {
		return d
	}
	d.SlotFree = true
	d.FreeSlots = in.MaxLanes - in.Running
	if in.Gate.Allow || in.Gate.StoppedBy == StopPaused || in.Gate.StoppedBy == StopHalted || in.Gate.StoppedBy == StopQuota {
		d.ClaimOnStart = true
	}
	return d
}

// ClaimIdleBackoff is how long a "nothing claimed" answer holds off further claim tries when no
// lane closed and Ready did not change.
const ClaimIdleBackoff = 10 * time.Minute

// TryClaimInput is what decides whether the foreman's claim loop tries a claim now.
type TryClaimInput struct {
	FreeSlots int       // free lane slots (StartClaimDecision.FreeSlots)
	Armed     bool      // a start, a closed lane or a reopened gate asked for a claim
	IdleSince time.Time // when a claim last answered that nothing was claimable; zero when not idle
	IdleReady string    // the Ready key at that answer
	Ready     string    // the Ready key now; "" when there is no snapshot to read it from
	Now       time.Time
}

// TryClaimDecision says whether to try a claim now, and why.
type TryClaimDecision struct {
	Try    bool   `json:"try_claim"`
	Reason string `json:"try_reason"`
}

// TryClaim decides whether the claim loop tries a claim now. It never decides that a claim is
// allowed: the pause, halt, budget and quota gates are checked before each claim as before. A
// free slot is tried until a claim answers that nothing is claimable; then the loop waits
// until a start or a close arms it, the Ready list changes, or ClaimIdleBackoff passes, so an
// idle foreman does not run hyp claim on every tick.
func TryClaim(in TryClaimInput) TryClaimDecision {
	switch {
	case in.FreeSlots <= 0:
		return TryClaimDecision{Reason: "no free lane slot"}
	case in.Armed:
		return TryClaimDecision{Try: true, Reason: "a start or a closed lane asked for a claim"}
	case in.IdleSince.IsZero():
		return TryClaimDecision{Try: true, Reason: "a lane slot is free"}
	case in.Ready != "" && in.Ready != in.IdleReady:
		return TryClaimDecision{Try: true, Reason: "Ready changed since nothing was claimable"}
	case in.Now.Sub(in.IdleSince) >= ClaimIdleBackoff:
		return TryClaimDecision{Try: true, Reason: "the idle backoff has passed"}
	}
	return TryClaimDecision{Reason: "nothing was claimable at " + in.IdleSince.UTC().Format(time.RFC3339) + " and Ready has not changed"}
}

// ReadyKey is a short key of the snapshot's Ready items, the same for the same set in any order.
func ReadyKey(s Snapshot) string {
	var ids []string
	for _, it := range s.Items {
		if it.Status == "Ready" {
			ids = append(ids, it.ID)
		}
	}
	sort.Strings(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, "\n")))
	return hex.EncodeToString(sum[:8])
}
