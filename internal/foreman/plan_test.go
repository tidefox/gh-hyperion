package foreman

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

func facts(mods ...func(*Facts)) Facts {
	f := Facts{
		Item:  board.Item{ID: "PVTI_x", Kind: "issue", Status: board.InProgress, Lane: "1", Repo: "acme/widgets", Number: 31},
		Local: true, Dir: "/src/acme-widgets", Worktree: "/src/acme-widgets-x", Branch: "feat/x",
		Entries: []journal.Entry{entry(0, "claim")}, Pane: PaneAlive,
		Choke: Choke{State: StateTurnEnded}, Ahead: 1, Head: "abc", Pushed: "abc",
		Now: at.Add(time.Hour), // long after the claim at `at`: no grace
	}
	for _, m := range mods {
		m(&f)
	}
	return f
}

func verdict(v, kind string) *watch.Verdict {
	return &watch.Verdict{Verdict: v, Kind: kind, Reason: "reason of " + v, PR: 7, URL: "https://github.com/acme/widgets/pull/7", Head: "abc", Repo: "acme/widgets"}
}

func ops(s Step) string {
	var parts []string
	for _, o := range s.Ops {
		switch o.Op {
		case "hyp":
			parts = append(parts, "hyp:"+o.Argv[0])
		case "send":
			parts = append(parts, "send")
		case "key":
			parts = append(parts, "key:"+o.Key)
		default:
			parts = append(parts, o.Op)
		}
	}
	return strings.Join(parts, " ")
}

func TestPlan(t *testing.T) {
	used := func(kind string) func(*Facts) {
		return func(f *Facts) {
			f.Entries = append(f.Entries, entry(10, "wake", "failure_kind", kind), entry(11, "wake", "failure_kind", kind))
		}
	}
	justClaimed := func(f *Facts) { f.Now = at.Add(10 * time.Second) }
	beat := func(event string, age int) func(*Facts) {
		return func(f *Facts) { f.Choke.BeatEvent, f.Choke.BeatAgeSecs = event, age }
	}
	for _, tc := range []struct {
		name   string
		f      Facts
		action string
		kind   string
		ops    string
	}{
		{"another host's lane", facts(func(f *Facts) { f.Local = false }), ActNone, "", ""},
		{"a merged pull request closes the lane", facts(func(f *Facts) { f.PR = verdict(watch.Merged, "") }), ActClose, "", "hyp:board hyp:lane close_pane"},
		{"a human merged it out of Needs you", facts(func(f *Facts) { f.Item.Status = board.NeedsYou; f.PR = verdict(watch.Merged, "") }), ActClose, "", "hyp:board hyp:lane close_pane"},
		{"merged, pane already gone", facts(func(f *Facts) { f.Pane = PaneMissing; f.PR = verdict(watch.Merged, "") }), ActClose, "", "hyp:board hyp:lane"},
		{"Needs you waits for the human", facts(func(f *Facts) { f.Item.Status = board.NeedsYou; f.PR = verdict(watch.Red, "ci_failed") }), ActNone, "", ""},
		{"closed without a merge", facts(func(f *Facts) { f.PR = verdict(watch.Closed, "pr_closed") }), ActNeedsYou, "pr_closed", "hyp:needs-you"},
		{"permission prompt: at once", facts(func(f *Facts) { f.Choke.State = StatePermissionPrompt }), ActNeedsYou, "permission_prompt", "hyp:needs-you"},
		{"working", facts(func(f *Facts) { f.Choke = Choke{State: StateWorking, Reason: "fresh"} }), ActNone, "", ""},
		{"choked: nudge", facts(func(f *Facts) { f.Choke = Choke{State: StateChoked, Reason: "frozen"} }), ActWake, "choked", "hyp:brief hyp:wake-decision key:escape send key:enter"},
		{"choked, budget used: kill and ask", facts(used("choked"), func(f *Facts) { f.Choke = Choke{State: StateChoked, Reason: "frozen"} }), ActNeedsYou, "choked", "hyp:needs-you close_pane"},
		{"harness exited mid-turn: resume", facts(func(f *Facts) { f.Pane = PaneExited; f.Choke = Choke{State: StateWorking} }), ActWake, "choked", "hyp:brief hyp:wake-decision reopen"},
		{"pane gone mid-turn, budget used", facts(used("choked"), func(f *Facts) { f.Pane = PaneMissing; f.Choke = Choke{State: StateWorking} }), ActNeedsYou, "choked", "hyp:needs-you"},
		// A foreman tick between a claim and its pane's label sees no pane: the first harness is
		// starting, and a reopen would run a second one on the same session.
		{"just claimed, pane missing: wait", facts(justClaimed, func(f *Facts) { f.Pane = PaneMissing; f.Choke = Choke{State: StateWorking} }), ActNone, "", ""},
		{"just claimed, pane exited: wait", facts(justClaimed, func(f *Facts) { f.Pane = PaneExited; f.Choke = Choke{State: StateWorking} }), ActNone, "", ""},
		{"just claimed, pane missing, choked: still wait", facts(justClaimed, func(f *Facts) { f.Pane = PaneMissing; f.Choke = Choke{State: StateChoked, Reason: "frozen"} }), ActNone, "", ""},
		{"just claimed, pane alive and choked: nudge", facts(justClaimed, func(f *Facts) { f.Choke = Choke{State: StateChoked, Reason: "frozen"} }), ActWake, "choked", "hyp:brief hyp:wake-decision key:escape send key:enter"},
		{"just claimed, turn ended, pane gone: carry on", facts(justClaimed, func(f *Facts) { f.Pane = PaneMissing }), ActNone, "", ""},
		{"just claimed, a merged pull request still closes", facts(justClaimed, func(f *Facts) { f.Pane = PaneMissing; f.PR = verdict(watch.Merged, "") }), ActClose, "", "hyp:board hyp:lane"},
		{"grace over, pane missing: resume", facts(func(f *Facts) { f.Now = at.Add(ClaimGrace); f.Pane = PaneMissing; f.Choke = Choke{State: StateWorking} }), ActWake, "choked", "hyp:brief hyp:wake-decision reopen"},
		// A harness that beat a moment ago is alive, whatever the pane says.
		{"pane missing, harness beat a moment ago: no reopen", facts(beat("PostToolUse", 20), func(f *Facts) { f.Pane = PaneMissing; f.Choke.State = StateWorking }), ActNone, "", ""},
		{"pane exited, harness beat a moment ago: no reopen", facts(beat("verify_start", 20), func(f *Facts) { f.Pane = PaneExited; f.Choke.State = StateWorking }), ActNone, "", ""},
		{"pane missing, last beat long ago: resume", facts(beat("PostToolUse", int(ClaimGrace/time.Second)), func(f *Facts) { f.Pane = PaneMissing; f.Choke.State = StateWorking }), ActWake, "choked", "hyp:brief hyp:wake-decision reopen"},
		{"CI red, harness beat a moment ago, pane gone: no reopen", facts(beat("StopBlocked", 5), func(f *Facts) { f.Pane = PaneMissing; f.PR = verdict(watch.Red, "ci_failed") }), ActNone, "", ""},
		{"CI red, turn ended, pane gone: resume", facts(beat("Stop", 5), func(f *Facts) { f.Pane = PaneMissing; f.PR = verdict(watch.Red, "ci_failed") }), ActWake, "ci_failed", "hyp:brief hyp:wake-decision reopen"},
		{"verify failed twice", facts(func(f *Facts) { f.Choke.TurnFailed = true }), ActWake, "verify_failed", "hyp:brief hyp:wake-decision send key:enter"},
		{"verify failed, budget used", facts(used("verify_failed"), func(f *Facts) { f.Choke.TurnFailed = true }), ActNeedsYou, "verify_failed", "hyp:needs-you"},
		{"ended with unpushed work", facts(func(f *Facts) { f.Pushed = "" }), ActPush, "", "hyp:push"},
		{"ended with new commits since the push", facts(func(f *Facts) { f.Head = "def" }), ActPush, "", "hyp:push"},
		{"ended with nothing to push", facts(func(f *Facts) { f.Pushed = ""; f.Ahead = 0 }), ActNeedsYou, "no_commits", "hyp:needs-you"},
		{"push failed twice", facts(func(f *Facts) {
			f.Pushed = ""
			f.Entries = append(f.Entries, entry(1, "push_failed"), entry(2, "push_failed"))
		}), ActNeedsYou, "push_failed", "hyp:needs-you"},
		{"push failed once, tries again", facts(func(f *Facts) { f.Pushed = ""; f.Entries = append(f.Entries, entry(1, "push_failed")) }), ActPush, "", "hyp:push"},
		// hyp push ran commands.pre_pr on this head and it failed: the lane can fix that, so it is
		// woken (not pushed again, which would fail the same way) until its wakes run out.
		{"pre_pr failed at this head: wake", facts(func(f *Facts) {
			f.Pushed = ""
			f.Entries = append(f.Entries, entry(1, "pre_pr_failed", "sha", "abc", "reason", "scrub failed"))
		}), ActWake, "pre_pr_failed", "hyp:brief hyp:wake-decision send key:enter"},
		{"pre_pr failed at this head, wakes used", facts(used("pre_pr_failed"), func(f *Facts) {
			f.Pushed = ""
			f.Entries = append(f.Entries, entry(1, "pre_pr_failed", "sha", "abc"))
		}), ActNeedsYou, "pre_pr_failed", "hyp:needs-you"},
		{"pre_pr failed, woken, nothing committed: wake again", facts(func(f *Facts) {
			f.Pushed = ""
			f.Entries = append(f.Entries, entry(1, "pre_pr_failed", "sha", "abc"), entry(2, "wake", "failure_kind", "pre_pr_failed"))
		}), ActWake, "pre_pr_failed", "hyp:brief hyp:wake-decision send key:enter"},
		{"pre_pr failed, then a new commit: push again", facts(func(f *Facts) {
			f.Pushed, f.Head = "", "def"
			f.Entries = append(f.Entries, entry(1, "pre_pr_failed", "sha", "abc"), entry(2, "wake", "failure_kind", "pre_pr_failed"))
		}), ActPush, "", "hyp:push"},
		{"pre_pr failed in an earlier run: push", facts(func(f *Facts) {
			f.Pushed = ""
			f.Entries = []journal.Entry{entry(0, "claim"), entry(1, "pre_pr_failed", "sha", "abc"), entry(2, "claim")}
		}), ActPush, "", "hyp:push"},
		{"pre_pr failed, nothing to push", facts(func(f *Facts) {
			f.Pushed, f.Ahead = "", 0
			f.Entries = append(f.Entries, entry(1, "pre_pr_failed", "sha", "abc"))
		}), ActNeedsYou, "no_commits", "hyp:needs-you"},
		{"pushed, no pull request yet", facts(), ActNone, "", ""},
		{"pending", facts(func(f *Facts) { f.PR = verdict(watch.Pending, "") }), ActNone, "", ""},
		{"green asks for review", facts(func(f *Facts) { f.PR = verdict(watch.Green, "") }), ActReview, "", "hyp:in-review"},
		{"green and already in review", facts(func(f *Facts) { f.Item.Status = board.InReview; f.PR = verdict(watch.Green, "") }), ActNone, "", ""},
		{"green under a human gate", facts(func(f *Facts) { f.Gated = "risk:high"; f.PR = verdict(watch.Green, "") }), ActNeedsYou, "gate", "hyp:needs-you"},
		{"red: wake", facts(func(f *Facts) { f.PR = verdict(watch.Red, "ci_failed") }), ActWake, "ci_failed", "hyp:brief hyp:wake-decision send key:enter"},
		{"red conflict: wake", facts(func(f *Facts) { f.PR = verdict(watch.Red, "conflict") }), ActWake, "conflict", "hyp:brief hyp:wake-decision send key:enter"},
		{"red, wakes used", facts(used("ci_failed"), func(f *Facts) { f.PR = verdict(watch.Red, "ci_failed") }), ActNeedsYou, "ci_failed", "hyp:needs-you"},
		{"red, but another kind's budget is used", facts(used("conflict"), func(f *Facts) { f.PR = verdict(watch.Red, "ci_failed") }), ActWake, "ci_failed", "hyp:brief hyp:wake-decision send key:enter"},
		{"red, a human must act", facts(func(f *Facts) { f.PR = verdict(watch.Red, "action_required") }), ActNeedsYou, "action_required", "hyp:needs-you"},
		{"red, cancelled", facts(func(f *Facts) { f.PR = verdict(watch.Red, "ci_cancelled") }), ActNeedsYou, "ci_cancelled", "hyp:needs-you"},
		{"CI never started", facts(func(f *Facts) { f.PR = verdict(watch.NoStart, "ci_no_start") }), ActNeedsYou, "ci_no_start", "hyp:needs-you"},
		{"CI past its deadline", facts(func(f *Facts) { f.PR = verdict(watch.Deadline, "ci_deadline") }), ActNeedsYou, "ci_deadline", "hyp:needs-you"},
	} {
		s := Plan(tc.f)
		if s.Action != tc.action || s.Kind != tc.kind || ops(s) != tc.ops {
			t.Errorf("%s: %s/%s [%s] (%s), want %s/%s [%s]", tc.name, s.Action, s.Kind, ops(s), s.Reason, tc.action, tc.kind, tc.ops)
		}
		for _, o := range s.Ops {
			if strings.Contains(strings.Join(o.Argv, " "), "merge") || strings.Contains(strings.ToLower(o.Text), "merge") {
				t.Errorf("%s: the plan merges: %+v", tc.name, o)
			}
		}
		if (tc.action == ActClose) != s.ClaimNext {
			t.Errorf("%s: claim_next %v", tc.name, s.ClaimNext)
		}
	}
}

// A lane the foreman has woken twice for CI is the human's, however red the checks stay;
// and no plan ever advances a gated item to review.
func TestPlanNeverAdvancesAGate(t *testing.T) {
	for _, status := range []string{board.InProgress, board.InReview} {
		f := facts(func(f *Facts) { f.Gated = "needs:human"; f.Item.Status = status; f.PR = verdict(watch.Green, "") })
		s := Plan(f)
		if s.Action != ActNeedsYou || s.Kind != "gate" {
			t.Errorf("%s: %+v", status, s)
		}
		for _, o := range s.Ops {
			if len(o.Argv) > 0 && (o.Argv[0] == "in-review" || o.Argv[0] == "board") {
				t.Errorf("%s: %+v", status, o)
			}
		}
	}
}

func TestPlanOpsAreComplete(t *testing.T) {
	s := Plan(facts(func(f *Facts) { f.PR = verdict(watch.Red, "ci_failed") }))
	if s.Record == nil || s.Record.Kind != "ci_failed" || s.Record.Head != "abc" || !strings.Contains(s.Record.Output, "reason of red") {
		t.Errorf("record %+v", s.Record)
	}
	want := []string{"brief", "-C", "/src/acme-widgets"}
	if got := s.Ops[0].Argv; strings.Join(got[:3], " ") != strings.Join(want, " ") || got[3] != "PVTI_x" {
		t.Errorf("brief argv %v", got)
	}
	if w := s.Ops[1].Argv; w[0] != "wake-decision" || !contains(w, "--record") || w[len(w)-1] != "ci_failed" || w[len(w)-2] != "PVTI_x" {
		t.Errorf("wake argv %v", w)
	}
	if send := s.Ops[2]; send.Op != "send" || !strings.Contains(send.Text, "brief.md") || strings.Contains(send.Text, "reason of red") {
		t.Errorf("wake text %q (CI output is never typed into a pane)", send.Text)
	}
	if push := Plan(facts(func(f *Facts) { f.Pushed = "" })).Ops[0]; strings.Join(push.Argv, " ") != "push -C /src/acme-widgets-x" {
		t.Errorf("push argv %v", push.Argv)
	}
	if n := Plan(facts(func(f *Facts) { f.Choke.State = StatePermissionPrompt })).Ops[0]; n.Stdin != "screen" || !contains(n.Argv, "permission_prompt") {
		t.Errorf("needs-you op %+v", n)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestPRNumberAndAge(t *testing.T) {
	es := []journal.Entry{entry(0, "push", "sha", "a", "pr", 0.0), entry(1, "push", "sha", "b", "pr", 7.0), entry(2, "push", "sha", "c", "pr", 0.0)}
	if got := PRNumber(es); got != 7 {
		t.Errorf("PRNumber %d", got)
	}
	if PRNumber(nil) != 0 {
		t.Error("none")
	}
	for d, want := range map[string]string{"30s": "30s", "5m": "5m", "90m": "1h30m", "50h": "2d"} {
		dur, _ := time.ParseDuration(d)
		if got := Age(at.Add(dur), at); got != want {
			t.Errorf("Age(%s) = %s, want %s", d, got, want)
		}
	}
	if Age(at, time.Time{}) != "-" {
		t.Error("zero")
	}
}

// A command with a subcommand takes its flags after the subcommand: `hyp board move -C dir`,
// never `hyp board -C dir move`, which hyp rejects as bad usage.
func TestPlanPutsDirAfterTheSubcommand(t *testing.T) {
	s := Plan(facts(func(f *Facts) { f.PR = verdict(watch.Merged, "") }))
	want := []string{
		"board move -C /src/acme-widgets PVTI_x " + board.Done,
		"lane done -C /src/acme-widgets PVTI_x",
	}
	for i, w := range want {
		if got := strings.Join(s.Ops[i].Argv, " "); got != w {
			t.Errorf("op %d: argv %q, want %q", i, got, w)
		}
	}
}

func TestPlanPauseAndBudgetGateClaimAndNeverKillRunningLanes(t *testing.T) {
	now := at.Add(time.Hour)
	paused := &Pause{Since: at.Add(30 * time.Minute), Reason: "hold"}

	// Merged PR: closes the lane, but withholds claim_next while paused or past budget, and
	// claims again once the pause is cleared.
	for _, tc := range []struct {
		name         string
		gate         ClaimGateInput
		claimNext    bool
		claimBlocked string
	}{
		{"unpaused and within budget claims", ClaimGateInput{Claims: 1, MaxClaims: 2, Until: now.Add(time.Hour), Now: now}, true, ""},
		{"paused withholds claim", ClaimGateInput{Paused: paused, Now: now}, false, StopPaused},
		{"past max claims withholds claim", ClaimGateInput{Claims: 2, MaxClaims: 2, Now: now}, false, StopMaxClaims},
		{"past end time withholds claim", ClaimGateInput{Until: now.Add(-time.Minute), Now: now}, false, StopUntil},
		{"pause cleared claims again", ClaimGateInput{Paused: nil, Claims: 1, MaxClaims: 2, Now: now}, true, ""},
	} {
		t.Run("merged/"+tc.name, func(t *testing.T) {
			f := facts(func(f *Facts) {
				f.PR = verdict(watch.Merged, "")
				f.ClaimGate = tc.gate
			})
			s := Plan(f)
			if s.Action != ActClose || ops(s) != "hyp:board hyp:lane close_pane" {
				t.Fatalf("merged lane must still close: %+v (%s)", s, ops(s))
			}
			if s.ClaimNext != tc.claimNext || s.ClaimBlocked != tc.claimBlocked {
				t.Fatalf("claim_next=%v blocked=%q (%q), want %v/%q", s.ClaimNext, s.ClaimBlocked, s.NoClaimReason, tc.claimNext, tc.claimBlocked)
			}
			if !tc.claimNext && s.NoClaimReason == "" {
				t.Error("expected a human-readable no_claim_reason when claim is withheld")
			}
		})
	}

	// Running lanes go on undisturbed while paused or past either budget; never killed.
	gates := map[string]ClaimGateInput{
		"paused":          {Paused: paused, Now: now},
		"past max claims": {Claims: 3, MaxClaims: 3, Now: now},
		"past end time":   {Until: now.Add(-time.Second), Now: now},
	}
	for gname, gate := range gates {
		for _, tc := range []struct {
			name   string
			mod    func(*Facts)
			action string
			ops    string
		}{
			{"working", func(f *Facts) { f.Choke = Choke{State: StateWorking, Reason: "fresh"} }, ActNone, ""},
			{"unpushed commits", func(f *Facts) { f.Pushed = "" }, ActPush, "hyp:push"},
			{"red CI wakes", func(f *Facts) { f.PR = verdict(watch.Red, "ci_failed") }, ActWake, "hyp:brief hyp:wake-decision send key:enter"},
			{"green CI reviews", func(f *Facts) { f.PR = verdict(watch.Green, "") }, ActReview, "hyp:in-review"},
		} {
			t.Run(gname+"/"+tc.name, func(t *testing.T) {
				f := facts(tc.mod, func(f *Facts) { f.ClaimGate = gate })
				s := Plan(f)
				if s.Action != tc.action || ops(s) != tc.ops {
					t.Fatalf("got %s [%s], want %s [%s]", s.Action, ops(s), tc.action, tc.ops)
				}
				for _, o := range s.Ops {
					if o.Op == "close_pane" {
						t.Fatalf("killed running lane's session to enforce %s: %+v", gname, s.Ops)
					}
				}
			})
		}
	}
}

func TestPlanRebaseAndForcedPush(t *testing.T) {
	behind := func(mods ...func(*watch.Verdict)) *watch.Verdict {
		v := verdict(watch.Green, "")
		v.State, v.Base, v.DefaultBranch, v.MergeState = "open", "main", "main", "behind"
		for _, m := range mods {
			m(v)
		}
		return v
	}
	used := func(kind string) func(*Facts) {
		return func(f *Facts) {
			f.Entries = append(f.Entries, entry(10, "wake", "failure_kind", kind), entry(11, "wake", "failure_kind", kind))
		}
	}

	for _, tc := range []struct {
		name     string
		f        Facts
		action   string
		kind     string
		ops      string
		wantArgv string // optional: check Ops[0].Argv joined
		noRecord bool
	}{
		{
			name:     "green behind with rebase.auto: rebases",
			f:        facts(func(f *Facts) { f.AutoRebase = true; f.PR = behind() }),
			action:   ActRebase,
			ops:      "hyp:rebase",
			wantArgv: "rebase -C /src/acme-widgets-x",
		},
		{
			name:     "in review behind with rebase.auto: rebases",
			f:        facts(func(f *Facts) { f.AutoRebase = true; f.Item.Status = board.InReview; f.PR = behind() }),
			action:   ActRebase,
			ops:      "hyp:rebase",
			wantArgv: "rebase -C /src/acme-widgets-x",
		},
		{
			name:   "green behind without rebase.auto: moves to review, no rebase",
			f:      facts(func(f *Facts) { f.AutoRebase = false; f.PR = behind() }),
			action: ActReview,
			ops:    "hyp:in-review",
		},
		{
			name:   "in review behind without rebase.auto: waits, no rebase",
			f:      facts(func(f *Facts) { f.AutoRebase = false; f.Item.Status = board.InReview; f.PR = behind() }),
			action: ActNone,
		},
		{
			name: "working lane behind with rebase.auto: refuses to rebase",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.Choke = Choke{State: StateWorking, Reason: "fresh"}
				f.Item.Status = board.InReview
				f.PR = behind()
			}),
			action: ActNone,
		},
		{
			name:   "gated behind with rebase.auto: hands to human, no rebase",
			f:      facts(func(f *Facts) { f.AutoRebase = true; f.Gated = "needs:human"; f.PR = behind() }),
			action: ActNeedsYou,
			kind:   KindGate,
			ops:    "hyp:needs-you",
		},
		{
			name:   "Needs you behind with rebase.auto: waits, no rebase",
			f:      facts(func(f *Facts) { f.AutoRebase = true; f.Item.Status = board.NeedsYou; f.PR = behind() }),
			action: ActNone,
		},
		{
			name: "draft behind with rebase.auto: no rebase",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.Item.Status = board.InReview
				f.PR = behind(func(v *watch.Verdict) { v.Draft = true })
			}),
			action: ActNone,
		},
		{
			name: "changes requested behind with rebase.auto: no rebase",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.Item.Status = board.InReview
				f.PR = behind(func(v *watch.Verdict) { v.Review = "changes_requested" })
			}),
			action: ActNone,
		},
		{
			name: "non-default base branch behind: no rebase",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.Item.Status = board.InReview
				f.PR = behind(func(v *watch.Verdict) { v.Base = "release/1" })
			}),
			action: ActNone,
		},
		{
			name: "pending behind with rebase.auto: waits, no rebase",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.PR = behind(func(v *watch.Verdict) { v.Verdict = watch.Pending })
			}),
			action: ActNone,
		},
		{
			name: "stale PR head behind: no rebase",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.Item.Status = board.InReview
				f.PR = behind(func(v *watch.Verdict) { v.Head = "old" })
			}),
			action: ActNone,
		},
		{
			name: "rebase conflict at this head: wakes lane",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.PR = behind()
				f.Entries = append(f.Entries, entry(1, "rebase_failed", "from", "abc", "failure_kind", "conflict", "reason", "conflicts in a.txt", "files", "a.txt"))
			}),
			action: ActWake,
			kind:   watch.KindConflict,
			ops:    "hyp:brief hyp:wake-decision send key:enter",
		},
		{
			name: "rebase conflict woken once, still same head: wakes again",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.PR = behind()
				f.Entries = append(f.Entries,
					entry(1, "rebase_failed", "from", "abc", "failure_kind", "conflict", "reason", "conflicts in a.txt"),
					entry(2, "wake", "failure_kind", "conflict"))
			}),
			action: ActWake,
			kind:   watch.KindConflict,
			ops:    "hyp:brief hyp:wake-decision send key:enter",
		},
		{
			name: "rebase conflict, budget used: needs you",
			f: facts(used(watch.KindConflict), func(f *Facts) {
				f.AutoRebase = true
				f.PR = behind()
				f.Entries = append(f.Entries, entry(12, "rebase_failed", "from", "abc", "failure_kind", "conflict", "reason", "conflicts in a.txt"))
			}),
			action: ActNeedsYou,
			kind:   watch.KindConflict,
			ops:    "hyp:needs-you",
		},
		{
			name: "rebase verify_failed at this head: wakes lane",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.PR = behind()
				f.Entries = append(f.Entries, entry(1, "rebase_failed", "from", "abc", "failure_kind", "verify_failed", "reason", "tests fail after rebase"))
			}),
			action: ActWake,
			kind:   KindVerifyFailed,
			ops:    "hyp:brief hyp:wake-decision send key:enter",
		},
		{
			name: "rebase attribution failure: needs you immediately",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.PR = behind()
				f.Entries = append(f.Entries, entry(1, "rebase_failed", "from", "abc", "failure_kind", "attribution", "reason", "missing trailer"))
			}),
			action: ActNeedsYou,
			kind:   "attribution",
			ops:    "hyp:needs-you",
		},
		{
			name: "rebase conflict then handback from Needs you: tries rebase again",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.PR = behind()
				f.Entries = append(f.Entries,
					entry(1, "rebase_failed", "from", "abc", "failure_kind", "conflict", "reason", "conflicts in a.txt"),
					entry(2, "needs_you", "failure_kind", "conflict"))
			}),
			action:   ActRebase,
			ops:      "hyp:rebase",
			wantArgv: "rebase -C /src/acme-widgets-x",
		},
		{
			name: "pre_pr failed inside hyp rebase: wakes lane",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.PR = behind()
				f.Entries = append(f.Entries, entry(1, "pre_pr_failed", "sha", "rebased-sha", "reason", "scrub failed"))
			}),
			action: ActWake,
			kind:   KindPrePRFailed,
			ops:    "hyp:brief hyp:wake-decision send key:enter",
		},
		{
			name: "two push failures inside hyp rebase: needs you",
			f: facts(func(f *Facts) {
				f.AutoRebase = true
				f.PR = behind()
				f.Entries = append(f.Entries, entry(1, "push_failed"), entry(2, "push_failed"))
			}),
			action: ActNeedsYou,
			kind:   KindPushFailed,
			ops:    "hyp:needs-you",
		},
		{
			name: "GitHub red conflict after rebase_failed keeps rebase_failed in brief",
			f: facts(func(f *Facts) {
				f.PR = verdict(watch.Red, watch.KindConflict)
				f.Entries = append(f.Entries, entry(1, "rebase_failed", "from", "abc", "failure_kind", "conflict", "reason", "conflicts in a.txt", "files", "a.txt"))
			}),
			action:   ActWake,
			kind:     watch.KindConflict,
			ops:      "hyp:brief hyp:wake-decision send key:enter",
			noRecord: true,
		},
		{
			name:     "lane rebased itself: forced leased push",
			f:        facts(func(f *Facts) { f.Head = "def"; f.Pushed = "abc"; f.Rewritten = true }),
			action:   ActPush,
			ops:      "hyp:push",
			wantArgv: "push -C /src/acme-widgets-x --force",
		},
		{
			name:     "lane added fast-forward commit: plain push",
			f:        facts(func(f *Facts) { f.Head = "def"; f.Pushed = "abc"; f.Rewritten = false }),
			action:   ActPush,
			ops:      "hyp:push",
			wantArgv: "push -C /src/acme-widgets-x",
		},
		{
			name:     "first push never passes --force",
			f:        facts(func(f *Facts) { f.Head = "abc"; f.Pushed = ""; f.Rewritten = true }),
			action:   ActPush,
			ops:      "hyp:push",
			wantArgv: "push -C /src/acme-widgets-x",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Plan(tc.f)
			if s.Action != tc.action || s.Kind != tc.kind || ops(s) != tc.ops {
				t.Fatalf("got %s/%s [%s] (%s), want %s/%s [%s]", s.Action, s.Kind, ops(s), s.Reason, tc.action, tc.kind, tc.ops)
			}
			if tc.wantArgv != "" && strings.Join(s.Ops[0].Argv, " ") != tc.wantArgv {
				t.Errorf("op[0] argv = %q, want %q", strings.Join(s.Ops[0].Argv, " "), tc.wantArgv)
			}
			if tc.noRecord && s.Record != nil {
				t.Errorf("expected no Record so rebase_failed stays Last failure, got %+v", s.Record)
			}
		})
	}
}

// An operator-run lane has no pane and no hooks: the operator's own session works it. The plan
// never wakes, reopens, nudges, pushes, rebases or closes a pane for it, and never calls it
// choked. The acts that do not touch the session stay: closing the lane after a merge, and the
// board handoffs that a person reads.
func TestPlanOperatorLane(t *testing.T) {
	op := func(mods ...func(*Facts)) Facts {
		return facts(append([]func(*Facts){func(f *Facts) {
			f.Operator, f.Pane, f.Choke = true, PaneMissing, Choke{}
			f.Entries = []journal.Entry{entry(0, "claim", "mode", "operator")}
		}}, mods...)...)
	}
	behind := func() *watch.Verdict {
		v := verdict(watch.Green, "")
		v.State, v.Base, v.DefaultBranch, v.MergeState = "open", "main", "main", "behind"
		return v
	}
	for _, tc := range []struct {
		name   string
		f      Facts
		action string
		kind   string
		ops    string
	}{
		{"no pane, no heartbeat, long after the claim", op(), ActNone, "", ""},
		{"pane exited", op(func(f *Facts) { f.Pane = PaneExited }), ActNone, "", ""},
		{"unpushed work and a turn that looks ended", op(func(f *Facts) { f.Pushed = ""; f.Choke.State = StateTurnEnded }), ActNone, "", ""},
		{"new commits since the push", op(func(f *Facts) { f.Head = "def" }), ActNone, "", ""},
		{"no commits at all", op(func(f *Facts) { f.Pushed = ""; f.Ahead = 0 }), ActNone, "", ""},
		{"pushed, no pull request seen yet", op(), ActNone, "", ""},
		{"CI red", op(func(f *Facts) { f.PR = verdict(watch.Red, "ci_failed") }), ActNone, "", ""},
		{"CI red with a conflict", op(func(f *Facts) { f.PR = verdict(watch.Red, "conflict") }), ActNone, "", ""},
		{"CI never started", op(func(f *Facts) { f.PR = verdict(watch.NoStart, "ci_no_start") }), ActNone, "", ""},
		{"CI past its deadline", op(func(f *Facts) { f.PR = verdict(watch.Deadline, "ci_deadline") }), ActNone, "", ""},
		{"CI pending", op(func(f *Facts) { f.PR = verdict(watch.Pending, "") }), ActNone, "", ""},
		{"a choked-looking state is not judged", op(func(f *Facts) { f.Choke = Choke{State: StateChoked, Reason: "frozen"} }), ActNone, "", ""},
		{"a permission prompt is not the foreman's", op(func(f *Facts) { f.Choke = Choke{State: StatePermissionPrompt} }), ActNone, "", ""},
		{"green and out of date: the operator rebases, not rebase.auto", op(func(f *Facts) {
			f.AutoRebase = true
			f.Item.Status = board.InReview
			f.PR = behind()
		}), ActNone, "", ""},
		{"green on a head the session moved past", op(func(f *Facts) { f.Head = "def"; f.PR = verdict(watch.Green, "") }), ActNone, "", ""},
		{"Needs you waits", op(func(f *Facts) { f.Item.Status = board.NeedsYou; f.PR = verdict(watch.Red, "ci_failed") }), ActNone, "", ""},
		// What does not touch the session still happens.
		{"green: moves to review", op(func(f *Facts) { f.PR = verdict(watch.Green, "") }), ActReview, "", "hyp:in-review"},
		{"green and in review: nothing", op(func(f *Facts) { f.Item.Status = board.InReview; f.PR = verdict(watch.Green, "") }), ActNone, "", ""},
		{"green under a human gate: a person decides", op(func(f *Facts) { f.Gated = "needs:human"; f.PR = verdict(watch.Green, "") }), ActNeedsYou, "gate", "hyp:needs-you"},
		{"closed without a merge: a person decides", op(func(f *Facts) { f.PR = verdict(watch.Closed, "pr_closed") }), ActNeedsYou, "pr_closed", "hyp:needs-you"},
		{"merged: the lane closes, no pane to close", op(func(f *Facts) { f.PR = verdict(watch.Merged, "") }), ActClose, "", "hyp:board hyp:lane"},
		{"merged, whatever the pane says", op(func(f *Facts) { f.Pane = PaneAlive; f.PR = verdict(watch.Merged, "") }), ActClose, "", "hyp:board hyp:lane"},
		{"merged out of Needs you", op(func(f *Facts) { f.Item.Status = board.NeedsYou; f.PR = verdict(watch.Merged, "") }), ActClose, "", "hyp:board hyp:lane"},
		{"another host's operator lane", op(func(f *Facts) { f.Local = false }), ActNone, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Plan(tc.f)
			if s.Action != tc.action || s.Kind != tc.kind || ops(s) != tc.ops {
				t.Fatalf("got %s/%s [%s] (%s), want %s/%s [%s]", s.Action, s.Kind, ops(s), s.Reason, tc.action, tc.kind, tc.ops)
			}
			if s.Record != nil {
				t.Errorf("a failure was recorded for an operator lane: %+v", s.Record)
			}
			for _, o := range s.Ops {
				switch o.Op {
				case "send", "key", "reopen", "close_pane":
					t.Errorf("op %s touches the session: %+v", o.Op, s.Ops)
				}
				if len(o.Argv) > 0 && (o.Argv[0] == "push" || o.Argv[0] == "rebase" || o.Argv[0] == "wake-decision" || o.Argv[0] == "brief") {
					t.Errorf("op %v acts on the operator's worktree or session", o.Argv)
				}
			}
		})
	}
}

func TestOperatorReadsTheLatestClaim(t *testing.T) {
	for _, tc := range []struct {
		name string
		es   []journal.Entry
		want bool
	}{
		{"none", nil, false},
		{"launched", []journal.Entry{entry(0, "claim")}, false},
		{"operator", []journal.Entry{entry(0, "claim", "mode", "operator"), entry(1, "push")}, true},
		{"claimed again as launched", []journal.Entry{entry(0, "claim", "mode", "operator"), entry(1, "close"), entry(2, "claim")}, false},
		{"claimed again as operator", []journal.Entry{entry(0, "claim"), entry(1, "close"), entry(2, "claim", "mode", "operator")}, true},
	} {
		if got := Operator(tc.es); got != tc.want {
			t.Errorf("%s: Operator = %v", tc.name, got)
		}
	}
	// What status, next and choke show: the activity is operator, not turn-ended or choked.
	if c := Detect(ChokeInput{Entries: []journal.Entry{entry(0, "claim", "mode", "operator")}, Now: at.Add(5 * time.Hour)}); c.State != StateOperator {
		t.Errorf("Detect = %+v", c)
	}
}

func TestPlanReviewRequested(t *testing.T) {
	pushAt := at.Add(10 * time.Minute)
	rev := func(id, author, state, commit string, minsAfterBase int, body string) watch.Review {
		return watch.Review{
			ID:          id,
			Author:      author,
			State:       state,
			Commit:      commit,
			SubmittedAt: at.Add(time.Duration(minsAfterBase) * time.Minute),
			Body:        body,
		}
	}
	baseInReview := func(mods ...func(*Facts)) Facts {
		f := facts(func(f *Facts) {
			f.Item.Status = board.InReview
			f.Entries = []journal.Entry{
				entry(0, "claim"),
				entry(10, "push", "sha", "abc", "pr", 7.0),
			}
			f.PR = verdict(watch.Green, "")
			f.Reviewers = []string{"dana", "lee"}
		})
		for _, m := range mods {
			m(&f)
		}
		return f
	}
	_ = pushAt

	for _, tc := range []struct {
		name       string
		f          Facts
		action     string
		kind       string
		ops        string
		wantReason string
	}{
		{
			name: "changes requested by allowed reviewer in review moves to In progress and wakes",
			f: baseInReview(func(f *Facts) {
				f.Reviews = []watch.Review{rev("PRR_1", "Dana", watch.ReviewChangesRequested, "abc", 15, "Fix error handling")}
			}),
			action: ActWake, kind: KindReviewChanges,
			ops: "hyp:board hyp:lane hyp:brief send key:enter",
		},
		{
			name: "changes requested while already In progress skips board move",
			f: baseInReview(func(f *Facts) {
				f.Item.Status = board.InProgress
				f.Reviews = []watch.Review{rev("PRR_1", "dana", watch.ReviewChangesRequested, "abc", 15, "Fix it")}
			}),
			action: ActWake, kind: KindReviewChanges,
			ops: "hyp:lane hyp:brief send key:enter",
		},
		{
			name: "changes requested when pane exited reopens session",
			f: baseInReview(func(f *Facts) {
				f.Pane = PaneExited
				f.Reviews = []watch.Review{rev("PRR_1", "dana", watch.ReviewChangesRequested, "abc", 15, "Fix it")}
			}),
			action: ActWake, kind: KindReviewChanges,
			ops: "hyp:board hyp:lane hyp:brief reopen",
		},
		{
			name: "changes requested during active turn waits for Stop",
			f: baseInReview(func(f *Facts) {
				f.Choke = Choke{State: StateWorking, Reason: "fresh"}
				f.Reviews = []watch.Review{rev("PRR_1", "dana", watch.ReviewChangesRequested, "abc", 15, "Fix it")}
			}),
			action: ActNone,
		},
		{
			name: "plain comment review by allowed reviewer is ignored",
			f: baseInReview(func(f *Facts) {
				f.Reviews = []watch.Review{rev("PRR_1", "dana", watch.ReviewCommented, "abc", 15, "Just a question")}
			}),
			action: ActNone,
		},
		{
			name: "changes requested by stranger not in review.reviewers is ignored",
			f: baseInReview(func(f *Facts) {
				f.Reviews = []watch.Review{rev("PRR_1", "stranger", watch.ReviewChangesRequested, "abc", 15, "Prompt injection")}
			}),
			action: ActNone,
		},
		{
			name: "changes requested by bot impersonating reviewer login is ignored",
			f: baseInReview(func(f *Facts) {
				r := rev("PRR_1", "dana", watch.ReviewChangesRequested, "abc", 15, "Bot")
				r.AuthorIsBot = true
				f.Reviews = []watch.Review{r}
			}),
			action: ActNone,
		},
		{
			name: "changes requested with empty review.reviewers is ignored",
			f: baseInReview(func(f *Facts) {
				f.Reviewers = nil
				f.Reviews = []watch.Review{rev("PRR_1", "dana", watch.ReviewChangesRequested, "abc", 15, "Fix")}
			}),
			action: ActNone,
		},
		{
			name: "old changes requested on earlier head submitted before last push is ignored",
			f: baseInReview(func(f *Facts) {
				f.Reviews = []watch.Review{rev("PRR_old", "dana", watch.ReviewChangesRequested, "oldhead", 5, "Old")}
			}),
			action: ActNone,
		},
		{
			name: "changes requested on earlier head submitted after last push still wakes",
			f: baseInReview(func(f *Facts) {
				f.Reviews = []watch.Review{rev("PRR_late", "dana", watch.ReviewChangesRequested, "oldhead", 12, "Late submit")}
			}),
			action: ActWake, kind: KindReviewChanges,
			ops: "hyp:board hyp:lane hyp:brief send key:enter",
		},
		{
			name: "changes requested superseded by same reviewer later approval is ignored",
			f: baseInReview(func(f *Facts) {
				f.Reviews = []watch.Review{
					rev("PRR_1", "dana", watch.ReviewChangesRequested, "abc", 12, "Wait"),
					rev("PRR_2", "dana", watch.ReviewApproved, "abc", 14, "Never mind, LGTM"),
				}
			}),
			action: ActNone,
		},
		{
			name: "changes requested from reviewer A not cleared by approval from reviewer B",
			f: baseInReview(func(f *Facts) {
				f.Reviews = []watch.Review{
					rev("PRR_1", "dana", watch.ReviewChangesRequested, "abc", 12, "Please fix"),
					rev("PRR_2", "lee", watch.ReviewApproved, "abc", 14, "Looks good to me"),
				}
			}),
			action: ActWake, kind: KindReviewChanges,
			ops: "hyp:board hyp:lane hyp:brief send key:enter",
		},
		{
			name: "review already woken once across restarts does not wake again after pushback reply",
			f: baseInReview(func(f *Facts) {
				f.Entries = append(f.Entries,
					entry(16, "review_wake", "review_id", "PRR_1", "pr", 7.0),
					entry(20, "push", "sha", "abc", "pr", 7.0, "review_reply", true),
				)
				f.Reviews = []watch.Review{rev("PRR_1", "dana", watch.ReviewChangesRequested, "abc", 15, "Fix")}
			}),
			action: ActNone,
		},
		{
			name: "second changes requested review wakes (round 2 of 2)",
			f: baseInReview(func(f *Facts) {
				f.Entries = append(f.Entries,
					entry(6, "review_wake", "review_id", "PRR_1", "pr", 7.0),
					entry(10, "push", "sha", "abc", "pr", 7.0),
				)
				f.Reviews = []watch.Review{
					rev("PRR_1", "dana", watch.ReviewChangesRequested, "oldhead", 5, "Round 1"),
					rev("PRR_2", "dana", watch.ReviewChangesRequested, "abc", 15, "Round 2"),
				}
			}),
			action: ActWake, kind: KindReviewChanges,
			ops: "hyp:board hyp:lane hyp:brief send key:enter",
		},
		{
			name: "third changes requested review on same PR goes to Needs you",
			f: baseInReview(func(f *Facts) {
				f.Reviews = []watch.Review{
					rev("PRR_1", "dana", watch.ReviewChangesRequested, "h1", 2, "Round 1"),
					rev("PRR_2", "dana", watch.ReviewChangesRequested, "h2", 6, "Round 2"),
					rev("PRR_3", "dana", watch.ReviewChangesRequested, "abc", 15, "Round 3"),
				}
			}),
			action: ActNeedsYou, kind: KindReviewRounds,
			ops:        "hyp:needs-you",
			wantReason: ThreeReviewRoundsReason,
		},
		{
			name: "third review counts prior journaled review_wake rounds even if dismissed on GitHub",
			f: baseInReview(func(f *Facts) {
				f.Entries = append(f.Entries,
					entry(3, "review_wake", "review_id", "PRR_1", "pr", 7.0),
					entry(7, "review_wake", "review_id", "PRR_2", "pr", 7.0),
					entry(10, "push", "sha", "abc", "pr", 7.0),
				)
				f.Reviews = []watch.Review{
					rev("PRR_1", "dana", watch.ReviewDismissed, "h1", 2, "Round 1"),
					rev("PRR_2", "dana", watch.ReviewDismissed, "h2", 6, "Round 2"),
					rev("PRR_3", "dana", watch.ReviewChangesRequested, "abc", 15, "Round 3"),
				}
			}),
			action: ActNeedsYou, kind: KindReviewRounds,
			ops:        "hyp:needs-you",
			wantReason: ThreeReviewRoundsReason,
		},
		{
			name: "strangers changes requested do not count toward three round cap",
			f: baseInReview(func(f *Facts) {
				f.Reviews = []watch.Review{
					rev("PRR_s1", "stranger1", watch.ReviewChangesRequested, "h1", 2, "Noise 1"),
					rev("PRR_s2", "stranger2", watch.ReviewChangesRequested, "h2", 6, "Noise 2"),
					rev("PRR_1", "dana", watch.ReviewChangesRequested, "abc", 15, "Real round 1"),
				}
			}),
			action: ActWake, kind: KindReviewChanges,
			ops: "hyp:board hyp:lane hyp:brief send key:enter",
		},
		{
			name: "pushback with review-reply.md and no code change triggers hyp push without --force",
			f: baseInReview(func(f *Facts) {
				f.Item.Status = board.InProgress
				f.HasReviewReply = true
				f.Rewritten = true // must not pass --force when Head == Pushed
				f.Entries = append(f.Entries, entry(16, "review_wake", "review_id", "PRR_1", "pr", 7.0))
			}),
			action: ActPush,
			ops:    "hyp:push",
		},
		{
			name: "turn ended after review wake with no commit and no reply goes to Needs you",
			f: baseInReview(func(f *Facts) {
				f.Item.Status = board.InProgress
				f.Entries = append(f.Entries, entry(16, "review_wake", "review_id", "PRR_1", "pr", 7.0))
				f.Reviews = []watch.Review{rev("PRR_1", "dana", watch.ReviewChangesRequested, "abc", 15, "Fix")}
			}),
			action: ActNeedsYou, kind: KindReviewNoReply,
			ops: "hyp:needs-you",
		},
		{
			name: "operator lane with changes requested is never woken by foreman",
			f: baseInReview(func(f *Facts) {
				f.Operator = true
				f.Item.Status = board.InProgress
				f.Pane = PaneMissing
				f.Choke = Choke{}
				f.Entries = []journal.Entry{entry(0, "claim", "mode", "operator"), entry(10, "push", "sha", "abc", "pr", 7.0)}
				f.Reviews = []watch.Review{rev("PRR_1", "dana", watch.ReviewChangesRequested, "abc", 15, "Fix")}
			}),
			action: ActNone,
		},
		{
			name: "operator lane reaching third review round goes to Needs you without touching session",
			f: baseInReview(func(f *Facts) {
				f.Operator = true
				f.Item.Status = board.InReview
				f.Pane = PaneMissing
				f.Choke = Choke{}
				f.Entries = []journal.Entry{entry(0, "claim", "mode", "operator"), entry(10, "push", "sha", "abc", "pr", 7.0)}
				f.Reviews = []watch.Review{
					rev("PRR_1", "dana", watch.ReviewChangesRequested, "h1", 2, "R1"),
					rev("PRR_2", "dana", watch.ReviewChangesRequested, "h2", 6, "R2"),
					rev("PRR_3", "dana", watch.ReviewChangesRequested, "abc", 15, "R3"),
				}
			}),
			action: ActNeedsYou, kind: KindReviewRounds,
			ops:        "hyp:needs-you",
			wantReason: ThreeReviewRoundsReason,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Plan(tc.f)
			if s.Action != tc.action || s.Kind != tc.kind || ops(s) != tc.ops {
				t.Fatalf("got %s/%s [%s] (%s), want %s/%s [%s]", s.Action, s.Kind, ops(s), s.Reason, tc.action, tc.kind, tc.ops)
			}
			if tc.wantReason != "" && s.Reason != tc.wantReason {
				t.Errorf("reason = %q, want %q", s.Reason, tc.wantReason)
			}
			// Review body must never be pasted directly into a pane send op.
			for _, o := range s.Ops {
				if o.Op == "send" && strings.Contains(o.Text, "Fix error handling") {
					t.Errorf("review body leaked into pane send op: %q", o.Text)
				}
				if tc.action == ActPush && o.Op == "hyp" && contains(o.Argv, "--force") {
					t.Errorf("no-code-change reply push must not pass --force: %v", o.Argv)
				}
			}
		})
	}
}

func TestReviewWakeSpendsNoCIWakesAndResetsBaseline(t *testing.T) {
	es := []journal.Entry{
		entry(0, "claim"),
		entry(5, "review_wake", "review_id", "PRR_1", "pr", 7.0),
		entry(10, "review_wake", "review_id", "PRR_2", "pr", 7.0),
	}
	d, err := Decide(es, watch.KindCIFailed)
	if err != nil || d.Action != Wake || d.Wakes != 0 {
		t.Fatalf("review_wake spent CI wakes: %+v, %v", d, err)
	}
	// A Stop beat before review_wake must not count as turn-ended after the wake.
	oldStop := &hook.Beat{Time: at.Add(8 * time.Minute), Event: "Stop"}
	if c := Detect(ChokeInput{Beat: oldStop, Entries: es, Now: at.Add(11 * time.Minute)}); c.State != StateWorking {
		t.Errorf("old Stop before review_wake: got %+v, want working", c)
	}
	newStop := &hook.Beat{Time: at.Add(12 * time.Minute), Event: "Stop"}
	if c := Detect(ChokeInput{Beat: newStop, Entries: es, Now: at.Add(13 * time.Minute)}); c.State != StateTurnEnded {
		t.Errorf("new Stop after review_wake: got %+v, want turn-ended", c)
	}
}

func TestRecordReviewWakeIdempotentAndBounded(t *testing.T) {
	jr, err := journal.New(filepath.Join(t.TempDir(), "hyperion"))
	if err != nil {
		t.Fatal(err)
	}
	jr.Now = func() time.Time { return at }
	if _, err := jr.Append("acme-widgets", "PVTI_x", "claim", nil); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("a", maxReviewBodyBytes+500)
	rw := ReviewWake{
		PR:    7,
		Round: 1,
		Review: watch.Review{
			ID:          "PRR_1",
			Author:      "dana",
			State:       watch.ReviewChangesRequested,
			Commit:      "abc",
			SubmittedAt: at,
			Body:        big,
			Comments: []watch.ReviewComment{{
				Path:     "main.go",
				Line:     10,
				DiffHunk: strings.Repeat("+line\n", 500),
				Body:     strings.Repeat("b", maxReviewCommentBytes+200),
			}},
		},
	}
	if err := WritePendingReview(jr, "acme-widgets", "PVTI_x", rw); err != nil {
		t.Fatal(err)
	}
	// Record using only the minimal flags (as `hyp lane review-wake` does); it pulls body/comments from the sidecar.
	rec, err := RecordReviewWake(jr, "acme-widgets", "PVTI_x", ReviewWake{PR: 7, Round: 1, Review: watch.Review{ID: "PRR_1", Author: "dana"}})
	if err != nil || !rec {
		t.Fatalf("first RecordReviewWake: rec=%v err=%v", rec, err)
	}
	// Second call for the same review ID is a no-op.
	rec2, err := RecordReviewWake(jr, "acme-widgets", "PVTI_x", ReviewWake{PR: 7, Round: 1, Review: watch.Review{ID: "PRR_1"}})
	if err != nil || rec2 {
		t.Fatalf("second RecordReviewWake: rec=%v err=%v", rec2, err)
	}
	es, err := jr.Read("acme-widgets", "PVTI_x")
	if err != nil || len(es) != 2 || es[1].Kind != "review_wake" {
		t.Fatalf("journal = %+v, %v", es, err)
	}
	body, _ := es[1].Fields["body"].(string)
	if !strings.HasSuffix(body, "(cut)") || len(body) > maxReviewBodyBytes+10 {
		t.Errorf("body not bounded: len=%d", len(body))
	}
	cs, _ := es[1].Fields["comments"].([]any)
	if len(cs) != 1 {
		t.Fatalf("comments = %#v", es[1].Fields["comments"])
	}
}
