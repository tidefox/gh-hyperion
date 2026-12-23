package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
)

// The verify hook signs its answer where the harness shows it to no one, and a pass still says
// nothing on standard output.
func TestTheVerifyHookSignsItsAnswer(t *testing.T) {
	wt, _ := hookLane(t)
	old := verifyRunner
	t.Cleanup(func() { verifyRunner = old })
	code := 0
	verifyRunner = func(context.Context, string, string, time.Duration) (string, int, bool) { return "", code, false }
	stop := hookJSON(map[string]any{"cwd": wt, "session_id": "s1", "hook_event_name": "Stop"})
	exit, out, errb := runHook("verify", stop)
	if exit != 0 || out != "" || errb != hook.VerifyMark+"\n" {
		t.Errorf("a pass: code %d, out %q, err %q", exit, out, errb)
	}
	code = 1
	if _, out, errb = runHook("verify", stop); !strings.HasPrefix(out, "{") || errb != hook.VerifyMark+"\n" {
		t.Errorf("a failure: out %q, err %q", out, errb)
	}
}
