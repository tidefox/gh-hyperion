package main

import (
	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// briefLimits are the numbers the brief's "Limits of this lane" section states: the adapter's
// deadlines and the foreman's caps, read from where they are enforced so the brief cannot
// drift from them.
func briefLimits(a *adapter.Adapter) lane.BriefLimits {
	return lane.BriefLimits{
		LaneTurnMinutes: a.Deadlines.LaneTurnMinutes,
		CIMinutes:       a.Deadlines.CIMinutes,
		CIStartMinutes:  a.Deadlines.CIStartMinutes,
		Wakes:           foreman.MaxWakes,
		ReviewRounds:    foreman.MaxReviewRounds - 1,
	}
}
