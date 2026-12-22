package foreman

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// preprFlake is the recorded sequence: hyp push ran commands.pre_pr at head abc and it failed
// (a flaky test), the foreman woke the lane, and the lane ended its turn with nothing changed.
func preprFlake(dirty bool, sha string) []journal.Entry {
	return []journal.Entry{
		entry(0, "claim"),
		entry(1, "pre_pr_failed", "sha", "abc", "reason", "flaky test", "output", "--- FAIL: TestWidget\nFAIL"),
		entry(2, "wake", "failure_kind", "pre_pr_failed"),
		entry(3, "verify_passed", "sha", sha, "dirty", dirty, "state", "pass"),
	}
}

func unpushed(es []journal.Entry) func(*Facts) {
	return func(f *Facts) { f.Pushed, f.Entries = "", es }
}

func TestPrePRWokenLaneChangedNothingPushesAgain(t *testing.T) {
	es := preprFlake(false, "abc")
	s := Plan(facts(unpushed(es)))
	if s.Action != ActPush || ops(s) != "hyp:push" || !strings.Contains(s.Reason, "rerun") {
		t.Fatalf("woken, head unchanged, tree clean: %s %q ops %q; want a push", s.Action, s.Reason, ops(s))
	}

	// The rerun failed again: that is a real second failure. It is woken for (the budget
	// allows one more) and the same text twice goes to Needs you.
	again := append(append([]journal.Entry{}, es...),
		entry(4, "pre_pr_failed", "sha", "abc", "reason", "flaky test", "output", "--- FAIL: TestWidget\nFAIL"))
	if s := Plan(facts(unpushed(again))); s.Action != ActNeedsYou || s.Kind != "pre_pr_failed" || !strings.Contains(s.Reason, "same failure twice") {
		t.Errorf("same failure after the rerun: %s %q %q", s.Action, s.Kind, s.Reason)
	}
	other := append(append([]journal.Entry{}, es...),
		entry(4, "pre_pr_failed", "sha", "abc", "reason", "another", "output", "--- FAIL: TestGadget\nFAIL"))
	if s := Plan(facts(unpushed(other))); s.Action != ActWake || s.Kind != "pre_pr_failed" {
		t.Errorf("another failure after the rerun: %s %q %q", s.Action, s.Kind, s.Reason)
	}

	// The rerun passed: the push is journaled and the lane has nothing left to plan.
	pushed := append(append([]journal.Entry{}, es...), entry(4, "push", "sha", "abc", "pr", 7.0))
	if s := Plan(facts(func(f *Facts) { f.Entries = pushed })); s.Action == ActPush || s.Action == ActWake {
		t.Errorf("after the push passed: %s %q", s.Action, s.Reason)
	}
}

// The risky half: a lane that did not leave its tree clean, or whose turn ended at another
// commit, may have work the failure still stands against, so it is woken as before.
func TestPrePRWokenLaneWithWorkStillWakes(t *testing.T) {
	for name, es := range map[string][]journal.Entry{
		"dirty tree":          preprFlake(true, "abc"),
		"verify at a new sha": preprFlake(false, "def"),
		"no verify entry":     preprFlake(false, "abc")[:3],
		"verify before wake": {
			entry(0, "claim"),
			entry(1, "verify_passed", "sha", "abc", "dirty", false, "state", "pass"),
			entry(2, "pre_pr_failed", "sha", "abc", "reason", "flaky test"),
			entry(3, "wake", "failure_kind", "pre_pr_failed"),
		},
		"verify of a rebase": {
			entry(0, "claim"),
			entry(1, "pre_pr_failed", "sha", "abc", "reason", "flaky test"),
			entry(2, "wake", "failure_kind", "pre_pr_failed"),
			entry(3, "verify_passed", "sha", "abc", "dirty", false, "state", "pass", "source", "rebase"),
		},
		"no wake yet": {
			entry(0, "claim"),
			entry(1, "pre_pr_failed", "sha", "abc", "reason", "flaky test"),
			entry(2, "verify_passed", "sha", "abc", "dirty", false, "state", "pass"),
		},
	} {
		if s := Plan(facts(unpushed(es))); s.Action != ActWake || s.Kind != "pre_pr_failed" {
			t.Errorf("%s: %s %q %q; want a wake", name, s.Action, s.Kind, s.Reason)
		}
	}
}
