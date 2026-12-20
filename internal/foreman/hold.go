package foreman

import (
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// The journal lines of an operator's pause on one lane (`hyp lane hold`, `release`, `stop`).
// They are written by the operator's commands, from the main checkout, never by a lane.
const (
	KindHold    = "hold"    // the operator paused the lane: the foreman does not wake, nudge, escalate or push it
	KindRelease = "release" // the operator ended the pause
	KindStop    = "stop"    // the operator ended the lane and sent its item back to the board: to, worktree, branch; a close follows
)

// Held says whether the operator has paused the lane in this run: its latest hold or release
// since the latest claim is a hold. A lane that closed and was claimed again starts free.
func Held(entries []journal.Entry) bool {
	es := Run(entries)
	for i := len(es) - 1; i >= 0; i-- {
		switch es[i].Kind {
		case KindHold:
			return true
		case KindRelease, lanerec.KindClose:
			return false
		}
	}
	return false
}
