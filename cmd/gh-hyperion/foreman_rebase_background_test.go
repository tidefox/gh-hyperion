//go:build unix

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// What `hyp rebase` must do to run beside the foreman's loop. The loop itself is tested in
// internal/foreman/rebase_background_test.go.

// While a rebase is in commands.verify it holds the lane against a second rebase and a push,
// and when the foreman stops it the branch is put back and nothing is journaled.
func TestRebaseHoldsItsLaneAndStopsCleanly(t *testing.T) {
	dir := t.TempDir()
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	// The first push of the env is made before main moves, so only the rebase verifies.
	e := newRebaseEnv(t, ": >"+started+"; i=0; while [ ! -f "+release+" ] && [ $i -lt 600 ]; do sleep 0.05; i=$((i+1)); done")
	e.mainMoves("main.txt", "main\n")
	before := strings.Join(e.kinds(), " ")

	type result struct {
		code int
		err  string
	}
	done := make(chan result, 1)
	go func() {
		var out, errb bytes.Buffer
		code := run([]string{"rebase", "-C", e.lane}, &out, &errb)
		done <- result{code, errb.String()}
	}()
	defer os.WriteFile(release, nil, 0o644)
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case res := <-done:
			t.Fatalf("the rebase ended before verify ran: code %d, err %q", res.code, res.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("verify did not start")
		}
	}

	if running, err := lanePushRunning(e.jr, e.rec.Project, e.rec.Item); err != nil || !running {
		t.Fatalf("a tick would plan the lane during its rebase: running %v, err %v", running, err)
	}
	for _, command := range []string{"rebase", "push"} {
		var out, errb bytes.Buffer
		if code := run([]string{command, "-C", e.lane}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "of this lane is running") {
			t.Errorf("%s during the rebase: code %d, err %q", command, code, &errb)
		}
	}

	// The rebase listens for it by now: it did before it started verify.
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if res.code != 1 || !strings.Contains(res.err, "was stopped") {
			t.Errorf("code %d, err %q", res.code, res.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the rebase did not end")
	}
	if e.head() != e.pushedA || e.remoteBranch() != e.pushedA {
		t.Errorf("head %s, GitHub %s, want both at %s", e.head(), e.remoteBranch(), e.pushedA)
	}
	e.notMidRebase()
	if after := strings.Join(e.kinds(), " "); after != before {
		t.Errorf("journaled: %q, then %q", before, after)
	}
}
