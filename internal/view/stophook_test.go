package view

import (
	"fmt"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/hook"
)

// namedHook is stopHook for a turn with more than one.
func namedHook(clock, subtype, id, stderr string) string {
	return fmt.Sprintf(`{"type":"system","subtype":%q,"hook_id":%q,"hook_event":"Stop","output":%q,"stderr":%q,"exit_code":0,"written_at":%q}`,
		subtype, id, stderr, stderr, at(clock))
}

func TestTheOperatorsOwnStopHookIsNoVerify(t *testing.T) {
	l := newVerifyLane(t, board.InProgress, verifyBlock)
	started := func(clock string) { // either may start first
		l.stream(namedHook(clock, "hook_started", "bell"+clock, ""), namedHook(clock, "hook_started", "ours"+clock, ""))
	}
	started("10:00")
	l.stream(namedHook("10:01", "hook_response", "bell10:00", ""))
	v := l.view()
	if v.VerifyTook != 0 || !factsItem(t, v, "PVTI_a").Telemetry.Verifying() {
		t.Errorf("with the bell rung: took %s", v.VerifyTook)
	}
	l.stream(namedHook("12:00", "hook_response", "ours10:00", hook.VerifyMark+"\n"), `{"type":"result"}`)
	if got := l.view().VerifyTook; got != 2*time.Minute {
		t.Errorf("took %s, want the verify's 2m", got)
	}
	// A hyp that does not sign leaves two hooks that cannot be told apart: neither is measured.
	started("20:00")
	l.stream(namedHook("20:01", "hook_response", "bell20:00", ""), namedHook("23:00", "hook_response", "ours20:00", ""), `{"type":"result"}`)
	if got := l.view().VerifyTook; got != 2*time.Minute {
		t.Errorf("took %s, of a hook that is not known to be the verify", got)
	}
}
