//go:build unix

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// headlessHeld is a claimed headless lane, with a Rex probe that fails the test: nothing may
// ask Rex about such a lane. The returned func takes the lane's turn lock, as its runner does.
func headlessHeld(t *testing.T) (*laneEnvT, func() func()) {
	t.Helper()
	e := newLaneEnv(t)
	rec := e.info
	rec.Runner = lanerec.RunnerHeadless
	if err := lanerec.WriteState(e.jr, rec); err != nil {
		t.Fatal(err)
	}
	old := probePanes
	probePanes = func(_ context.Context, items []string) map[string]string {
		if len(items) > 0 {
			t.Errorf("Rex was asked about %v", items)
		}
		return nil
	}
	t.Cleanup(func() { probePanes = old })
	return e, func() func() {
		path, err := e.jr.File("acme-widgets", holdItem, ".turn")
		if err != nil {
			t.Fatal(err)
		}
		release, ok, err := lane.TryLock(path)
		if err != nil || !ok {
			t.Fatal("the turn lock is not free:", err)
		}
		return release
	}
}

func headlessActivity(t *testing.T, e *laneEnvT, want string) {
	t.Helper()
	for _, args := range [][]string{{"status", "-C", e.root, "--no-checks"}, {"next", "-C", e.root, "--json"}} {
		code, out, errb := hyp(args...)
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("%s: code %d, want %q in %q, stderr %q", args[0], code, want, out, errb)
		}
	}
}

func TestHeadlessLaneIsAliveWhileItsTurnLockIsHeld(t *testing.T) {
	e, hold := headlessHeld(t)
	release := hold()
	defer release()
	// Even a Stop beat does not end a turn that still runs.
	e.beat(t, hook.Beat{Event: "Stop"})
	for _, pane := range []string{foreman.PaneMissing, foreman.PaneExited} {
		if s := e.tick(t, pane, ""); s.Action != foreman.ActNone || len(s.Ops) != 0 || !strings.Contains(s.Reason, "running") {
			t.Errorf("--pane %s: %+v", pane, s)
		}
	}
	headlessActivity(t, e, foreman.StateWorking)
}

func TestHeadlessTurnThatEndedIsActedOnAtOnce(t *testing.T) {
	e, hold := headlessHeld(t)
	hold()()
	e.beat(t, hook.Beat{Event: "Stop"})
	// The caller's pane state is not asked: the lock is free.
	if s := e.tick(t, foreman.PaneAlive, ""); s.Action != foreman.ActNeedsYou || s.Kind != "no_commits" {
		t.Errorf("tick: %+v", s)
	}
	headlessActivity(t, e, foreman.StateTurnEnded)
}

// A turn that died with no Stop hook leaves a young heartbeat, which must not hold the wake
// back, and neither must the claim's grace.
func TestHeadlessTurnThatDiedIsWokenWithoutWaitingForItsHeartbeat(t *testing.T) {
	e, _ := headlessHeld(t)
	if _, err := e.jr.Append("acme-widgets", holdItem, lane.KindTurn, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	e.beat(t, hook.Beat{Event: "PostToolUse", Tool: "Bash"})
	code, out, errb := hyp("tick", "-C", e.root, holdItem) // no --pane: there is none
	if code != 0 || !strings.Contains(out, `"action": "wake"`) || !strings.Contains(out, `"reopen"`) || strings.Contains(out, "close_pane") {
		t.Errorf("tick: code %d, out %q, stderr %q", code, out, errb)
	}
}

func TestHeadlessLaneWhoseRunnerHasNotStartedIsLeftAlone(t *testing.T) {
	e, _ := headlessHeld(t)
	if s := e.tick(t, foreman.PaneExited, ""); s.Action != foreman.ActNone {
		t.Errorf("just claimed: %+v", s)
	}
}

func TestPaneLaneTickStillNeedsItsPane(t *testing.T) {
	e := newLaneEnv(t)
	if code, _, errb := hyp("tick", "-C", e.root, holdItem); code != 2 || !strings.Contains(errb, "--pane") {
		t.Errorf("code %d, stderr %q", code, errb)
	}
}

func TestLaneStopEndsAHeadlessTurnAndItsProcesses(t *testing.T) {
	e, dir, _ := startEnv(t)
	claude := "#!/bin/sh\nd='" + dir + "'\nsleep 60 &\necho $! >\"$d/tmp\" && mv \"$d/tmp\" \"$d/child\"\n" +
		"echo \"$PPID\" >\"$d/tmp\" && mv \"$d/tmp\" \"$d/runner\"\nwait\n"
	if err := os.WriteFile(filepath.Join(dir, "bin", "claude"), []byte(claude), 0o700); err != nil {
		t.Fatal(err)
	}
	code, out, errb := hyp("lane", "start", "-C", e.root)
	var res started
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil {
		t.Fatalf("start: code %d, out %q, stderr %q", code, out, errb)
	}
	runner := runnerPID(t, dir)
	child, err := strconv.Atoi(strings.TrimSpace(readText(t, filepath.Join(dir, "child"))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Kill(child, syscall.SIGKILL) })

	code, out, errb = hyp("lane", "stop", "-C", e.root, res.Item)
	if code != 0 || !strings.Contains(out, "turn ended with its processes") {
		t.Fatalf("stop: code %d, out %q, stderr %q", code, out, errb)
	}
	waitFor(t, "the runner and claude's child to end", func() bool {
		return syscall.Kill(runner, 0) != nil && !processRuns(child)
	})
	if running, err := lane.TurnRunning(e.jr, "acme-widgets", res.Item); err != nil || running {
		t.Errorf("the turn lock is still held: %v %v", running, err)
	}
	if _, err := lanerec.ReadState(e.jr, "acme-widgets", res.Item); err == nil {
		t.Error("the lane's record is still there")
	}
}

// processRuns is false for a process that is gone or a zombie nothing has reaped yet.
func processRuns(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	return err != nil || !strings.Contains(string(b), ") Z ")
}

func TestLaneStopChangesNothingWhenTheTurnCannotBeEnded(t *testing.T) {
	e, hold := headlessHeld(t)
	release := hold() // held, and the lock file names no process
	defer release()
	before := statusWrites(e.s)
	code, out, errb := hyp("lane", "stop", "-C", e.root, holdItem)
	if code != 1 || out != "" || !strings.Contains(errb, "nothing was changed") {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
	if _, freed := e.s.Last("ClearField"); freed || statusWrites(e.s) != before || len(holdKinds(t, e)) != 0 {
		t.Errorf("something changed: %v", e.s.Ops())
	}
}
