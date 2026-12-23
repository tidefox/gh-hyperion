//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// What hyp foreman run does beside its loop. The behaviour of the loop itself is tested in
// internal/foreman/background_test.go.

func TestForemanRunRunsAPushAndThePlanBesideTheLoop(t *testing.T) {
	r := newRunEnv(t)
	head := r.commit(t)
	// The head is already read by the reviewer step, so the next act is the push.
	if _, err := r.jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindReviewerSkipped, map[string]any{"sha": head, "why": "off"}); err != nil {
		t.Fatal(err)
	}
	r.beat(t, hook.Beat{Event: "Stop", Time: r.now})

	pushed := make(chan []string, 1)
	planned := make(chan []string, 1)
	foremanHyp = func(_ context.Context, argv []string) (string, error) {
		switch argv[0] {
		case "push":
			pushed <- argv
			return "", errors.New("refused by the fake")
		case "plan":
			planned <- argv
			// As hyp plan does when a write failed: the report, and a failure.
			return `{"source":"planner","called":true,"acts":[{}],"failed":1}`, errors.New("exit status 1")
		}
		return "", nil
	}
	out := r.foreman(t, "--once", "--claim=false", "--plan")
	for _, want := range []string{
		"PVTI_claim0102 push running in the background (1 of 2)",
		"(hyp) failed: refused by the fake",
		"plan finished: planner, one call; 1 writes, 1 failed",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("out lacks %q:\n%s", want, out)
		}
	}
	if len(pushed) != 1 || len(planned) != 1 {
		t.Fatalf("pushes %d, plans %d:\n%s", len(pushed), len(planned), out)
	}
	if got := strings.Join(<-planned, " "); got != "plan -C "+r.root+" --json" {
		t.Errorf("plan argv %q", got)
	}
}

func TestHypLimits(t *testing.T) {
	for command, want := range map[string]time.Duration{"push": 7500 * time.Second, "plan": 480 * time.Second, "board": 600 * time.Second} {
		if got := hypLimit(command); got != want {
			t.Errorf("%s: %s, want %s", command, got, want)
		}
	}
}

// A stopped push takes commands.pre_pr with it, although that runs in a process group of its
// own, and says nothing of the lane.
func TestStoppedPushEndsPrePRAndJournalsNothing(t *testing.T) {
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	prePR := "echo $$ >" + started + ".tmp && mv " + started + ".tmp " + started + "; sleep 60; :"
	adapter := strings.Replace(claimAdapter, "[commands]\n", "[commands]\npre_pr = "+strconv.Quote(prePR)+"\n", 1)
	e := newLaneEnvWith(t, adapter)
	e.commit(t)
	journaled := func() string {
		es, err := e.jr.Read("acme-widgets", "PVTI_claim0102")
		if err != nil {
			t.Fatal(err)
		}
		var kinds []string
		for _, en := range es {
			kinds = append(kinds, en.Kind)
		}
		return strings.Join(kinds, " ")
	}
	before := journaled()

	done := make(chan string, 1)
	go func() {
		var out, errb bytes.Buffer
		run([]string{"push", "-C", e.info.Worktree}, &out, &errb)
		done <- errb.String()
	}()
	var pid int
	for deadline := time.Now().Add(20 * time.Second); pid == 0; time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(started); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		if time.Now().After(deadline) {
			t.Fatal("commands.pre_pr did not start")
		}
	}
	// The push listens for it by now: it did before it started pre_pr.
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case errText := <-done:
		if !strings.Contains(errText, "commands.pre_pr was stopped") {
			t.Errorf("err %q", errText)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the push did not end")
	}
	if err := syscall.Kill(-pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("pre_pr's process group still runs: %v", err)
	}
	if after := journaled(); after != before {
		t.Errorf("journaled: %q, then %q", before, after)
	}
}
