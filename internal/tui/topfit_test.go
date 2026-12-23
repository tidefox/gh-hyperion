package tui

import (
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The age of an old snapshot outlives the names of the views that are not on screen.
func TestAnOldSnapshotsAgeIsKeptOnANarrowTerminal(t *testing.T) {
	v := testView()
	v.Snapshot = view.SnapshotInfo{Present: true, Taken: testNow.Add(-3 * time.Hour), Stale: true}
	for name, set := range map[string]func(){
		"halted": func() { v.Foreman.Halted = &foreman.Pause{Since: testNow, Reason: "test"} },
		"paused": func() { v.Foreman.Halted, v.Foreman.Paused = nil, &foreman.Pause{Since: testNow, Reason: "test"} },
	} {
		set()
		has(t, plain(start(t, 80, 24, v)), []string{" hyperion", "Lanes", "foreman " + name, "snapshot 3h old", "1 needs you"}, []string{"Board", "Telemetry"})
	}
	// With room for them all nothing is given up.
	has(t, plain(start(t, 120, 24, v)), []string{"Board", "Telemetry", "stale: snapshot 3h old"}, nil)
}
