//go:build unix

package lane

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// leftover starts a stand-in for a claude whose runner was killed, with a tool's process below
// it in a group of its own, and names it in the lock file.
func leftover(r *headlessRig) (lockPath string, harness, child turnProc) {
	t := r.t
	t.Helper()
	lockPath, err := r.jr.File(r.rec.Project, r.rec.Item, ".turn")
	if err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(r.dir, "child")
	cmd := exec.Command("sh", "-c", `set -m; sleep 60 & echo $! >"$1.tmp"; mv "$1.tmp" "$1"; wait`, "sh", pidFile)
	ownTree(cmd)
	cmd.Cancel = nil
	if err := cmd.Start(); err != nil {
		t.Skip("sh:", err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() { killTree(cmd.Process.Pid); <-exited })
	var pid int
	for deadline := time.Now().Add(5 * time.Second); pid == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the stand-in started no child")
		}
		b, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
	harness, child = procOf(cmd.Process.Pid), procOf(pid)
	if err := writeTurnProcs(lockPath, turnProcs{Harness: harness}); err != nil {
		t.Fatal(err)
	}
	return lockPath, harness, child
}

func TestHeadlessTurnEndsALeftoverClaudeBeforeItStarts(t *testing.T) {
	r := newHeadlessRig(t)
	_, harness, child := leftover(r)
	r.run(context.Background())

	if harness.alive() || child.alive() {
		t.Errorf("still running beside the new turn: claude %v, its child %v", harness.alive(), child.alive())
	}
	if _, err := os.Stat(filepath.Join(r.dir, "args")); err != nil {
		t.Error("the new turn did not start")
	}
	got := r.entries(KindLeftoverEnded)
	if len(got) != 1 || got[0].Fields["pid"] != float64(harness.PID) {
		t.Errorf("journaled %v", got)
	}
}

// A claude that cannot be ended keeps the worktree to itself, and stays named in the lock file
// for the next try.
func TestHeadlessTurnDoesNotStartBesideAClaudeItCannotEnd(t *testing.T) {
	r := newHeadlessRig(t)
	lockPath, harness, _ := leftover(r)
	kill, wait := killLeftover, stopWait
	killLeftover, stopWait = func(int) {}, 200*time.Millisecond
	t.Cleanup(func() { killLeftover, stopWait = kill, wait })

	res := r.run(context.Background())
	if res.Passed || !strings.Contains(res.Reason, strconv.Itoa(harness.PID)) {
		t.Errorf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "args")); err == nil {
		t.Error("a second claude was started")
	}
	if f := r.entries(KindFailure); len(f) != 1 || f[0].Fields["reason"] != res.Reason {
		t.Errorf("journaled %v", f)
	}
	if n := len(r.entries(KindTurn)) + len(r.entries(KindLeftoverEnded)); n != 0 {
		t.Errorf("%d entries of a turn that never began", n)
	}
	if got := readTurnProcs(lockPath).Harness; got != harness {
		t.Errorf("the lock file names %+v, want %+v", got, harness)
	}
}

func TestHeadlessTurnNeverSignalsAReusedProcessID(t *testing.T) {
	r := newHeadlessRig(t)
	lockPath, harness, child := leftover(r)
	if err := writeTurnProcs(lockPath, turnProcs{Harness: turnProc{PID: harness.PID, Start: "another time"}}); err != nil {
		t.Fatal(err)
	}
	r.run(context.Background())

	if !harness.alive() || !child.alive() {
		t.Error("a process with a reused id was signalled")
	}
	if got := r.entries(KindLeftoverEnded); len(got) != 0 {
		t.Errorf("journaled %v", got)
	}
}
