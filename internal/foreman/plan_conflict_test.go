package foreman

import (
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// What a conflicting pull request gets after each way its rebase can have ended.
func TestPlanConflictRebase(t *testing.T) {
	started := func(n int, head string) journal.Entry { return entry(n, "rebase_started", "from", head) }
	failed := func(kind string) journal.Entry {
		return entry(2, "rebase_failed", "from", "abc", "failure_kind", kind, "reason", "it failed")
	}
	for _, tc := range []struct {
		name    string
		entries []journal.Entry
		action  string
		kind    string
	}{
		{"nothing tried", nil, ActRebase, watch.KindConflict},
		{"verify failed: woken for that", []journal.Entry{started(1, "abc"), failed("verify_failed")}, ActWake, KindVerifyFailed},
		{"attribution: the operator", []journal.Entry{started(1, "abc"), failed("attribution")}, ActNeedsYou, "attribution"},
		{"git failed: the operator", []journal.Entry{started(1, "abc"), failed("rebase_error")}, ActNeedsYou, "rebase_error"},
		{"pre_pr failed", []journal.Entry{started(1, "abc"), entry(2, "pre_pr_failed", "sha", "def")}, ActWake, KindPrePRFailed},
		{"push failed twice", []journal.Entry{entry(1, "push_failed"), entry(2, "push_failed")}, ActNeedsYou, KindPushFailed},
		{"ended with nothing to read: not again", []journal.Entry{started(1, "abc")}, ActWake, watch.KindConflict},
		{"tried at another head", []journal.Entry{started(1, "old")}, ActRebase, watch.KindConflict},
		{"a push since", []journal.Entry{started(1, "abc"), entry(2, "push", "sha", "abc")}, ActRebase, watch.KindConflict},
		{"wake budget used", []journal.Entry{entry(10, "wake", "failure_kind", "conflict"), entry(11, "wake", "failure_kind", "conflict"),
			started(12, "abc"), entry(13, "rebase_failed", "from", "abc", "failure_kind", "conflict")}, ActNeedsYou, watch.KindConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Plan(facts(func(f *Facts) {
				f.PR = verdict(watch.Red, watch.KindConflict)
				f.Entries = append(f.Entries, tc.entries...)
			}))
			if s.Action != tc.action || s.Kind != tc.kind {
				t.Fatalf("got %s/%s [%s] (%s), want %s/%s", s.Action, s.Kind, ops(s), s.Reason, tc.action, tc.kind)
			}
		})
	}
}
