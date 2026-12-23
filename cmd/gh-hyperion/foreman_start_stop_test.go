//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// TestForemanStartHelper is hyp itself as a process, with the parent's fake board for GitHub:
// it makes no call outside this host.
func TestForemanStartHelper(t *testing.T) {
	if os.Getenv("HYP_TEST_FOREMAN") != "1" {
		return
	}
	os.Setenv("XDG_CONFIG_HOME", os.Getenv("HYP_TEST_CONFIG")) // TestMain replaced it
	boardAPI, apiBase = os.Getenv("HYP_TEST_API"), os.Getenv("HYP_TEST_API")
	ghToken = func(context.Context) (string, error) { return "", errors.New("gh must not run") }
	self := os.Getenv("HYP_TEST_HYP")
	hypBinary = func() (string, error) { return self, nil }
	i := slices.Index(os.Args, "--")
	os.Exit(run(os.Args[i+1:], os.Stdout, os.Stderr))
}

// foremanStartEnv is startEnv whose hyp, run as a process, can tick. No foreman of it outlives
// the test.
func foremanStartEnv(t *testing.T) (e *claimEnv, dir, hypPath string) {
	t.Helper()
	e, dir, hypPath = startEnv(t)
	pkg, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\ncd '" + pkg + "' && HYP_TEST_FOREMAN=1 HYP_TEST_API='" + boardAPI + "' HYP_TEST_HYP='" + hypPath +
		"' HYP_TEST_CONFIG=\"${HYP_TEST_CONFIG:-$XDG_CONFIG_HOME}\" exec '" + os.Args[0] + "' -test.run='^TestForemanStartHelper$' -- \"$@\"\n"
	if err := os.WriteFile(hypPath, []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		info, held, err := foreman.RunningForeman(e.jr, "acme-widgets")
		if err == nil && held && info.PID > 0 {
			syscall.Kill(info.PID, syscall.SIGKILL)
			t.Errorf("a foreman was left running (pid %d)", info.PID)
		}
	})
	return e, dir, hypPath
}

func showForeman(t *testing.T, root string) foremanState {
	t.Helper()
	code, out, errb := hyp("foreman", "show", "-C", root, "--json")
	if code != 0 {
		t.Fatalf("show: code %d, err %q", code, errb)
	}
	var s foremanState
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	waitFor(t, "the foreman to be gone", func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
}

var quietForeman = []string{"--claim=false", "--plan=false"}

func TestForemanStartOutlivesItsCallerAndStopLeavesTheLanes(t *testing.T) {
	e, dir, hypPath := foremanStartEnv(t)
	if s := showForeman(t, e.root); s.State != foremanStopped || s.Since != nil {
		t.Fatalf("before any: %+v", s)
	}
	code, out, errb := hyp("lane", "start", "-C", e.root)
	if code != 0 {
		t.Fatalf("lane start: %d %q %q", code, out, errb)
	}
	var l started
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		t.Fatal(err)
	}
	runnerPID(t, dir)

	// The caller is a process of its own, which ends; CombinedOutput returns, so the foreman
	// holds no pipe of it.
	args := append([]string{"foreman", "start", "-C", e.root, "--model", "acme-model", "--effort", "high", "--max-lanes", "1"}, quietForeman...)
	said, err := exec.Command(hypPath, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("start: %v: %s", err, said)
	}
	s := showForeman(t, e.root)
	if s.State != foremanRunning || s.PID <= 0 || s.Since == nil || s.Model != "acme-model" || s.Effort != "high" || s.MaxLanes != 1 {
		t.Fatalf("running: %+v (start said %s)", s, said)
	}
	pid := s.PID
	if group, err := syscall.Getpgid(pid); err != nil || group != pid {
		t.Errorf("the foreman is not in a group of its own: %d, %v", group, err)
	}

	code, _, errb = hyp(append([]string{"foreman", "start", "-C", e.root}, quietForeman...)...)
	if code != 1 || !strings.Contains(errb, "already runs: pid ") {
		t.Errorf("second start: code %d, err %q", code, errb)
	}

	code, out, errb = hyp("foreman", "stop", "-C", e.root)
	if code != 0 || !strings.Contains(out, "stopped (pid ") {
		t.Fatalf("stop: code %d, out %q, err %q", code, out, errb)
	}
	if _, held, err := foreman.RunningForeman(e.jr, "acme-widgets"); err != nil || held {
		t.Fatalf("the lock is still held: %v", err)
	}
	waitGone(t, pid)
	if running, err := lane.TurnRunning(e.jr, "acme-widgets", l.Item); err != nil || !running {
		t.Errorf("the lane was stopped: %v", err)
	}
	after := showForeman(t, e.root)
	if after.State != foremanStopped || after.Since == nil || after.Since.Before(*s.Since) || after.PID != 0 || after.Model != "acme-model" {
		t.Errorf("stopped: %+v", after)
	}
	if code, out, _ := hyp("foreman", "stop", "-C", e.root); code != 0 || !strings.Contains(out, "not running") {
		t.Errorf("stop with none: %d %q", code, out)
	}
	endTurn(t, e, dir, l.Item)
}

func TestForemanShowTellsAKilledForemanFromAStoppedOne(t *testing.T) {
	e, _, _ := foremanStartEnv(t)
	code, out, errb := hyp(append([]string{"foreman", "start", "-C", e.root}, quietForeman...)...)
	if code != 0 {
		t.Fatalf("start: code %d, out %q, err %q", code, out, errb)
	}
	s := showForeman(t, e.root)
	if s.State != foremanRunning {
		t.Fatalf("running: %+v", s)
	}
	if err := syscall.Kill(s.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitGone(t, s.PID)
	if after := showForeman(t, e.root); after.State != foremanEnded || after.Since == nil || !after.Since.Equal(*s.Since) {
		t.Errorf("killed: %+v", after)
	}
	if code, out, _ := hyp("foreman", "show", "-C", e.root); code != 0 || !strings.Contains(out, "ended without stop, started ") {
		t.Errorf("show: %d %q", code, out)
	}
}

func TestForemanStartSaysWhyItFailed(t *testing.T) {
	e, _, _ := foremanStartEnv(t)
	start := time.Now()
	code, _, errb := hyp("foreman", "start", "-C", e.root, "--effort", "boundless")
	if code != 1 || !strings.Contains(errb, "did not start") || !strings.Contains(errb, "boundless") {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if time.Since(start) >= foremanStartWait {
		t.Error("the failure was found by the time limit")
	}
	if code, _, errb := hyp("foreman", "start", "-C", e.root, "--dry"); code != 2 || !strings.Contains(errb, "dry run") {
		t.Errorf("--dry: code %d, err %q", code, errb)
	}
	if s := showForeman(t, e.root); s.State != foremanStopped {
		t.Errorf("after: %+v", s)
	}
}
