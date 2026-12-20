package foreman

import (
	"fmt"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// A halt is the owner's one stop for a whole project: no new claim and no wake, nudge, push,
// rebase or escalation for any lane, until `hyp foreman resume`. It is a pause that also holds
// the lanes. No lane is killed or changed: its pane, worktree and journal stay as they were.
// It lives beside the pause, in foreman.halt in the project's state directory, and has the
// same shape, so a pause and a halt can stand together and resume clears both.

// The journal lines of a halt, on the project's own journal item (ForemanItem), not a lane's.
const (
	KindHalt   = "foreman_halt"   // the operator halted the project: reason
	KindResume = "foreman_resume" // the operator cleared a halt
)

// SetHalt writes the project's halt file atomically in its state directory (mode 0600).
func SetHalt(jr *journal.Journal, project, reason string, now time.Time) (Pause, error) {
	return setStateFile(jr, project, HaltExt, reason, now)
}

// ClearHalt removes the project's halt file and reports whether one existed.
func ClearHalt(jr *journal.Journal, project string) (bool, error) {
	return clearStateFile(jr, project, HaltExt)
}

// ReadHalt reads the project's halt file without creating directories. A missing file
// returns (nil, nil). A damaged file returns an error so callers fail closed.
func ReadHalt(jr *journal.Journal, project string) (*Pause, error) {
	return readStateFile(jr, project, HaltExt)
}

// FormatHalt describes a halt for humans.
func FormatHalt(h Pause, now time.Time) string {
	return "halted" + strings.TrimPrefix(FormatPause(h, now), "paused")
}

// HaltNote is the status line a halt gets.
func HaltNote(h Pause, now time.Time) string {
	return fmt.Sprintf("%s (no new claims, no wakes; lanes untouched)", FormatHalt(h, now))
}
