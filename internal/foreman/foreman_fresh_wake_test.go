package foreman

import (
	"slices"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

func claudeFacts(mods ...func(*Facts)) Facts {
	return facts(append([]func(*Facts){func(f *Facts) {
		f.Harness = "claude"
		f.DiffStat = " widget.go | 3 ++-\n 1 file changed"
	}}, mods...)...)
}

// failureWakes is one lane per failure wake, with what its note must carry.
func failureWakes() map[string]struct {
	mod  func(*Facts)
	want []string
} {
	return map[string]struct {
		mod  func(*Facts)
		want []string
	}{
		watch.KindCIFailed: {func(f *Facts) {
			v := verdict(watch.Red, watch.KindCIFailed)
			v.Failing = []watch.Failing{{Name: "unit-tests", Conclusion: "failure"}}
			f.PR = v
		}, []string{"unit-tests"}},
		KindVerifyFailed: {func(f *Facts) {
			f.Choke.TurnFailed = true
			f.Entries = append(f.Entries, entry(5, lanerec.KindVerifyFailed, "command", "make verify", "output", "boom at widget.go:3"))
		}, []string{"make verify", "boom at widget.go:3"}},
		KindPrePRFailed: {func(f *Facts) {
			f.Pushed = ""
			f.Entries = append(f.Entries, entry(5, lanerec.KindPrePRFailed, "sha", "abc", "command", "make prepr", "output", "lint: unused x"))
		}, []string{"make prepr", "lint: unused x"}},
		KindReviewChanges: {func(f *Facts) {
			f.PR = verdict(watch.Green, "")
			f.Reviewers = []string{"rev"}
			f.Reviews = []watch.Review{{ID: "R1", Author: "rev", State: watch.ReviewChangesRequested, Commit: "abc"}}
		}, []string{"review-reply.md"}},
	}
}

func TestFailureWakeStartsAFreshSession(t *testing.T) {
	for kind, tc := range failureWakes() {
		for _, pane := range []string{PaneAlive, PaneExited} {
			t.Run(kind+" "+pane, func(t *testing.T) {
				s := Plan(claudeFacts(tc.mod, func(f *Facts) { f.Pane = pane }))
				if s.Action != ActWake || s.Kind != kind {
					t.Fatalf("step = %s %s (%s)", s.Action, s.Kind, s.Reason)
				}
				got := ops(s)
				want := "hyp:lane reopen"
				if pane == PaneAlive {
					want = "hyp:lane close_pane reopen"
				}
				if !strings.HasSuffix(got, want) || strings.Contains(got, "send") {
					t.Fatalf("ops = %q, want the suffix %q and no send", got, want)
				}
				if rot := s.Ops[slices.IndexFunc(s.Ops, func(o Op) bool { return o.Op == "reopen" })-1]; pane == PaneExited && rot.Argv[1] != "fresh-session" {
					t.Errorf("op before reopen = %v, want lane fresh-session", rot.Argv)
				}
				last := s.Ops[len(s.Ops)-1]
				if !last.Fresh {
					t.Fatal("reopen is not fresh: it would resume the failed session")
				}
				for _, w := range append([]string{".hyperion/brief.md", kind, "abc", "widget.go | 3"}, tc.want...) {
					if !strings.Contains(last.Prompt, w) {
						t.Errorf("prompt lacks %q:\n%s", w, last.Prompt)
					}
				}
			})
		}
	}
}

func TestCutOffTurnsStillResume(t *testing.T) {
	died := Plan(claudeFacts(func(f *Facts) { f.Pane = PaneExited; f.Choke = Choke{State: StateWorking} }))
	if got := ops(died); got != "hyp:brief hyp:wake-decision reopen" || died.Ops[2].Fresh {
		t.Errorf("died mid-turn: ops = %q, want a resume", got)
	}
	parked := Plan(claudeFacts(func(f *Facts) {
		f.Pane = PaneExited
		f.Entries = append(f.Entries, entry(5, lanerec.KindParked, "pool", "claude", "reset_at", at.Format("2006-01-02T15:04:05Z07:00")))
	}))
	if parked.Action != ActResume || parked.Ops[0].Op != "reopen" || parked.Ops[0].Fresh {
		t.Errorf("usage-limit reset: %s %q, want a resume", parked.Action, ops(parked))
	}
	nudge := Plan(claudeFacts(func(f *Facts) { f.Choke = Choke{State: StateChoked, Reason: "frozen"} }))
	if got := ops(nudge); got != "hyp:brief hyp:wake-decision key:escape send key:enter" {
		t.Errorf("choke nudge: ops = %q", got)
	}
}

func TestAgyWakesInPlaceAndSaysWhy(t *testing.T) {
	for kind, tc := range failureWakes() {
		s := Plan(claudeFacts(tc.mod, func(f *Facts) { f.Harness = "agy" }))
		if got := ops(s); !strings.HasSuffix(got, "send key:enter") {
			t.Fatalf("%s: ops = %q, want a wake in place", kind, got)
		}
		if note := s.Ops[len(s.Ops)-2].Note; !strings.Contains(note, "cannot be reopened") {
			t.Errorf("%s: note = %q", kind, note)
		}
	}
}

// The note goes into an argv element: whatever a job printed, it stays bounded, keeps the
// end of the log, and cannot carry a NUL.
func TestWakeNoteIsBounded(t *testing.T) {
	noise := strings.Repeat("`", 9000) + "\x00" + strings.Repeat("é long line\n", 5000) + "the last error"
	note := WakeNote(claudeFacts(func(f *Facts) { f.DiffStat = strings.Repeat("a.go | 1 +\n", 2000) }),
		watch.KindCIFailed, &Failure{Kind: watch.KindCIFailed, Head: "abc", Log: noise})
	if len(note) > MaxWakeNote {
		t.Fatalf("note is %d bytes, cap %d", len(note), MaxWakeNote)
	}
	if !strings.Contains(note, "the last error") || strings.ContainsRune(note, 0) {
		t.Errorf("note lost the end of the log, or holds a NUL:\n%s", note)
	}
}

// The log is fetched after planning, and a later tick finds it only in the journal.
func TestWakeNoteCarriesTheCILog(t *testing.T) {
	f := claudeFacts(failureWakes()[watch.KindCIFailed].mod)
	s := Plan(f)
	s.Record.Log = "FAIL TestWidget"
	RefreshWakeNote(f, &s)
	if p := s.Ops[len(s.Ops)-1].Prompt; !strings.Contains(p, "FAIL TestWidget") {
		t.Errorf("prompt lacks the fetched log:\n%s", p)
	}
	f.Entries = append(f.Entries, entry(5, lanerec.KindFailure, "failure_kind", watch.KindCIFailed, "head", "abc", "log", "FAIL TestGadget"))
	s = Plan(f)
	if p := s.Ops[len(s.Ops)-1].Prompt; !strings.Contains(p, "FAIL TestGadget") {
		t.Errorf("prompt lacks the journaled log:\n%s", p)
	}
}

// Claude refuses a --session-id it has seen, and a later resume must reach the new session.
func TestRecordFreshSessionRotatesTheSession(t *testing.T) {
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := lanerec.Info{
		Project: "acme-widgets", Item: "PVTI_x", Worktree: t.TempDir(), Harness: "claude", Session: "old",
		Launch: lanerec.Launch{Argv: []string{"claude", "--session-id", "old", "--model", "m", "go"}},
	}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	if err := RecordFreshSession(jr, rec.Project, board.Item{ID: rec.Item}.ID); err != nil {
		t.Fatal(err)
	}
	got, err := lanerec.ReadState(jr, rec.Project, rec.Item)
	if err != nil {
		t.Fatal(err)
	}
	if got.Session == "old" || got.Launch.Argv[2] != got.Session {
		t.Errorf("session = %q, argv = %v", got.Session, got.Launch.Argv)
	}
}
