package foreman

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

func TestPlanContextGateSuppressesAllAutomaticWakes(t *testing.T) {
	ctxFiles := func(files ...string) func(*Facts) {
		return func(f *Facts) { f.ContextFiles = files }
	}
	review := watch.Review{
		ID:          "PRR_1",
		Author:      "dana",
		State:       watch.ReviewChangesRequested,
		Commit:      "abc",
		SubmittedAt: at.Add(30 * time.Minute),
		Body:        "Please change this",
	}

	cases := []struct {
		name      string
		f         Facts
		wantKind  string
		wantOps   string
		wantFiles []string
		wantRec   bool
	}{
		{
			name:      "red CI ci_failed goes to Needs you",
			f:         facts(ctxFiles("AGENTS.md"), func(f *Facts) { f.PR = verdict(watch.Red, watch.KindCIFailed) }),
			wantKind:  watch.KindCIFailed,
			wantOps:   "hyp:needs-you",
			wantFiles: []string{"AGENTS.md"},
			wantRec:   true,
		},
		{
			name:      "red CI conflict goes to Needs you",
			f:         facts(ctxFiles("AGENTS.md"), func(f *Facts) { f.PR = verdict(watch.Red, watch.KindConflict) }),
			wantKind:  watch.KindConflict,
			wantOps:   "hyp:needs-you",
			wantFiles: []string{"AGENTS.md"},
			wantRec:   true,
		},
		{
			name:      "choked with alive pane closes pane and goes to Needs you",
			f:         facts(ctxFiles(".claude/settings.json", "AGENTS.md", "AGENTS.md"), func(f *Facts) { f.Choke = Choke{State: StateChoked, Reason: "frozen"} }),
			wantKind:  KindChoked,
			wantOps:   "hyp:needs-you close_pane",
			wantFiles: []string{".claude/settings.json", "AGENTS.md"},
		},
		{
			name:      "exited pane past grace goes to Needs you without reopen",
			f:         facts(ctxFiles("AGENTS.md"), func(f *Facts) { f.Pane = PaneExited; f.Choke = Choke{State: StateWorking} }),
			wantKind:  KindChoked,
			wantOps:   "hyp:needs-you",
			wantFiles: []string{"AGENTS.md"},
		},
		{
			name:      "verify failed twice goes to Needs you",
			f:         facts(ctxFiles("AGENTS.md"), func(f *Facts) { f.Choke.TurnFailed = true }),
			wantKind:  KindVerifyFailed,
			wantOps:   "hyp:needs-you",
			wantFiles: []string{"AGENTS.md"},
		},
		{
			name: "pre_pr failed at head goes to Needs you",
			f: facts(ctxFiles("AGENTS.md"), func(f *Facts) {
				f.Pushed = ""
				f.Entries = append(f.Entries, entry(1, lanerec.KindPrePRFailed, "sha", "abc", "reason", "scrub failed"))
			}),
			wantKind:  KindPrePRFailed,
			wantOps:   "hyp:needs-you",
			wantFiles: []string{"AGENTS.md"},
		},
		{
			name: "rebase conflict on green out-of-date PR goes to Needs you",
			f: facts(ctxFiles("AGENTS.md"), func(f *Facts) {
				f.AutoRebase = true
				v := verdict(watch.Green, "")
				v.MergeState = "behind"
				f.PR = v
				f.Entries = append(f.Entries, entry(1, lanerec.KindRebaseFailed, "from", "abc", "failure_kind", watch.KindConflict, "reason", "conflict in AGENTS.md"))
			}),
			wantKind:  watch.KindConflict,
			wantOps:   "hyp:needs-you",
			wantFiles: []string{"AGENTS.md"},
		},
		{
			name: "changes requested review goes to Needs you without review wake",
			f: facts(ctxFiles("AGENTS.md"), func(f *Facts) {
				f.PR = verdict(watch.Green, "")
				f.Reviews = []watch.Review{review}
				f.Reviewers = []string{"dana"}
			}),
			wantKind:  KindReviewChanges,
			wantOps:   "hyp:needs-you",
			wantFiles: []string{"AGENTS.md"},
		},
		{
			name: "parked lane after reset goes to Needs you instead of resuming",
			f: facts(ctxFiles("AGENTS.md"), func(f *Facts) {
				f.Entries = append(f.Entries, entry(10, lanerec.KindParked, "pool", "claude", "reset_at", at.Add(30*time.Minute).Format(time.RFC3339)))
			}),
			wantKind:  KindContextGated,
			wantOps:   "hyp:needs-you",
			wantFiles: []string{"AGENTS.md"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Plan(tc.f)
			if s.Action != ActNeedsYou {
				t.Fatalf("Action = %q, want %q (step: %+v)", s.Action, ActNeedsYou, s)
			}
			if s.Kind != tc.wantKind {
				t.Errorf("Kind = %q, want %q", s.Kind, tc.wantKind)
			}
			if got := ops(s); got != tc.wantOps {
				t.Errorf("ops = %q, want %q", got, tc.wantOps)
			}
			if tc.wantRec && s.Record == nil {
				t.Errorf("expected Record to be set for red CI failure")
			}
			for _, file := range tc.wantFiles {
				if !strings.Contains(s.Reason, file) {
					t.Errorf("Reason %q does not name %q", s.Reason, file)
				}
			}
			if len(s.Ops) == 0 || s.Ops[0].Op != "hyp" {
				t.Fatalf("missing needs-you hyp op: %+v", s.Ops)
			}
			joinedArgv := strings.Join(s.Ops[0].Argv, " ")
			for _, file := range tc.wantFiles {
				if !strings.Contains(joinedArgv, file) {
					t.Errorf("needs-you argv %q does not name %q", joinedArgv, file)
				}
			}
		})
	}
}

func TestPlanContextGateAllowsNonWakeLifecycle(t *testing.T) {
	withAgents := func(f *Facts) { f.ContextFiles = []string{"AGENTS.md"} }

	cases := []struct {
		name   string
		f      Facts
		action string
		ops    string
	}{
		{"unpushed commits still push", facts(withAgents, func(f *Facts) { f.Pushed = "" }), ActPush, "hyp:push"},
		{"green CI still moves to In review", facts(withAgents, func(f *Facts) { f.PR = verdict(watch.Green, "") }), ActReview, "hyp:in-review"},
		{"green CI under human gate goes to Needs you", facts(withAgents, func(f *Facts) { f.Gated = "risk:high"; f.PR = verdict(watch.Green, "") }), ActNeedsYou, "hyp:needs-you"},
		{"merged PR still closes", facts(withAgents, func(f *Facts) { f.PR = verdict(watch.Merged, "") }), ActClose, "hyp:board hyp:lane close_pane"},
		{"working stays working", facts(withAgents, func(f *Facts) { f.Choke = Choke{State: StateWorking, Reason: "fresh"} }), ActNone, ""},
		{"pending CI stays pending", facts(withAgents, func(f *Facts) { f.PR = verdict(watch.Pending, "") }), ActNone, ""},
		{"already Needs you waits", facts(withAgents, func(f *Facts) { f.Item.Status = board.NeedsYou; f.PR = verdict(watch.Red, watch.KindCIFailed) }), ActNone, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Plan(tc.f)
			if s.Action != tc.action || ops(s) != tc.ops {
				t.Fatalf("got action=%q ops=%q (%+v), want action=%q ops=%q", s.Action, ops(s), s, tc.action, tc.ops)
			}
		})
	}
}

func TestPlanWithoutContextFilesStillWakes(t *testing.T) {
	if s := Plan(facts(func(f *Facts) { f.PR = verdict(watch.Red, watch.KindCIFailed) })); s.Action != ActWake {
		t.Fatalf("red CI without context files: got %+v, want wake", s)
	}
	if s := Plan(facts(func(f *Facts) { f.Choke = Choke{State: StateChoked, Reason: "frozen"} })); s.Action != ActWake {
		t.Fatalf("choked without context files: got %+v, want wake", s)
	}
}
