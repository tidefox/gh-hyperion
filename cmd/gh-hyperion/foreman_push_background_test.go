package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// TestPushHoldsItsLaneAgainstTickAndSecondPush: while one `hyp push` of a lane is in
// commands.pre_pr, `hyp tick` plans nothing for the lane and a second push (a restarted
// foreman's, or a person's) is refused without being journaled as a failed push. The kernel
// holds the lock, so it is gone with the process that took it.
func TestPushHoldsItsLaneAgainstTickAndSecondPush(t *testing.T) {
	dir := t.TempDir()
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	prePR := ": >" + started + "; i=0; while [ ! -f " + release + " ] && [ $i -lt 600 ]; do sleep 0.05; i=$((i+1)); done; exit 1"
	adapter := strings.Replace(claimAdapter, "[commands]\n", "[commands]\npre_pr = "+strconv.Quote(prePR)+"\n", 1)
	if adapter == claimAdapter {
		t.Fatal("claimAdapter has no [commands] table")
	}
	e := newLaneEnvWith(t, adapter)
	head := e.commit(t)
	// The item is tier M: with its head already read by the reviewer step, the next act is the push.
	if _, err := e.jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindReviewerSkipped, map[string]any{"sha": head, "why": "off"}); err != nil {
		t.Fatal(err)
	}
	e.beat(t, hook.Beat{Event: "Stop"})

	if s := e.tick(t, "done\n"); s.Action != foreman.ActPush {
		t.Fatalf("before the push: %+v", s)
	}

	push := func() (int, string) {
		var out, errb bytes.Buffer
		code := run([]string{"push", "-C", e.info.Worktree}, &out, &errb)
		return code, errb.String()
	}
	type result struct {
		code int
		err  string
	}
	done := make(chan result, 1)
	go func() {
		code, errText := push()
		done <- result{code, errText}
	}()
	defer os.WriteFile(release, nil, 0o644)
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case res := <-done:
			t.Fatalf("the push ended before commands.pre_pr ran: code %d, err %q", res.code, res.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("commands.pre_pr did not start")
		}
	}

	if s := e.tick(t, "done\n"); s.Action != foreman.ActNone || len(s.Ops) != 0 || !strings.Contains(s.Reason, "push is running") {
		t.Errorf("tick during the push: %+v", s)
	}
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
	if code, errText := push(); code != 1 || !strings.Contains(errText, "another push of this lane is running") {
		t.Errorf("second push: code %d, err %q", code, errText)
	}
	if after := journaled(); after != before {
		t.Errorf("the refused push was journaled: %q, then %q", before, after)
	}

	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	res := <-done
	if res.code != 1 || !strings.Contains(res.err, "commands.pre_pr failed") {
		t.Fatalf("first push: code %d, err %q", res.code, res.err)
	}
	// The push is over, so the lane is planned again: its failed pre_pr wakes it.
	if s := e.tick(t, "done\n"); strings.Contains(s.Reason, "push is running") || s.Action == foreman.ActNone {
		t.Errorf("tick after the push: %+v", s)
	}
}
