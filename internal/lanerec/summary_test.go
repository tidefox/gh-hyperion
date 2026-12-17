package lanerec

import (
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

func TestSummarizeRun(t *testing.T) {
	e := func(kind string, fields map[string]any) journal.Entry {
		return journal.Entry{Kind: kind, Fields: fields}
	}

	t.Run("no claim yields zero summary", func(t *testing.T) {
		got := SummarizeRun([]journal.Entry{e(KindPush, map[string]any{"sha": "aaa"})})
		if got != (RunSummary{}) {
			t.Fatalf("got %+v, want zero", got)
		}
	})

	t.Run("clean single-turn lane with class", func(t *testing.T) {
		entries := []journal.Entry{
			e(KindClaim, map[string]any{"harness": "claude", "model": "claude-haiku-4-5", "model_class": ModelClassSmall}),
			e(KindVerifyFailed, map[string]any{"try": 1}),
			e(KindVerifyPassed, map[string]any{"try": 2}),
			e(KindPush, map[string]any{"sha": "111aaa", "pr": 7}),
			e(KindCISeen, map[string]any{"sha": "111aaa", "pr": 7}),
			e(KindReview, map[string]any{"pr": 7}),
		}
		got := SummarizeRun(entries)
		want := RunSummary{
			Harness:    "claude",
			Model:      "claude-haiku-4-5",
			ModelClass: ModelClassSmall,
			CIAttempts: 1,
			Wakes:      0,
			Turns:      1,
		}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("wakes, review wakes, verify failures, unseen ci_seen, and parks", func(t *testing.T) {
		entries := []journal.Entry{
			// Earlier finished run must not be counted.
			e(KindClaim, map[string]any{"harness": "agy", "model": "gemini-4-flash", "model_class": ModelClassSmall}),
			e(KindPush, map[string]any{"sha": "old1"}),
			e(KindWake, map[string]any{"failure_kind": "ci_failed", "n": 1}),
			e(KindClose, map[string]any{"forced": false}),
			// Current run.
			e(KindClaim, map[string]any{"harness": "claude", "model": "claude-opus-5-5", "model_class": ModelClassLarge}),
			e(KindVerifyFailed, map[string]any{"try": 1}),
			e(KindVerifyFailed, map[string]any{"try": 2}),
			e(KindFailure, map[string]any{"reason": "verify failed 2 times"}), // Stop-hook turn end
			e(KindWake, map[string]any{"failure_kind": "verify_failed", "n": 1}),
			e(KindVerifyPassed, map[string]any{"try": 1}),
			e(KindPush, map[string]any{"sha": "aaa111", "pr": 9}),
			e(KindFailure, map[string]any{"failure_kind": "ci_failed", "head": "aaa111", "reason": "test red"}), // CI failure, not a turn end
			e(KindParked, map[string]any{"pool": "claude"}),
			e(KindResumed, map[string]any{"pool": "claude"}),
			e(KindWake, map[string]any{"failure_kind": "ci_failed", "n": 1}),
			e(KindVerifyPassed, map[string]any{"try": 1}),
			e(KindPush, map[string]any{"sha": "bbb222", "pr": 9}),
			e(KindCISeen, map[string]any{"sha": "ccc333", "pr": 9}),
			e(KindReviewWake, map[string]any{"review_id": "PRR_1", "pr": 9, "round": 1}),
			e(KindVerifyPassed, map[string]any{"try": 1}),
			e(KindPush, map[string]any{"sha": "ddd444", "pr": 9}),
			e(KindClose, map[string]any{"forced": false}),
		}
		got := SummarizeRun(entries)
		want := RunSummary{
			Harness:    "claude",
			Model:      "claude-opus-5-5",
			ModelClass: ModelClassLarge,
			CIAttempts: 4, // aaa111, bbb222, ccc333 (unseen), ddd444
			Wakes:      3, // 2 wake + 1 review_wake; parked/resumed excluded
			Turns:      4, // 1 initial + 3 wakes (also 4 verify ends)
		}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("hookless harness counts initial turn plus wakes and defaults legacy model_class to pinned", func(t *testing.T) {
		entries := []journal.Entry{
			e(KindClaim, map[string]any{"harness": "agy", "model": "gemini-4-neon-high"}),
			e(KindPush, map[string]any{"sha": "s1"}),
			e(KindWake, map[string]any{"failure_kind": "ci_failed", "n": 1}),
			e(KindPush, map[string]any{"sha": "s2"}),
		}
		got := SummarizeRun(entries)
		want := RunSummary{
			Harness:    "agy",
			Model:      "gemini-4-neon-high",
			ModelClass: ModelClassPinned,
			CIAttempts: 2,
			Wakes:      1,
			Turns:      2,
		}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("extra verify_passed beyond wakes raises turns", func(t *testing.T) {
		entries := []journal.Entry{
			e(KindClaim, map[string]any{"harness": "claude", "model": "claude-sonnet-5-5", "model_class": ModelClassMedium}),
			e(KindVerifyPassed, map[string]any{"try": 1}),
			e(KindVerifyPassed, map[string]any{"try": 1}),
		}
		got := SummarizeRun(entries)
		if got.Turns != 2 || got.Wakes != 0 || got.CIAttempts != 0 {
			t.Fatalf("got %+v, want turns=2 wakes=0 ci_attempts=0", got)
		}
	})
}

func TestRunSummaryApplyFields(t *testing.T) {
	fields := map[string]any{"forced": false}
	RunSummary{
		Harness:    "claude",
		Model:      "claude-sonnet-5-5",
		ModelClass: ModelClassPinned,
		CIAttempts: 2,
		Wakes:      1,
		Turns:      2,
	}.ApplyFields(fields)

	if fields["harness"] != "claude" || fields["model"] != "claude-sonnet-5-5" ||
		fields["model_class"] != ModelClassPinned || fields["ci_attempts"] != 2 ||
		fields["wakes"] != 1 || fields["turns"] != 2 || fields["forced"] != false {
		t.Fatalf("fields = %+v", fields)
	}
}
