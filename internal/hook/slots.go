package hook

import (
	"context"
	"fmt"
	"path/filepath"
	"time"
)

// Verify slots (the host overlay's host.verify_slots) hold how many Stop-hook verifies run at
// once on a host. A slot is a lock file in the state directory, shared by every project: a
// project with a limit of n takes one of the first n. The lock is the kernel's, so a holder
// that is killed frees its slot.

// slotPoll is how often a waiting verify looks for a free slot; slotLimit is the longest it
// waits, given the verify command's own limit. Tests replace both.
var (
	slotPoll  = 500 * time.Millisecond
	slotLimit = func(verify time.Duration) time.Duration { return verify }
)

// slotPath is the lock file of slot n. No project can be named ".verify-slots", since a
// journal's project name starts with a letter or digit.
func slotPath(state string, n int) string {
	return filepath.Join(state, ".verify-slots", fmt.Sprintf("%d.lock", n))
}

// waitSlot takes one of the first n slots under state, waiting up to limit for one. It
// returns what gives the slot back and how long it waited. onWait, if not nil, is called once
// when no slot is free at the first look.
func waitSlot(ctx context.Context, state string, n int, limit time.Duration, onWait func()) (release func(), waited time.Duration, err error) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for first := true; ; first = false {
		for i := range n {
			release, ok, err := trySlot(slotPath(state, i))
			if err != nil {
				return nil, time.Since(start), fmt.Errorf("a verify slot cannot be locked: %w", err)
			}
			if ok {
				return release, time.Since(start), nil
			}
		}
		if first && onWait != nil {
			onWait()
		}
		select {
		case <-ctx.Done():
			waited = time.Since(start)
			return nil, waited, fmt.Errorf("no verify slot came free within %s (host.verify_slots = %d)", limit, n)
		case <-time.After(slotPoll):
		}
	}
}
