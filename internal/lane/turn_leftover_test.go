//go:build unix

package lane

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// awaitPID is the process a stand-in names in file, ended again when the test is over.
func awaitPID(t *testing.T, file string) turnProc {
	t.Helper()
	var pid int
	for deadline := time.Now().Add(5 * time.Second); pid == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no process was named in %s", file)
		}
		b, _ := os.ReadFile(file)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	p := procOf(pid)
	t.Cleanup(func() {
		if p.alive() {
			syscall.Kill(p.PID, syscall.SIGKILL)
		}
	})
	return p
}

// standIn is a tool's process: in a group of its own, holding no pipe of claude's, and naming
// itself in file. claude waits for that name: a child that has not left claude's group yet is
// killed with the group when the turn ends.
func standIn(file string) string {
	return `setsid sh -c 'echo $$ >"$1.tmp" && mv "$1.tmp" "$1" && exec sleep 60' sh '` + file + `' >/dev/null 2>&1 &
while [ ! -f '` + file + `' ]; do sleep 0.01; done
`
}

func needsEnv(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("another system may hide the environment of the stand-ins")
	}
}

// orphan runs a turn whose claude is done with its own work and leaves a tool's process, then
// puts the lock file back to what a runner that was killed during the turn leaves.
func orphan(r *headlessRig) (lockPath string, child turnProc) {
	t := r.t
	t.Helper()
	lockPath, err := r.jr.File(r.rec.Project, r.rec.Item, ".turn")
	if err != nil {
		t.Fatal(err)
	}
	during, pidFile := filepath.Join(r.dir, "during"), filepath.Join(r.dir, "child")
	r.then("cp '" + lockPath + "' '" + during + "'\n" + standIn(pidFile))
	// The turn's own end is not under test here: it cannot end what it finds.
	kill, wait := killLeftover, stopWait
	killLeftover, stopWait = func(int) {}, 50*time.Millisecond
	r.run(context.Background())
	killLeftover, stopWait = kill, wait
	child = awaitPID(t, pidFile)
	b, err := os.ReadFile(during)
	if err != nil {
		t.Fatal(err)
	}
	r.write(lockPath, string(b))
	r.then("")
	return lockPath, child
}

// claude has exited, and something it started has not.
func TestTheNextTurnEndsWhatAGoneClaudeLeft(t *testing.T) {
	needsEnv(t)
	r := newHeadlessRig(t)
	_, child := orphan(r)
	if !child.alive() {
		t.Fatal("the stand-in did not outlive its claude")
	}
	r.run(context.Background())

	if child.alive() {
		t.Error("the earlier turn's process runs beside the new turn")
	}
	got := r.entries(KindLeftoverEnded)
	if len(got) != 1 || got[0].Fields["pid"] != float64(child.PID) {
		t.Errorf("journaled %v", got)
	}
}

func TestStopTurnEndsWhatAGoneClaudeLeft(t *testing.T) {
	needsEnv(t)
	r := newHeadlessRig(t)
	_, child := orphan(r)
	release, ended, err := StopTurn(r.jr, r.rec.Project, r.rec.Item)
	if err != nil || !ended {
		t.Fatalf("ended %v, err %v", ended, err)
	}
	defer release()
	if child.alive() {
		t.Error("the earlier turn's process still runs")
	}
}

// The runner dies after it started claude and before it could say which process that is.
func TestAClaudeItsRunnerNeverRecordedIsFound(t *testing.T) {
	needsEnv(t)
	r := newHeadlessRig(t)
	lockPath, err := r.jr.File(r.rec.Project, r.rec.Item, ".turn")
	if err != nil {
		t.Fatal(err)
	}
	// What the lock file holds when claude starts is all that such a runner leaves. The fake
	// claude starts before the runner records it, so it reads the file before that.
	atStart, envFile := filepath.Join(r.dir, "at-start"), filepath.Join(r.dir, "env")
	r.write(r.turn.Binary, "#!/bin/sh\ncp '"+lockPath+"' '"+atStart+"'\nenv >'"+envFile+"'\n")
	r.run(context.Background())

	var mark string
	env, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range strings.Split(string(env), "\n") {
		if v, ok := strings.CutPrefix(kv, turnMarkEnv+"="); ok {
			mark = v
		}
	}
	// The mark is in the file before claude runs, so there is no moment without it.
	b, err := os.ReadFile(atStart)
	if err != nil {
		t.Fatal(err)
	}
	if mark == "" || !strings.Contains(string(b), mark) {
		t.Fatalf("claude's mark %q is not in the lock file as claude found it: %s", mark, b)
	}
	cmd := exec.Command("sleep", "60")
	cmd.Env = append(os.Environ(), turnMarkEnv+"="+mark)
	if err := cmd.Start(); err != nil {
		t.Skip("sleep:", err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-exited })
	awaitExec(t, cmd.Process.Pid)
	stand := procOf(cmd.Process.Pid)
	r.write(lockPath, string(b))

	r.run(context.Background())
	if stand.alive() {
		t.Error("the unrecorded claude runs beside the new turn")
	}
}

// A turn that ends by itself takes with it what its tools left in groups of their own.
func TestAnEndedTurnLeavesNoProcess(t *testing.T) {
	needsEnv(t)
	r := newHeadlessRig(t)
	pidFile := filepath.Join(r.dir, "child")
	r.then(standIn(pidFile))
	r.run(context.Background())

	if awaitPID(t, pidFile).alive() {
		t.Error("a process of the ended turn still runs")
	}
}

// Only the turn's mark, or a parent that has it, makes a process the turn's: neither another
// turn's mark nor a reused id does.
func TestOnlyTheTurnsOwnProcessesAreSignalled(t *testing.T) {
	needsEnv(t)
	start := func(env ...string) turnProc {
		cmd := exec.Command("sleep", "60")
		cmd.Env = append(os.Environ(), env...)
		if err := cmd.Start(); err != nil {
			t.Skip("sleep:", err)
		}
		exited := make(chan struct{})
		go func() { cmd.Wait(); close(exited) }()
		t.Cleanup(func() { cmd.Process.Kill(); <-exited })
		awaitExec(t, cmd.Process.Pid)
		return procOf(cmd.Process.Pid)
	}
	other := start(turnMarkEnv + "=of-another-turn-longer")
	plain := start()
	mine := start(turnMarkEnv + "=of-another-turn")

	found, err := endLeftover(turnProcs{
		Harness: turnProc{PID: plain.PID, Start: "another time"},
		Mark:    "of-another-turn",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0] != mine.PID || mine.alive() {
		t.Errorf("ended %v, want %d alone", found, mine.PID)
	}
	if !other.alive() || !plain.alive() {
		t.Error("a process that is not the turn's was signalled")
	}
}
