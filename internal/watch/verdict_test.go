package watch

import (
	"strings"
	"testing"
	"time"
)

var (
	t0     = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	limits = Limits{CI: 45 * time.Minute, CIStart: 10 * time.Minute}
)

func run(name, status, conclusion string) Check {
	return Check{Name: name, Source: "check_run", Status: status, Conclusion: conclusion, Required: true}
}

func snap(checks ...Check) Snapshot {
	return Snapshot{Repo: "acme/widgets", Number: 7, URL: "https://github.example/acme/widgets/pull/7", State: "open",
		Head: "abc123", Base: "main", Mergeable: "mergeable", Created: t0, Checks: checks}
}

func eval(s Snapshot, after time.Duration) Verdict {
	return Evaluate(s, limits, Since{Time: t0, Source: "push"}, t0.Add(after))
}

// Every conclusion GitHub can report is named, and each one decides.
func TestClassifyEveryTerminalState(t *testing.T) {
	for _, tc := range []struct {
		conclusion string
		class      Class
		kind       string
	}{
		{"success", ClassPass, ""},
		{"neutral", ClassPass, ""},
		{"skipped", ClassPass, ""},
		{"failure", ClassFail, KindCIFailed},
		{"timed_out", ClassFail, KindCIFailed},
		{"cancelled", ClassFail, KindCICancelled},
		{"action_required", ClassFail, KindActionRequired},
		{"startup_failure", ClassFail, KindCIInfra},
		{"stale", ClassFail, KindCIInfra},
		{"error", ClassFail, KindCIFailed},         // a legacy commit status
		{"something_new", ClassFail, KindCIFailed}, // unknown: nothing advances on it
		{"", ClassFail, KindCIFailed},              // completed with no conclusion
	} {
		class, kind := Classify(Check{Status: "completed", Conclusion: tc.conclusion})
		if class != tc.class || kind != tc.kind {
			t.Errorf("completed/%q: class %v kind %q, want %v %q", tc.conclusion, class, kind, tc.class, tc.kind)
		}
	}
	for _, status := range []string{"queued", "in_progress", "waiting", "requested", "pending", "something_new", ""} {
		// A conclusion on a check that is not completed is not a result.
		if class, _ := Classify(Check{Status: status, Conclusion: "success"}); class != ClassPending {
			t.Errorf("status %q is not pending", status)
		}
	}
}

func TestVerdicts(t *testing.T) {
	min := time.Minute
	for _, tc := range []struct {
		name     string
		s        Snapshot
		after    time.Duration
		want     string
		kind     string
		inReason string
	}{
		{"all green", snap(run("build", "completed", "success"), run("lint", "completed", "skipped")), 5 * min, Green, "", "all 2 checks passed"},
		{"running", snap(run("build", "in_progress", ""), run("lint", "completed", "success")), 20 * min, Pending, "", "build"},
		{"queued inside the start window", snap(run("build", "queued", "")), 9 * min, Pending, "", "build"},
		{"queued past the start window", snap(run("build", "queued", "")), 10 * min, NoStart, KindCINoStart, "build still not started"},
		{"waiting past the start window", snap(run("build", "waiting", "")), 11 * min, NoStart, KindCINoStart, "build"},
		{"no checks yet", snap(), 3 * min, Pending, "", "no checks reported yet"},
		{"no checks past the start window", snap(), 10 * min, NoStart, KindCINoStart, "no checks reported"},
		{"running past the deadline", snap(run("build", "in_progress", "")), 45 * min, Deadline, KindCIDeadline, "ci_minutes"},
		{"running just inside the deadline", snap(run("build", "in_progress", "")), 44 * min, Pending, "", ""},
		{"started and queued, queue past start", snap(run("a", "in_progress", ""), run("b", "queued", "")), 12 * min, NoStart, KindCINoStart, "b still not started"},
		{"failure", snap(run("build", "completed", "failure"), run("lint", "in_progress", "")), 2 * min, Red, KindCIFailed, "1 of 2 checks failed: build (failure)"},
		{"timed out", snap(run("build", "completed", "timed_out")), 50 * min, Red, KindCIFailed, "timed_out"},
		{"cancelled", snap(run("build", "completed", "cancelled")), 2 * min, Red, KindCICancelled, "cancelled"},
		{"action required", snap(run("deploy", "completed", "action_required")), 2 * min, Red, KindActionRequired, "action_required"},
		{"startup failure", snap(run("build", "completed", "startup_failure")), 2 * min, Red, KindCIInfra, "startup_failure"},
		{"stale", snap(run("build", "completed", "stale")), 2 * min, Red, KindCIInfra, "stale"},
		{"red beats the deadline", snap(run("a", "completed", "failure"), run("b", "in_progress", "")), 90 * min, Red, KindCIFailed, ""},
		{"worst kind wins", snap(run("a", "completed", "failure"), run("b", "completed", "action_required"), run("c", "completed", "cancelled")), min, Red, KindActionRequired, "3 of 3"},
		{"conflict, before any check", snap(run("build", "queued", "")), 30 * min, Red, KindConflict, "conflicts with main"},
	} {
		s := tc.s
		if tc.name == "conflict, before any check" {
			s.Mergeable = "conflicting"
		}
		v := eval(s, tc.after)
		if v.Verdict != tc.want || v.Kind != tc.kind || !strings.Contains(v.Reason, tc.inReason) {
			t.Errorf("%s: got %s/%q %q, want %s/%q containing %q", tc.name, v.Verdict, v.Kind, v.Reason, tc.want, tc.kind, tc.inReason)
		}
	}
}

func TestMergedAndClosed(t *testing.T) {
	s := snap(run("build", "completed", "failure"))
	s.State = "merged"
	if v := eval(s, time.Hour); v.Verdict != Merged || v.Kind != "" {
		t.Errorf("merged: %+v", v)
	}
	s.State = "closed"
	if v := eval(s, time.Hour); v.Verdict != Closed || v.Kind != KindPRClosed {
		t.Errorf("closed: %+v", v)
	}
}

// A rerun replaces the run it follows: an old failure cannot hold a branch red.
func TestRerunReplacesEarlierRun(t *testing.T) {
	old := run("build", "completed", "failure")
	old.Started = t0
	rerun := run("build", "completed", "success")
	rerun.Started = t0.Add(5 * time.Minute)
	for _, checks := range [][]Check{{old, rerun}, {rerun, old}} {
		if v := eval(snap(checks...), 10*time.Minute); v.Verdict != Green {
			t.Errorf("got %s %q, want green", v.Verdict, v.Reason)
		}
	}
	// A check run and a status with one name are two checks.
	st := Check{Name: "build", Source: "status", Status: "completed", Conclusion: "failure", Required: true}
	if v := eval(snap(rerun, st), time.Minute); v.Verdict != Red {
		t.Errorf("a failing status of the same name was lost: %s", v.Verdict)
	}
}

// Required checks decide when any is marked; with none marked, every check does.
func TestRequiredChecks(t *testing.T) {
	flaky := run("nightly", "completed", "failure")
	flaky.Required = false
	build := run("build", "completed", "success")
	v := eval(snap(build, flaky), time.Minute)
	if v.Verdict != Green || len(v.Advisory) != 1 || v.Advisory[0] != "nightly (failure)" || v.NoneRequired {
		t.Errorf("a failing check that is not required: %+v", v)
	}
	build.Required = false
	if v := eval(snap(build, flaky), time.Minute); v.Verdict != Red || !v.NoneRequired {
		t.Errorf("with none required every check counts: %+v", v)
	}
	// A pending check that is not required does not hold the verdict.
	slow := run("slow", "in_progress", "")
	slow.Required = false
	if v := eval(snap(run("build", "completed", "success"), slow), time.Minute); v.Verdict != Green {
		t.Errorf("an optional pending check held the verdict: %+v", v)
	}
}

// The clock is per head commit: a push after a red wake starts it again, so the earlier
// pull request age cannot make a fresh run late.
func TestClockStartsAtThePush(t *testing.T) {
	s := snap(run("build", "queued", ""))
	s.Created = t0.Add(-5 * time.Hour)
	pushed := t0.Add(-2 * time.Minute)
	v := Evaluate(s, limits, Since{Time: pushed, Source: "push"}, t0)
	if v.Verdict != Pending || v.SinceSource != "push" || v.ElapsedSecs != 120 {
		t.Errorf("a fresh push: %+v", v)
	}
	// With no record of the push, the fallback is the later of creation and head commit.
	v = Evaluate(s, limits, Since{}, t0)
	if v.SinceSource != "pr" || v.Verdict != NoStart {
		t.Errorf("fallback: %+v", v)
	}
	s.HeadCommitted = t0.Add(-time.Minute)
	if v = Evaluate(s, limits, Since{}, t0); v.Verdict != Pending {
		t.Errorf("fallback from the head commit's date: %+v", v)
	}
}

func TestFailingPointsToTheLog(t *testing.T) {
	c := run("build", "completed", "failure")
	c.URL, c.JobID = "https://github.example/acme/widgets/actions/runs/1/job/99", 99
	c.Title, c.Summary = "tests failed", "line one\nline two "+strings.Repeat("x", 600)
	v := eval(snap(c), time.Minute)
	f := v.Failing[0]
	if f.Log != "gh run view --job 99 --log-failed -R acme/widgets" || f.URL != c.URL || f.Title != "tests failed" {
		t.Errorf("%+v", f)
	}
	if strings.Contains(f.Summary, "\n") || len(f.Summary) > 410 {
		t.Errorf("summary is not one short line: %q", f.Summary)
	}
}

func TestVerdictOutOfDate(t *testing.T) {
	for _, tc := range []struct {
		name string
		v    Verdict
		want bool
	}{
		{"open behind default branch", Verdict{State: "open", Base: "main", DefaultBranch: "main", MergeState: "behind"}, true},
		{"open behind without default branch info", Verdict{State: "open", Base: "main", MergeState: "behind"}, true},
		{"clean is not behind", Verdict{State: "open", Base: "main", DefaultBranch: "main", MergeState: "clean"}, false},
		{"blocked is not behind", Verdict{State: "open", Base: "main", DefaultBranch: "main", MergeState: "blocked"}, false},
		{"closed is not behind", Verdict{State: "closed", Base: "main", DefaultBranch: "main", MergeState: "behind"}, false},
		{"merged is not behind", Verdict{State: "merged", Base: "main", DefaultBranch: "main", MergeState: "behind"}, false},
		{"non-default base branch", Verdict{State: "open", Base: "release/1", DefaultBranch: "main", MergeState: "behind"}, false},
	} {
		if got := tc.v.OutOfDate(); got != tc.want {
			t.Errorf("%s: OutOfDate() = %v, want %v", tc.name, got, tc.want)
		}
	}
}
