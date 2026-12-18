package foreman

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

func TestPlanAutoMerge(t *testing.T) {
	for _, tc := range []struct {
		name   string
		f      Facts
		action string
		ops    string
	}{
		{
			name: "arms right after PR opens when merge.auto is set (pending CI)",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				f.PR = verdict(watch.Pending, "")
			}),
			action: ActAutoMerge,
			ops:    "hyp:automerge",
		},
		{
			name: "arms when CI is already green and merge.auto is set",
			f: facts(func(f *Facts) {
				f.AutoMerge = "squash"
				f.PR = verdict(watch.Green, "")
			}),
			action: ActAutoMerge,
			ops:    "hyp:automerge",
		},
		{
			name: "arms when CI is red and not yet attempted",
			f: facts(func(f *Facts) {
				f.AutoMerge = "merge"
				f.PR = verdict(watch.Red, "ci_failed")
			}),
			action: ActAutoMerge,
			ops:    "hyp:automerge",
		},
		{
			name: "unset merge.auto does not arm (pending)",
			f: facts(func(f *Facts) {
				f.AutoMerge = ""
				f.PR = verdict(watch.Pending, "")
			}),
			action: ActNone,
			ops:    "",
		},
		{
			name: "unset merge.auto moves straight to review when green",
			f: facts(func(f *Facts) {
				f.AutoMerge = ""
				f.PR = verdict(watch.Green, "")
			}),
			action: ActReview,
			ops:    "hyp:in-review",
		},
		{
			name: "human-gated item never arms auto-merge",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				f.Gated = "needs:human"
				f.PR = verdict(watch.Pending, "")
			}),
			action: ActNone,
			ops:    "",
		},
		{
			name: "agent-context diff never arms auto-merge (ADR 0017)",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				f.ContextFiles = []string{"AGENTS.md"}
				f.PR = verdict(watch.Pending, "")
			}),
			action: ActNone,
			ops:    "",
		},
		{
			name: "operator-run lane never arms auto-merge automatically",
			f: facts(func(f *Facts) {
				f.Operator = true
				f.AutoMerge = "rebase"
				f.PR = verdict(watch.Pending, "")
			}),
			action: ActNone,
			ops:    "",
		},
		{
			name: "draft PR is not armed",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				v := verdict(watch.Pending, "")
				v.Draft = true
				f.PR = v
			}),
			action: ActNone,
			ops:    "",
		},
		{
			name: "already armed for this PR does not arm again",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				f.PR = verdict(watch.Green, "")
				f.Entries = append(f.Entries, entry(5, lanerec.KindAutoMerge, "pr", 7, "method", "rebase"))
			}),
			action: ActReview,
			ops:    "hyp:in-review",
		},
		{
			name: "failed arm for this PR does not retry or fail lane (pending)",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				f.PR = verdict(watch.Pending, "")
				f.Entries = append(f.Entries, entry(5, lanerec.KindAutoMergeFailed, "pr", 7, "error", "not allowed"))
			}),
			action: ActNone,
			ops:    "",
		},
		{
			name: "failed arm for this PR still proceeds to In review when green",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				f.PR = verdict(watch.Green, "")
				f.Entries = append(f.Entries, entry(5, lanerec.KindAutoMergeFailed, "pr", 7, "error", "not allowed"))
			}),
			action: ActReview,
			ops:    "hyp:in-review",
		},
		{
			name: "failed arm for this PR still wakes on red CI",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				f.PR = verdict(watch.Red, "ci_failed")
				f.Entries = append(f.Entries, entry(5, lanerec.KindAutoMergeFailed, "pr", 7, "error", "not allowed"))
			}),
			action: ActWake,
			ops:    "hyp:brief hyp:wake-decision send key:enter",
		},
		{
			name: "new PR number in same run is armed even if earlier PR failed",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				v := verdict(watch.Pending, "")
				v.PR = 8
				f.PR = v
				f.Entries = append(f.Entries, entry(5, lanerec.KindAutoMergeFailed, "pr", 7, "error", "not allowed"))
			}),
			action: ActAutoMerge,
			ops:    "hyp:automerge",
		},
		{
			name: "earlier run arm entry before a new claim does not suppress arming",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				f.PR = verdict(watch.Pending, "")
				f.Entries = []journal.Entry{
					entry(0, lanerec.KindClaim),
					entry(1, lanerec.KindAutoMerge, "pr", 7, "method", "rebase"),
					entry(2, lanerec.KindClaim),
				}
			}),
			action: ActAutoMerge,
			ops:    "hyp:automerge",
		},
		{
			name: "merged PR still closes instead of arming",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				f.PR = verdict(watch.Merged, "")
			}),
			action: ActClose,
			ops:    "hyp:board hyp:lane close_pane",
		},
		{
			name: "closed PR still goes to Needs you instead of arming",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				f.PR = verdict(watch.Closed, "pr_closed")
			}),
			action: ActNeedsYou,
			ops:    "hyp:needs-you",
		},
		{
			name: "Needs you waits instead of arming",
			f: facts(func(f *Facts) {
				f.AutoMerge = "rebase"
				f.Item.Status = board.NeedsYou
				f.PR = verdict(watch.Pending, "")
			}),
			action: ActNone,
			ops:    "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Plan(tc.f)
			if s.Action != tc.action || ops(s) != tc.ops {
				t.Fatalf("got %s [%s] (%s), want %s [%s]", s.Action, ops(s), s.Reason, tc.action, tc.ops)
			}
		})
	}
}

func TestPlanAutoMergeOpArgv(t *testing.T) {
	s := Plan(facts(func(f *Facts) {
		f.AutoMerge = "rebase"
		f.PR = verdict(watch.Pending, "")
	}))
	if s.Action != ActAutoMerge || len(s.Ops) != 1 {
		t.Fatalf("unexpected step: %+v", s)
	}
	want := "automerge -C /src/acme-widgets --item PVTI_x 7"
	if got := strings.Join(s.Ops[0].Argv, " "); got != want {
		t.Errorf("argv = %q, want %q", got, want)
	}
	if !strings.Contains(s.Reason, "#7") || !strings.Contains(s.Reason, "rebase") {
		t.Errorf("reason = %q, want PR number and method", s.Reason)
	}
}

func TestAutoMergeError(t *testing.T) {
	es := []journal.Entry{
		entry(0, lanerec.KindClaim),
		entry(1, lanerec.KindAutoMergeFailed, "pr", 7, "error", "auto-merge disabled on repo"),
	}
	if got := AutoMergeError(es, 7); got != "auto-merge disabled on repo" {
		t.Fatalf("AutoMergeError(7) = %q, want error", got)
	}
	if got := AutoMergeError(es, 8); got != "" {
		t.Fatalf("AutoMergeError(8) = %q, want empty", got)
	}
	// A later successful arm clears the error for that PR.
	es = append(es, entry(2, lanerec.KindAutoMerge, "pr", 7, "method", "rebase"))
	if got := AutoMergeError(es, 7); got != "" {
		t.Fatalf("AutoMergeError after success = %q, want empty", got)
	}
	// A new claim starts a fresh run.
	es = []journal.Entry{
		entry(0, lanerec.KindClaim),
		entry(1, lanerec.KindAutoMergeFailed, "pr", 7, "error", "old run"),
		entry(2, lanerec.KindClaim),
	}
	if got := AutoMergeError(es, 7); got != "" {
		t.Fatalf("AutoMergeError from previous run = %q, want empty", got)
	}
}
