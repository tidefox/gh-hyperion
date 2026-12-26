//go:build unix

package main

import (
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func TestRebaseLimit(t *testing.T) {
	const m = time.Minute
	for _, turn := range []int{1, 30, 59, 60, 61, 90, 240} {
		for _, slots := range []int{0, 1} {
			a := &adapter.Adapter{}
			a.Deadlines.LaneTurnMinutes, a.Host.VerifySlots = turn, slots
			got := rebaseLimit(a)
			// verify and the push's pre_pr, each after as long a wait for a slot, then the
			// scan of what GitHub will show and the push.
			need := 2*time.Duration(turn)*m + scanTimeout + pushTimeout
			least := 2 * time.Hour
			if slots > 0 {
				need += 2 * time.Duration(turn) * m
				least += 2 * time.Duration(turn) * m
			}
			if got <= need || got < least {
				t.Errorf("turn %d, slots %d: %s, want over %s and at least %s", turn, slots, got, need, least)
			}
			if long := longLimit(a); long <= got {
				t.Errorf("turn %d, slots %d: the foreman's %s is not longer than %s", turn, slots, long, got)
			}
		}
	}
}

func shortRebaseLimit(t *testing.T, d time.Duration) {
	t.Helper()
	old := rebaseLimit
	rebaseLimit = func(*adapter.Adapter) time.Duration { return d }
	t.Cleanup(func() { rebaseLimit = old })
}

// stoppedByLimit runs a rebase that its own limit ends, and checks what is left behind.
func stoppedByLimit(t *testing.T, e *rebaseEnv) {
	t.Helper()
	shortRebaseLimit(t, 3*time.Second)
	res, code, errs := e.rebase()
	if code != rebaseFailedExit || res.Kind != kindStopped || res.Next != foreman.NeedsYou {
		t.Fatalf("code %d, result %+v, err %q", code, res, errs)
	}
	if e.head() != e.pushedA || e.remoteBranch() != e.pushedA {
		t.Error("the branch was not put back")
	}
	e.notMidRebase()
	x := entryOf(t, e.jr, lanerec.KindRebaseFailed)
	if x.Fields["failure_kind"] != kindStopped || x.Fields["from"] != e.pushedA {
		t.Errorf("entry = %+v", x)
	}
	noEntry(t, e.jr, lanerec.KindPushFailed)
	noEntry(t, e.jr, lanerec.KindPrePRFailed)
}

func TestRebaseStoppedDuringVerifyIsNotAFailedVerify(t *testing.T) {
	e := newRebaseEnv(t, "sleep 30")
	e.mainMoves("b.txt", "two\n")
	stoppedByLimit(t, e)
}

func TestRebaseStoppedDuringPrePRIsNotAFailedPush(t *testing.T) {
	e := newRebaseEnv(t, "true")
	e.setPrePR("sleep 30")
	e.mainMoves("b.txt", "two\n")
	stoppedByLimit(t, e)
}

func TestRebaseStoppedWaitingForASlotIsJournaled(t *testing.T) {
	e := slotRebase(t, "true")
	holdSlot(t, e.jr)
	stoppedByLimit(t, e)
}
