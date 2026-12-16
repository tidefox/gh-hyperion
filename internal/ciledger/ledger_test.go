package ciledger

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		spec string
		want time.Time
	}{
		{"", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},
		{"7d", time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)},
		{"24h", time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)},
		{"2026-12-05", time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)},
		{"2026-12-10T06:30:00Z", time.Date(2026, 12, 10, 6, 30, 0, 0, time.UTC)},
	}
	for _, tc := range tests {
		got, err := ParseSince(tc.spec, now)
		if err != nil {
			t.Errorf("ParseSince(%q): unexpected error: %v", tc.spec, err)
			continue
		}
		if !got.Equal(tc.want) {
			t.Errorf("ParseSince(%q) = %s, want %s", tc.spec, got, tc.want)
		}
	}

	for _, bad := range []string{"0d", "-5d", "-2h", "0s", "2026-12-20", "2026-12-17T00:00:00Z", "yesterday"} {
		if _, err := ParseSince(bad, now); err == nil {
			t.Errorf("ParseSince(%q): expected error, got nil", bad)
		}
	}
}

func TestParseGroup(t *testing.T) {
	got, err := ParseGroup("")
	if err != nil || len(got) != 5 {
		t.Fatalf("ParseGroup(\"\") = %v, %v; want 5 default dims", got, err)
	}
	got, err = ParseGroup(" Workflow , PR , Attempt ")
	if err != nil {
		t.Fatalf("ParseGroup mixed case: %v", err)
	}
	want := []Dim{DimWorkflow, DimPR, DimAttempt}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("got %v, want %v", got, want)
	}
	for _, bad := range []string{"bogus", "workflow,", "workflow,workflow", ",job"} {
		if _, err := ParseGroup(bad); err == nil {
			t.Errorf("ParseGroup(%q): expected error, got nil", bad)
		}
	}
}

func TestBuildReconcilesPerRunTotalsAndDeduplicatesAttempts(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	run1 := RunDetail{
		Run: Run{
			ID: 101, Name: "ci", Event: "pull_request", Status: "completed", Conclusion: "success",
			RunAttempt: 2, PullRequests: []PRRef{{Number: 42}, {Number: 12}},
			CreatedAt: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
		},
		Jobs: []Job{
			{ID: 1, RunID: 101, RunAttempt: 1, Name: "lint", Status: "completed", Conclusion: "success"},
			{ID: 2, RunID: 101, RunAttempt: 1, Name: "test", Status: "completed", Conclusion: "failure"},
			// Duplicate job ID as might happen across overlapping pages or carried-over jobs:
			{ID: 2, RunID: 101, RunAttempt: 1, Name: "test", Status: "completed", Conclusion: "failure"},
			{ID: 3, RunID: 101, RunAttempt: 1, Name: "docs", Status: "completed", Conclusion: "skipped"},
			// Rerun attempt 2 fails again: must count once (not double-counted for rerun+fail).
			{ID: 4, RunID: 101, RunAttempt: 2, Name: "test", Status: "completed", Conclusion: "failure"},
		},
		Timing: Timing{
			Billable: map[string]BillableOS{
				"UBUNTU": {
					TotalMS: 360000,
					Jobs:    4,
					JobRuns: []JobTiming{
						{JobID: 1, DurationMS: 60000},
						{JobID: 2, DurationMS: 180000},
						{JobID: 3, DurationMS: 0},
						{JobID: 4, DurationMS: 120000},
					},
				},
			},
		},
	}

	// Run 102 is before since and must be excluded.
	oldRun := RunDetail{
		Run: Run{
			ID: 102, Name: "ci", Event: "push", Status: "completed", Conclusion: "success",
			RunAttempt: 1, CreatedAt: time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC),
		},
		Timing: Timing{Billable: map[string]BillableOS{"UBUNTU": {TotalMS: 600000}}},
	}

	// Duplicate run1 in input: must be counted once.
	details := []RunDetail{run1, run1, oldRun}

	for _, spec := range []string{"", "workflow", "job", "event", "pr", "attempt", "workflow,job", "event,attempt"} {
		dims, err := ParseGroup(spec)
		if err != nil {
			t.Fatal(err)
		}
		l := Build("acme/widgets", details, dims, since, now)
		if l.Totals.Runs != 1 {
			t.Fatalf("group %q: runs=%d, want 1", spec, l.Totals.Runs)
		}
		if l.Totals.BilledMS != 360000 {
			t.Fatalf("group %q: total billed_ms=%d, want 360000", spec, l.Totals.BilledMS)
		}
		if l.Totals.FlakeMS != 300000 {
			t.Fatalf("group %q: total flake_ms=%d, want 300000", spec, l.Totals.FlakeMS)
		}
		if l.Totals.SkippedJobs != 1 {
			t.Fatalf("group %q: skipped=%d, want 1", spec, l.Totals.SkippedJobs)
		}
		if l.Totals.Jobs != 4 {
			t.Fatalf("group %q: jobs=%d, want 4", spec, l.Totals.Jobs)
		}
		if l.Totals.Reruns != 1 || l.Totals.FailedAttempts != 2 {
			t.Fatalf("group %q: reruns=%d failed=%d, want 1/2", spec, l.Totals.Reruns, l.Totals.FailedAttempts)
		}

		var sumBilled, sumFlake int64
		var sumSkipped, sumJobs int
		for _, r := range l.Rows {
			sumBilled += r.BilledMS
			sumFlake += r.FlakeMS
			sumSkipped += r.SkippedJobs
			sumJobs += r.Jobs
			if r.FlakeMS > r.BilledMS {
				t.Errorf("group %q row %+v: flake_ms > billed_ms", spec, r)
			}
		}
		if sumBilled != l.Totals.BilledMS || sumFlake != l.Totals.FlakeMS || sumSkipped != l.Totals.SkippedJobs || sumJobs != l.Totals.Jobs {
			t.Fatalf("group %q: row sums (%d, %d, %d, %d) != totals (%d, %d, %d, %d)",
				spec, sumBilled, sumFlake, sumSkipped, sumJobs,
				l.Totals.BilledMS, l.Totals.FlakeMS, l.Totals.SkippedJobs, l.Totals.Jobs)
		}
	}

	// Verify lowest PR number is chosen deterministically without duplicating billed time.
	lPR := Build("acme/widgets", details, []Dim{DimPR}, since, now)
	if len(lPR.Rows) != 1 || lPR.Rows[0].PR == nil || *lPR.Rows[0].PR != 12 {
		t.Fatalf("pr grouping: %+v, want single row for PR #12", lPR.Rows)
	}
}

func TestBuildReconcilesTimingWithoutJobRunsAndRemainder(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	t0 := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	// Run 1: timing has total_ms only (no job_runs); should allocate proportionally to non-skipped jobs.
	d1 := RunDetail{
		Run: Run{ID: 1, Name: "ci", Event: "push", Status: "completed", Conclusion: "success", RunAttempt: 1, CreatedAt: t0},
		Jobs: []Job{
			{ID: 11, RunAttempt: 1, Name: "fast", Status: "completed", Conclusion: "success", StartedAt: t0, CompletedAt: t0.Add(1 * time.Minute), Labels: []string{"ubuntu-latest"}},
			{ID: 12, RunAttempt: 1, Name: "slow", Status: "completed", Conclusion: "failure", StartedAt: t0, CompletedAt: t0.Add(3 * time.Minute), Labels: []string{"ubuntu-latest"}},
			{ID: 13, RunAttempt: 1, Name: "skip", Status: "completed", Conclusion: "skipped", Labels: []string{"ubuntu-latest"}},
		},
		Timing: Timing{Billable: map[string]BillableOS{"UBUNTU": {TotalMS: 240000}}},
	}

	// Run 2: timing has job_runs totaling 60000ms but total_ms is 120000ms (60000ms unattributed).
	d2 := RunDetail{
		Run: Run{ID: 2, Name: "ci", Event: "push", Status: "completed", Conclusion: "success", RunAttempt: 1, CreatedAt: t0},
		Jobs: []Job{
			{ID: 21, RunAttempt: 1, Name: "build", Status: "completed", Conclusion: "success"},
		},
		Timing: Timing{
			Billable: map[string]BillableOS{
				"UBUNTU": {
					TotalMS: 120000,
					JobRuns: []JobTiming{{JobID: 21, DurationMS: 60000}},
				},
			},
		},
	}

	// Run 3: workflow skipped with zero jobs.
	d3 := RunDetail{
		Run: Run{ID: 3, Name: "docs", Event: "pull_request", Status: "completed", Conclusion: "skipped", RunAttempt: 1, CreatedAt: t0},
	}

	l := Build("acme/widgets", []RunDetail{d1, d2, d3}, DefaultGroup, since, now)
	if l.Totals.BilledMS != 360000 {
		t.Fatalf("total billed_ms = %d, want 360000", l.Totals.BilledMS)
	}
	var sum int64
	byJob := map[string]Row{}
	for _, r := range l.Rows {
		sum += r.BilledMS
		byJob[r.Job] = r
	}
	if sum != 360000 {
		t.Fatalf("row sum = %d, want 360000", sum)
	}
	if byJob["fast"].BilledMS != 60000 || byJob["slow"].BilledMS != 180000 || byJob["slow"].FlakeMS != 180000 {
		t.Errorf("proportional split wrong: fast=%+v slow=%+v", byJob["fast"], byJob["slow"])
	}
	if byJob["skip"].BilledMS != 0 || byJob["skip"].SkippedJobs != 1 {
		t.Errorf("skipped job got billed: %+v", byJob["skip"])
	}
	if byJob["(unattributed)"].BilledMS != 60000 || byJob["(unattributed)"].Jobs != 0 {
		t.Errorf("unattributed remainder: %+v", byJob["(unattributed)"])
	}
	if byJob["(workflow)"].SkippedJobs != 1 {
		t.Errorf("skipped workflow with 0 jobs: %+v", byJob["(workflow)"])
	}
}

func TestProjectionModes(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)

	makeRun := func(id int64, at time.Time, ms int64) RunDetail {
		return RunDetail{
			Run:    Run{ID: id, Name: "ci", Event: "push", Status: "completed", Conclusion: "success", RunAttempt: 1, CreatedAt: at},
			Jobs:   []Job{{ID: id * 10, RunAttempt: 1, Name: "test", Status: "completed", Conclusion: "success"}},
			Timing: Timing{Billable: map[string]BillableOS{"UBUNTU": {TotalMS: ms, JobRuns: []JobTiming{{JobID: id * 10, DurationMS: ms}}}}},
		}
	}

	// 1. Default MTD (Dec 1 to Dec 16 = 15 days, 15 min -> 1 min/day -> 31 min in Dec).
	dDec := []RunDetail{makeRun(1, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), 15*60000)}
	l1 := Build("acme/widgets", dDec, DefaultGroup, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), now)
	if math.Abs(l1.Projection.ProjectedMinutes-31.0) > 1e-6 {
		t.Errorf("MTD projection = %v, want 31.0", l1.Projection.ProjectedMinutes)
	}
	if l1.Projection.MonthToDateMinutes == nil || math.Abs(*l1.Projection.MonthToDateMinutes-15.0) > 1e-6 {
		t.Errorf("MTD actual = %v, want 15.0", l1.Projection.MonthToDateMinutes)
	}

	// 2. Short window inside month (last 5 days, 10 min -> 2 min/day -> 62 min for 31-day month).
	l2 := Build("acme/widgets", dDec, DefaultGroup, now.Add(-5*24*time.Hour), now)
	// dDec run was on Dec 10, which is before Dec 11, so use Dec 13 run:
	dShort := []RunDetail{makeRun(2, time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC), 10*60000)}
	l2 = Build("acme/widgets", dShort, DefaultGroup, now.Add(-5*24*time.Hour), now)
	if l2.Projection.MonthToDateMinutes != nil {
		t.Errorf("short window should not set MonthToDateMinutes, got %v", *l2.Projection.MonthToDateMinutes)
	}
	if math.Abs(l2.Projection.ProjectedMinutes-62.0) > 1e-6 {
		t.Errorf("short window projection = %v, want 62.0", l2.Projection.ProjectedMinutes)
	}

	// 3. Cross-month window (30 days: Nov 16 to Dec 16; 40 min in Nov + 20 min in Dec = 60 min total -> 2 min/day;
	//    projection for Dec = 20 MTD + 2 * 16 remaining = 52 min).
	dCross := []RunDetail{
		makeRun(3, time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), 40*60000),
		makeRun(4, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), 20*60000),
	}
	l3 := Build("acme/widgets", dCross, DefaultGroup, now.Add(-30*24*time.Hour), now)
	if l3.Projection.MonthToDateMinutes == nil || math.Abs(*l3.Projection.MonthToDateMinutes-20.0) > 1e-6 {
		t.Errorf("cross-month MTD = %v, want 20.0", l3.Projection.MonthToDateMinutes)
	}
	if math.Abs(l3.Projection.ProjectedMinutes-52.0) > 1e-6 {
		t.Errorf("cross-month projection = %v, want 52.0", l3.Projection.ProjectedMinutes)
	}

	// 4. Empty ledger serializes rows as [] and has no NaN/Inf.
	empty := Build("acme/widgets", nil, DefaultGroup, now, now)
	b, err := json.Marshal(empty)
	if err != nil {
		t.Fatalf("json.Marshal empty ledger: %v", err)
	}
	if !strings.Contains(string(b), `"rows":[]`) {
		t.Errorf("empty rows JSON: %s", b)
	}
}

func TestFormatAndRESTFetcher(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	const secret = "tok_should_never_appear"
	var sawFilterAll bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("expected GET, got %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/repos/acme/widgets/actions/runs":
			if !strings.HasPrefix(r.URL.Query().Get("created"), ">=") {
				t.Errorf("missing created filter: %q", r.URL.RawQuery)
			}
			w.Write([]byte(`{"total_count":1,"workflow_runs":[{"id":55,"name":"ci","event":"pull_request","status":"completed","conclusion":"success","run_attempt":1,"pull_requests":[{"number":7}],"created_at":"2026-12-10T00:00:00Z"}]}`))
		case "/repos/acme/widgets/actions/runs/55/jobs":
			sawFilterAll = r.URL.Query().Get("filter") == "all"
			w.Write([]byte(`{"total_count":1,"jobs":[{"id":550,"run_id":55,"run_attempt":1,"name":"test","status":"completed","conclusion":"success"}]}`))
		case "/repos/acme/widgets/actions/runs/55/timing":
			w.Write([]byte(`{"billable":{"UBUNTU":{"total_ms":120000,"jobs":1,"job_runs":[{"job_id":550,"duration_ms":120000}]}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	f := NewRESTFetcher(srv.URL, secret, srv.Client())
	if strings.Contains(f.String(), secret) {
		t.Fatalf("String() leaked token: %s", f.String())
	}
	details, err := Fetch(context.Background(), f, "acme", "widgets", since)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !sawFilterAll {
		t.Error("expected filter=all on jobs request")
	}

	l := Build("acme/widgets", details, DefaultGroup, since, now)
	var buf bytes.Buffer
	if err := Format(&buf, l); err != nil {
		t.Fatalf("Format: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"CI ledger: acme/widgets", "WORKFLOW", "BILLED MIN", "FLAKE MIN", "SKIPPED", "#7", "2.0", "UBUNTU 2.0 min", "Projection (2026-12):"} {
		if !strings.Contains(out, want) {
			t.Errorf("formatted output missing %q:\n%s", want, out)
		}
	}
}

func TestRESTFetcherPaginationAndErrors(t *testing.T) {
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// Build 101 runs across 2 pages to exercise pagination.
	page1Runs := make([]Run, 100)
	for i := range page1Runs {
		page1Runs[i] = Run{ID: int64(i + 1), Name: "ci", Event: "push", CreatedAt: since.Add(time.Hour)}
	}
	page2Runs := []Run{{ID: 101, Name: "ci", Event: "push", CreatedAt: since.Add(2 * time.Hour)}}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/widgets/actions/runs":
			if r.URL.Query().Get("page") == "2" {
				json.NewEncoder(w).Encode(map[string]any{"total_count": 101, "workflow_runs": page2Runs})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"total_count": 101, "workflow_runs": page1Runs})
		default:
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"message":"Resource not accessible by integration"}`))
		}
	}))
	defer srv.Close()

	f := NewRESTFetcher(srv.URL, "tok", srv.Client())
	runs, err := f.ListRuns(context.Background(), "acme", "widgets", since)
	if err != nil {
		t.Fatalf("ListRuns pagination: %v", err)
	}
	if len(runs) != 101 {
		t.Fatalf("ListRuns returned %d runs, want 101", len(runs))
	}

	// Fetch should propagate worker error cleanly (403 on jobs).
	if _, err := Fetch(context.Background(), f, "acme", "widgets", since); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("Fetch error = %v, want 403", err)
	}
}
