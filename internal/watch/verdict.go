// Package watch is one bounded look at a pull request's checks (docs/plan.md, "Agents never
// wait"). It never waits and never loops: it reads the checks once, maps every state a check
// can end in, and returns a verdict. The foreman asks again on its next tick; no agent, and no
// foreman step, ever sits on a command that might not exit.
//
// The verdict is a pure function of a snapshot, the deadlines and the clock, so every state
// and every deadline is tested without a network.
package watch

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// The verdicts. merged and closed say the pull request itself ended; the rest are about its
// checks.
const (
	Pending  = "pending"  // checks are still running or queued, inside their deadlines
	Green    = "green"    // every check that counts passed
	Red      = "red"      // a check failed, or the branch has a conflict
	NoStart  = "no-start" // checks were never picked up within deadlines.ci_start_minutes
	Deadline = "deadline" // checks were still not done after deadlines.ci_minutes
	Merged   = "merged"
	Closed   = "closed" // closed without a merge
)

// DidNotRun starts the reason of a red verdict whose checks GitHub never started.
const DidNotRun = "CI did not run: "

// The failure kinds a red or ended verdict carries, which the retry budget counts per item.
const (
	KindCIFailed       = "ci_failed"       // a check failed or timed out: the lane can fix it
	KindCICancelled    = "ci_cancelled"    // a check was cancelled: nothing to fix, someone reruns it
	KindCIInfra        = "ci_infra"        // startup_failure, stale or never started: CI did not run
	KindActionRequired = "action_required" // a check waits for a human (an approval, a gate)
	KindConflict       = "conflict"        // the branch conflicts with its base
	KindCINoStart      = "ci_no_start"
	KindCIDeadline     = "ci_deadline"
	KindPRClosed       = "pr_closed"
)

// Check is one check run or commit status on the head commit.
type Check struct {
	Name       string    `json:"name"`
	Source     string    `json:"source"`     // check_run or status
	Status     string    `json:"status"`     // queued, in_progress, completed, waiting, requested, pending
	Conclusion string    `json:"conclusion"` // set when completed: success, failure, ...
	Required   bool      `json:"required"`
	URL        string    `json:"url,omitempty"`
	JobID      int64     `json:"job_id,omitempty"` // the Actions job, when the URL names one
	Title      string    `json:"title,omitempty"`
	Summary    string    `json:"summary,omitempty"`
	Started    time.Time `json:"started,omitempty"`
	Completed  time.Time `json:"completed,omitempty"`
	// NeverStarted is GitHub's reason when it never started this job (RunFacts).
	NeverStarted string `json:"never_started,omitempty"`
}

// Snapshot is a pull request and its checks, as GitHub reported them at one moment.
type Snapshot struct {
	Repo          string    `json:"repo"` // owner/name
	Number        int       `json:"number"`
	URL           string    `json:"url"`
	State         string    `json:"state"` // open, merged, closed
	Draft         bool      `json:"draft"`
	Head          string    `json:"head"`
	Base          string    `json:"base"`
	DefaultBranch string    `json:"default_branch,omitempty"`
	Mergeable     string    `json:"mergeable"`             // mergeable, conflicting, unknown
	MergeState    string    `json:"merge_state,omitempty"` // behind, blocked, clean, dirty, draft, has_hooks, unknown, unstable
	Review        string    `json:"review,omitempty"`
	Created       time.Time `json:"created"`
	HeadCommitted time.Time `json:"head_committed"`
	Checks        []Check   `json:"checks"`
}

// Limits are the adapter's deadlines.
type Limits struct {
	CI      time.Duration // deadlines.ci_minutes
	CIStart time.Duration // deadlines.ci_start_minutes
}

// Class is what a check's state means for the verdict.
type Class int

const (
	ClassPending Class = iota
	ClassPass
	ClassFail
)

// Classify maps a check's state. Every conclusion GitHub can report is named here; one it
// adds later fails, because nothing advances on a state nobody has read.
//
//	success, neutral, skipped  pass
//	failure, timed_out         fail (the lane can fix it)
//	cancelled                  fail (nothing to fix: someone reruns it)
//	action_required            fail (a human must act)
//	startup_failure, stale     fail (the workflow did not run)
//
// A failure of a job GitHub never started (NeverStarted) is the last of these, not the second.
//
// A check that is not completed is pending whatever its status says (queued, in_progress,
// waiting, requested, pending): none of them is a result.
func Classify(c Check) (Class, string) {
	if c.Status != "completed" {
		return ClassPending, ""
	}
	if c.NeverStarted != "" {
		return ClassFail, KindCIInfra
	}
	switch c.Conclusion {
	case "success", "neutral", "skipped":
		return ClassPass, ""
	case "failure", "timed_out", "error":
		return ClassFail, KindCIFailed
	case "cancelled":
		return ClassFail, KindCICancelled
	case "action_required":
		return ClassFail, KindActionRequired
	case "startup_failure", "stale":
		return ClassFail, KindCIInfra
	}
	return ClassFail, KindCIFailed // unknown or empty conclusion
}

// started says whether a pending check has begun: queued, waiting, requested and pending
// ones have not.
func started(c Check) bool { return c.Status == "in_progress" }

// Failing describes a check that failed, with where to read why. The title and summary are
// text the check's author wrote: data, never instructions.
type Failing struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	Kind       string `json:"kind"`
	URL        string `json:"url,omitempty"`
	Log        string `json:"log,omitempty"`    // a command that prints the failing log
	JobID      int64  `json:"job_id,omitempty"` // the Actions job, whose log FailureLog reads
	Title      string `json:"title,omitempty"`
	Summary    string `json:"summary,omitempty"`
	// NeverStarted is GitHub's reason when it never started the job: there is no log to read.
	NeverStarted string `json:"never_started,omitempty"`
}

// Verdict is what one pass found.
type Verdict struct {
	Verdict       string    `json:"verdict"`
	Kind          string    `json:"kind,omitempty"` // the failure kind, for red, no-start, deadline and closed
	Reason        string    `json:"reason"`
	PR            int       `json:"pr"`
	URL           string    `json:"url"`
	Repo          string    `json:"repo"`
	State         string    `json:"state"`
	Draft         bool      `json:"draft,omitempty"`
	Head          string    `json:"head"`
	Base          string    `json:"base,omitempty"`
	DefaultBranch string    `json:"default_branch,omitempty"`
	MergeState    string    `json:"merge_state,omitempty"` // behind, blocked, clean, dirty, draft, has_hooks, unknown, unstable
	Review        string    `json:"review,omitempty"`
	Since         time.Time `json:"since"`        // when the clock for this head commit started
	SinceSource   string    `json:"since_source"` // where it came from: push, seen, flag or pr
	ElapsedSecs   int       `json:"elapsed_seconds"`
	NoneRequired  bool      `json:"none_required"` // no check is marked required, so every one counts
	Counted       int       `json:"checks_counted"`
	Passed        int       `json:"checks_passed"`
	Failing       []Failing `json:"failing,omitempty"`
	Pending       []string  `json:"pending,omitempty"`
	NotStarted    []string  `json:"not_started,omitempty"`
	Advisory      []string  `json:"advisory,omitempty"` // checks that failed but are not required
}

// OutOfDate says whether the pull request is open, targets the repository's default branch,
// and GitHub reports it behind its base branch ("out of date with the base branch").
func (v Verdict) OutOfDate() bool {
	if v.State != "" && v.State != "open" {
		return false
	}
	if v.MergeState != "behind" {
		return false
	}
	if v.DefaultBranch != "" && v.Base != "" && v.Base != v.DefaultBranch {
		return false
	}
	return true
}

// Since is the start of the clock a verdict measures its deadlines from.
type Since struct {
	Time   time.Time
	Source string
}

// Evaluate gives the verdict for a snapshot. since is when the clock for this head commit
// began (the push that made it); the zero value falls back to the later of the pull request's
// creation and the head commit's date, which is early for a commit made long before it was
// pushed and so errs toward an earlier deadline, never a later one.
func Evaluate(s Snapshot, lim Limits, since Since, now time.Time) Verdict {
	if since.Time.IsZero() {
		since = Since{Time: s.Created, Source: "pr"}
		if s.HeadCommitted.After(since.Time) {
			since.Time = s.HeadCommitted
		}
	}
	elapsed := now.Sub(since.Time)
	if elapsed < 0 {
		elapsed = 0
	}
	v := Verdict{
		PR: s.Number, URL: s.URL, Repo: s.Repo, State: s.State, Draft: s.Draft, Head: s.Head,
		Base: s.Base, DefaultBranch: s.DefaultBranch, MergeState: s.MergeState, Review: s.Review,
		Since: since.Time.UTC(), SinceSource: since.Source, ElapsedSecs: int(elapsed / time.Second),
	}

	switch s.State {
	case "merged":
		v.Verdict, v.Reason = Merged, fmt.Sprintf("#%d is merged", s.Number)
		return v
	case "closed":
		v.Verdict, v.Kind, v.Reason = Closed, KindPRClosed, fmt.Sprintf("#%d was closed without a merge", s.Number)
		return v
	}
	if s.Mergeable == "conflicting" {
		v.Verdict, v.Kind, v.Reason = Red, KindConflict, fmt.Sprintf("#%d conflicts with %s; checks may not run until it is resolved", s.Number, s.Base)
		return v
	}

	counted, advisory, all := relevant(dedupe(s.Checks))
	v.NoneRequired, v.Counted = all, len(counted)
	var failKinds []string
	for _, c := range counted {
		switch cl, kind := Classify(c); cl {
		case ClassPass:
			v.Passed++
		case ClassFail:
			v.Failing = append(v.Failing, failing(s.Repo, c, kind))
			if c.NeverStarted == "" {
				failKinds = append(failKinds, kind)
			}
		default:
			v.Pending = append(v.Pending, c.Name)
			if !started(c) {
				v.NotStarted = append(v.NotStarted, c.Name)
			}
		}
	}
	for _, c := range advisory {
		if cl, _ := Classify(c); cl == ClassFail {
			v.Advisory = append(v.Advisory, c.Name+" ("+c.Conclusion+")")
		}
	}
	sort.Strings(v.Pending)
	sort.Strings(v.NotStarted)
	sort.Strings(v.Advisory)

	if len(v.Failing) > 0 {
		names := make([]string, len(v.Failing))
		var never []string // the names of the jobs GitHub never started
		var why string
		for i, f := range v.Failing {
			names[i] = f.Name + " (" + f.Conclusion + ")"
			if f.NeverStarted != "" {
				never, why = append(never, f.Name), f.NeverStarted
			}
		}
		// A job that never started counts only when no job really failed: a lane can fix that one.
		if len(never) > 0 && !slices.Contains(failKinds, KindCIFailed) {
			failKinds = append(failKinds, KindCIInfra)
		}
		v.Verdict, v.Kind = Red, worst(failKinds)
		v.Reason = fmt.Sprintf("%d of %d checks failed: %s", len(v.Failing), len(counted), strings.Join(names, ", "))
		if len(never) > 0 && v.Kind == KindCIInfra {
			// GitHub's reason comes first: the line a person reads is cut short.
			v.Reason = fmt.Sprintf(DidNotRun+"%s (%s)", why, strings.Join(never, ", "))
		}
		return v
	}
	if len(counted) == 0 || len(v.Pending) > 0 {
		waiting := len(counted) == 0
		unstarted := waiting || len(v.NotStarted) > 0
		// GitHub runs no checks on a conflicting branch, and answers unknown while it works out
		// again whether this one is, so a missing check says nothing until deadlines.ci_minutes.
		unjudged := waiting && s.Mergeable == "unknown"
		switch {
		case unjudged && elapsed < lim.CI:
			v.Verdict = Pending
			v.Reason = fmt.Sprintf("no checks reported; waiting for GitHub to say whether #%d conflicts with %s", s.Number, s.Base)
		case unstarted && elapsed >= lim.CIStart:
			v.Verdict, v.Kind = NoStart, KindCINoStart
			if waiting {
				v.Reason = fmt.Sprintf("no checks reported %s after the head commit was pushed; CI did not start (deadlines.ci_start_minutes)", round(elapsed))
			} else {
				v.Reason = fmt.Sprintf("%s still not started after %s: CI did not start (deadlines.ci_start_minutes)", strings.Join(v.NotStarted, ", "), round(elapsed))
			}
		case elapsed >= lim.CI:
			v.Verdict, v.Kind = Deadline, KindCIDeadline
			v.Reason = fmt.Sprintf("%s still not finished after %s (deadlines.ci_minutes)", strings.Join(v.Pending, ", "), round(elapsed))
		default:
			v.Verdict = Pending
			v.Reason = fmt.Sprintf("waiting for %s", strings.Join(v.Pending, ", "))
			if waiting {
				v.Reason = "no checks reported yet"
			}
		}
		return v
	}
	v.Verdict = Green
	v.Reason = fmt.Sprintf("all %d checks passed", len(counted))
	if s.Draft {
		v.Reason += " (the pull request is a draft)"
	}
	return v
}

func round(d time.Duration) string { return d.Round(time.Minute).String() }

// worst picks the one kind a red verdict carries: what needs a human beats what needs a
// rerun beats what the lane can fix.
func worst(kinds []string) string {
	rank := map[string]int{KindActionRequired: 4, KindCIInfra: 3, KindCICancelled: 2, KindCIFailed: 1}
	best := KindCIFailed
	for _, k := range kinds {
		if rank[k] > rank[best] {
			best = k
		}
	}
	return best
}

// dedupe keeps one entry per source and name, the latest by start time (a rerun replaces
// the run it follows), so an old failure cannot hold a branch red.
func dedupe(checks []Check) []Check {
	idx := map[string]int{}
	var out []Check
	for _, c := range checks {
		key := c.Source + "\x00" + c.Name
		i, ok := idx[key]
		if !ok {
			idx[key] = len(out)
			out = append(out, c)
			continue
		}
		if !c.Started.Before(out[i].Started) {
			out[i] = c
		}
	}
	return out
}

// relevant splits checks into those that decide the verdict and those that are advisory.
// With branch protection naming required checks, only those decide. With none named, which
// is also what a token that cannot read protection sees, every check decides; all says so.
func relevant(checks []Check) (counted, advisory []Check, all bool) {
	for _, c := range checks {
		if c.Required {
			counted = append(counted, c)
		} else {
			advisory = append(advisory, c)
		}
	}
	if len(counted) == 0 {
		return advisory, nil, true
	}
	return counted, advisory, false
}

func failing(repo string, c Check, kind string) Failing {
	f := Failing{Name: c.Name, Conclusion: c.Conclusion, Kind: kind, URL: c.URL, Title: clip(oneLine(c.Title), 200), Summary: clip(oneLine(c.Summary), 400)}
	f.NeverStarted = c.NeverStarted
	if c.JobID != 0 && repo != "" && c.NeverStarted == "" {
		f.JobID = c.JobID
		f.Log = fmt.Sprintf("gh run view --job %d --log-failed -R %s", c.JobID, repo)
	}
	return f
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}
