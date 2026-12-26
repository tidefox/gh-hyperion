package foreman

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// `hyp foreman run` is one per project on a host (docs/adr/0034-foreman-and-lanes-without-rex.md):
// it holds a lock in the state directory for as long as it runs, and the kernel frees it when
// the process ends however it ends. The lock file names the holder, and stays when the lock is
// free: a foreman that was stopped says so in it first, so one that did not is known to have
// ended without a stop.

// RunLockExt names the lock of the project's running foreman.
const RunLockExt = ".run.lock"

// RunInfo is the running foreman, or the last one, as its lock file names it.
type RunInfo struct {
	PID      int       `json:"pid"`
	Since    time.Time `json:"since"`
	Dir      string    `json:"dir,omitempty"`
	Model    string    `json:"model,omitempty"`     // for every claim; "" is the harness's default
	Effort   string    `json:"effort,omitempty"`    // as Model
	MaxLanes int       `json:"max_lanes,omitempty"` // the lane width when it started
	Stopped  time.Time `json:"stopped,omitzero"`    // when it was stopped

	// The run's limits, which a restart keeps.
	Until     time.Time `json:"until,omitzero"`       // when it stops claiming
	MaxClaims int       `json:"max_claims,omitempty"` // the claim limit; 0 is none
	Claims    int       `json:"claims,omitempty"`     // made against MaxClaims
	ClaimOff  bool      `json:"claim_off,omitempty"`  // it claims nothing

	// How the run was asked to work. A restart keeps the first two and drops Attended, which
	// says that a person is there.
	PlanOff  bool `json:"plan_off,omitempty"` // it runs no planner
	Interval int  `json:"interval,omitempty"` // seconds between ticks; 0 is the default
	Attended bool `json:"attended,omitempty"` // a claim may take a human-gated item
}

func readRunInfo(f *os.File) (info RunInfo) {
	// A holder that has not written yet, or a damaged file, leaves it zero: the lock still counts.
	if b, err := io.ReadAll(io.NewSectionReader(f, 0, 4096)); err == nil {
		if json.Unmarshal(b, &info) != nil {
			return RunInfo{}
		}
	}
	return info
}

// writeRunInfo replaces what f says. Only the lock's holder calls it. It writes before it cuts
// the rest off, so that a reader beside an update that only grows never finds the file empty.
func writeRunInfo(f *os.File, info RunInfo) error {
	b, err := json.Marshal(info)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if _, err := f.WriteAt(b, 0); err != nil {
		return err
	}
	return f.Truncate(int64(len(b)))
}

// MarkStopped records that the running foreman, info, was stopped. Its holder calls it before
// it releases the lock.
func MarkStopped(jr *journal.Journal, project string, info RunInfo, at time.Time) error {
	info.Stopped = at
	return UpdateRun(jr, project, info)
}

// UpdateRun replaces what the lock says of the running foreman with info. Only the lock's
// holder calls it.
func UpdateRun(jr *journal.Journal, project string, info RunInfo) error {
	path, err := runLockPath(jr, project)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = writeRunInfo(f, info)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// RunningForeman says whether a `hyp foreman run` of the project holds its lock, and which. It
// creates nothing.
func RunningForeman(jr *journal.Journal, project string) (RunInfo, bool, error) {
	info, held, err := ReadRun(jr, project)
	if !held {
		info = RunInfo{}
	}
	return info, held, err
}

// RunningError is why a second foreman is refused while info runs.
func RunningError(jr *journal.Journal, project string, info RunInfo) error {
	path, err := runLockPath(jr, project)
	if err != nil {
		return err
	}
	return runningError(info, path)
}

func runningError(info RunInfo, path string) error {
	who := "its lock names no process"
	if info.PID > 0 {
		who = fmt.Sprintf("pid %d, started %s, in %s", info.PID, info.Since.UTC().Format(time.RFC3339), info.Dir)
	}
	return fmt.Errorf("a foreman of this project already runs: %s (lock %s)", who, path)
}

func runLockPath(jr *journal.Journal, project string) (string, error) {
	return jr.File(project, ForemanItem, RunLockExt)
}
