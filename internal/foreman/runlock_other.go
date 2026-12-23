//go:build !unix

package foreman

import (
	"errors"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// HoldRun refuses where there is no flock: nothing would stop a second foreman, and a headless
// turn could not be seen either.
func HoldRun(*journal.Journal, string, RunInfo) (func(), error) {
	return nil, errors.New("this system has no flock: hyp foreman run does not run on it")
}

// RunningForeman finds none where none can run.
func RunningForeman(*journal.Journal, string) (RunInfo, bool, error) { return RunInfo{}, false, nil }
