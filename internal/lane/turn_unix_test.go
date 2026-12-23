//go:build unix

package lane

import (
	"os/exec"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// A process id that the lock file names may be another process's by now: only one that also
// started when the file says is killed.
func TestStopTurnNeverKillsAReusedProcessID(t *testing.T) {
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path, err := jr.File("acme-widgets", "PVTI_1", ".turn")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sleep", "60")
	ownTree(cmd)
	cmd.Cancel = nil
	if err := cmd.Start(); err != nil {
		t.Skip("sleep:", err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-exited })
	running := func() bool {
		select {
		case <-exited:
			return false
		case <-time.After(200 * time.Millisecond):
			return true
		}
	}
	reused := turnProc{PID: cmd.Process.Pid, Start: "another time"}
	if err := writeTurnProcs(path, turnProcs{Runner: reused, Harness: reused}); err != nil {
		t.Fatal(err)
	}

	// Lock held: the named runner is not the one that started then, so nothing is signalled.
	release, ok, err := TryLock(path)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, _, err := StopTurn(jr, "acme-widgets", "PVTI_1"); err == nil {
		t.Error("a turn whose runner cannot be identified was reported stopped")
	}
	release()

	// Lock free: there is nothing to end.
	release, ended, err := StopTurn(jr, "acme-widgets", "PVTI_1")
	if err != nil || ended {
		t.Fatalf("ended %v, err %v", ended, err)
	}
	release()
	if !running() {
		t.Fatal("a process with a reused id was killed")
	}

	// The same id with its own start time is claude, left by a runner that was killed.
	if err := writeTurnProcs(path, turnProcs{Harness: procOf(cmd.Process.Pid)}); err != nil {
		t.Fatal(err)
	}
	release, ended, err = StopTurn(jr, "acme-widgets", "PVTI_1")
	if err != nil || !ended {
		t.Fatalf("ended %v, err %v", ended, err)
	}
	defer release()
	if running() {
		t.Error("the orphaned claude still runs")
	}
}
