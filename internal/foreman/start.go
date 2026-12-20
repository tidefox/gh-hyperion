package foreman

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
