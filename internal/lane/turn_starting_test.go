//go:build unix

package lane

import (
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// awaitExec returns once pid runs its own program. Start can return before that, and until then
// the process shows its parent's environment, which in a test has no mark.
func awaitExec(t *testing.T, pid int) {
	t.Helper()
	const forkNoExec = 0x40 // PF_FORKNOEXEC
	for deadline := time.Now().Add(5 * time.Second); ; runtime.Gosched() {
		f := statFields(pid)
		if len(f) > 6 {
			if flags, err := strconv.ParseUint(f[6], 10, 64); err == nil && flags&forkNoExec == 0 {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Errorf("process %d did not start its program", pid)
			return
		}
	}
}

// Linux shows an empty environment for a moment after a process starts. Several look at once, so
// that the host is busy enough to meet that moment.
func TestAMarkedProcessThatHasOnlyJustStartedIsFound(t *testing.T) {
	needsEnv(t)
	kv := turnMarkEnv + "=" + newTurnMark()
	var wg sync.WaitGroup
	for range 4 * runtime.NumCPU() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				cmd := exec.Command("sleep", "60")
				cmd.Env = append(os.Environ(), kv)
				if err := cmd.Start(); err != nil {
					t.Error("sleep:", err)
					return
				}
				awaitExec(t, cmd.Process.Pid)
				found := slices.Contains(marked(kv, map[turnProc]bool{}), cmd.Process.Pid)
				cmd.Process.Kill()
				cmd.Wait()
				if !found {
					t.Errorf("process %d was not found", cmd.Process.Pid)
					return
				}
			}
		}()
	}
	wg.Wait()
}

// Every turn's start pays for the wait, so it is one wait for all, paid once for a process.
func TestEmptyEnvironmentsShareOneWait(t *testing.T) {
	needsEnv(t)
	wait := startingWait
	startingWait = 500 * time.Millisecond
	t.Cleanup(func() { startingWait = wait })
	start := func() *exec.Cmd {
		cmd := exec.Command("sleep", "60")
		cmd.Env = []string{}
		if err := cmd.Start(); err != nil {
			t.Skip("sleep:", err)
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		awaitExec(t, cmd.Process.Pid)
		return cmd
	}
	var pids []int
	for range 20 {
		pids = append(pids, start().Process.Pid)
	}
	bare := map[turnProc]bool{}
	kv := turnMarkEnv + "=" + newTurnMark()

	began := time.Now()
	marked(kv, bare)
	if took := time.Since(began); took < startingWait || took > 5*startingWait {
		t.Errorf("20 processes of empty environment took %v, want about %v", took, startingWait)
	}
	for _, pid := range pids {
		if !bare[procOf(pid)] {
			t.Errorf("process %d is not known to have an empty environment", pid)
		}
	}
	began = time.Now()
	marked(kv, bare)
	if took := time.Since(began); took >= startingWait {
		t.Errorf("the second look waited again: %v", took)
	}

	// Ended and not yet reaped, it reads empty too.
	ended := start()
	ended.Process.Kill()
	for deadline := time.Now().Add(5 * time.Second); procOf(ended.Process.Pid).Start != ""; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the killed process did not end")
		}
	}
	if _, ok := mayBeStarting(ended.Process.Pid); ok {
		t.Error("an ended process is waited for")
	}
}
