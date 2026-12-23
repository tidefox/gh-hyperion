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
// the process ends however it ends. The lock file names the holder.

// RunLockExt names the lock of the project's running foreman.
const RunLockExt = ".run.lock"

// RunInfo is the running foreman, as its lock file names it.
type RunInfo struct {
	PID   int       `json:"pid"`
	Since time.Time `json:"since"`
	Dir   string    `json:"dir,omitempty"`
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
