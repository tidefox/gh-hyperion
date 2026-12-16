// Package ciledger builds a read-only breakdown of GitHub Actions billed CI minutes
// from the Actions REST API (workflow runs, jobs, and per-run timing).
//
// It reports billed minutes grouped by any combination of workflow, job, event,
// pull request, and attempt, separates minutes spent on reruns and failed attempts
// (flakes), counts jobs skipped by path filters or conditions, and projects spend
// to the end of the UTC billing month. Nothing is written to disk or GitHub.
package ciledger

import (
	"fmt"
	"strings"
	"time"
)

// Dim is one grouping dimension for the ledger.
type Dim string

const (
	DimWorkflow Dim = "workflow"
	DimJob      Dim = "job"
	DimEvent    Dim = "event"
	DimPR       Dim = "pr"
	DimAttempt  Dim = "attempt"
)

// DefaultGroup is the full five-way grouping when --group is omitted.
var DefaultGroup = []Dim{DimWorkflow, DimJob, DimEvent, DimPR, DimAttempt}

// ParseGroup parses a comma-separated list of grouping dimensions.
// An empty string returns DefaultGroup.
func ParseGroup(spec string) ([]Dim, error) {
	if strings.TrimSpace(spec) == "" {
		out := make([]Dim, len(DefaultGroup))
		copy(out, DefaultGroup)
		return out, nil
	}
	parts := strings.Split(spec, ",")
	seen := make(map[Dim]bool, len(parts))
	out := make([]Dim, 0, len(parts))
	for _, raw := range parts {
		d := Dim(strings.ToLower(strings.TrimSpace(raw)))
		switch d {
		case DimWorkflow, DimJob, DimEvent, DimPR, DimAttempt:
		case "":
			return nil, fmt.Errorf("empty dimension in --group %q (valid: workflow, job, event, pr, attempt)", spec)
		default:
			return nil, fmt.Errorf("unknown dimension %q in --group (valid: workflow, job, event, pr, attempt)", raw)
		}
		if seen[d] {
			return nil, fmt.Errorf("duplicate dimension %q in --group", d)
		}
		seen[d] = true
		out = append(out, d)
	}
	return out, nil
}

// Run is the part of a GitHub Actions workflow run needed for the ledger.
type Run struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	Path         string    `json:"path"`
	WorkflowID   int64     `json:"workflow_id"`
	Event        string    `json:"event"`
	Status       string    `json:"status"`
	Conclusion   string    `json:"conclusion"`
	RunAttempt   int       `json:"run_attempt"`
	PullRequests []PRRef   `json:"pull_requests"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// PRRef is one pull request reference attached to a workflow run.
type PRRef struct {
	Number int `json:"number"`
}

// Job is one execution of a job inside a workflow run (from /actions/runs/{id}/jobs?filter=all).
type Job struct {
	ID          int64     `json:"id"`
	RunID       int64     `json:"run_id"`
	RunAttempt  int       `json:"run_attempt"`
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
	Labels      []string  `json:"labels"`
}

// Timing is the response of GET /repos/{owner}/{repo}/actions/runs/{run_id}/timing.
type Timing struct {
	Billable      map[string]BillableOS `json:"billable"`
	RunDurationMS int64                 `json:"run_duration_ms"`
}

// BillableOS is the billable usage for one runner OS or tier within a workflow run.
type BillableOS struct {
	TotalMS int64       `json:"total_ms"`
	Jobs    int         `json:"jobs"`
	JobRuns []JobTiming `json:"job_runs"`
}

// JobTiming is the billable duration of one job execution inside a workflow run.
type JobTiming struct {
	JobID      int64 `json:"job_id"`
	DurationMS int64 `json:"duration_ms"`
}

// RunDetail bundles a workflow run with all of its jobs (across attempts) and its timing.
type RunDetail struct {
	Run    Run
	Jobs   []Job
	Timing Timing
}

// Ledger is the complete CI usage report for a repository and period.
type Ledger struct {
	Repo       string     `json:"repo"`
	Since      time.Time  `json:"since"`
	Until      time.Time  `json:"until"`
	GroupBy    []Dim      `json:"group_by"`
	Rows       []Row      `json:"rows"`
	Totals     Totals     `json:"totals"`
	Projection Projection `json:"projection"`
}

// Row is one grouped bucket of CI usage.
type Row struct {
	Workflow       string  `json:"workflow,omitempty"`
	Job            string  `json:"job,omitempty"`
	Event          string  `json:"event,omitempty"`
	PR             *int    `json:"pr,omitempty"`
	Attempt        *int    `json:"attempt,omitempty"`
	BilledMS       int64   `json:"billed_ms"`
	BilledMinutes  float64 `json:"billed_minutes"`
	FlakeMS        int64   `json:"flake_ms"`
	FlakeMinutes   float64 `json:"flake_minutes"`
	Reruns         int     `json:"reruns"`
	FailedAttempts int     `json:"failed_attempts"`
	SkippedJobs    int     `json:"skipped_jobs"`
	Jobs           int     `json:"jobs"`
}

// Totals summarizes the entire period; its billed and flake totals equal the sum of Rows
// and the sum of per-run billed times.
type Totals struct {
	Runs           int                `json:"runs"`
	Jobs           int                `json:"jobs"`
	BilledMS       int64              `json:"billed_ms"`
	BilledMinutes  float64            `json:"billed_minutes"`
	FlakeMS        int64              `json:"flake_ms"`
	FlakeMinutes   float64            `json:"flake_minutes"`
	FlakePct       float64            `json:"flake_pct"`
	Reruns         int                `json:"reruns"`
	FailedAttempts int                `json:"failed_attempts"`
	SkippedJobs    int                `json:"skipped_jobs"`
	ByOSMS         map[string]int64   `json:"by_os_ms,omitempty"`
	ByOSMinutes    map[string]float64 `json:"by_os_minutes,omitempty"`
}

// Projection extrapolates observed burn rate to the end of the UTC billing month.
type Projection struct {
	BillingMonth       string    `json:"billing_month"`
	MonthStart         time.Time `json:"month_start"`
	MonthEnd           time.Time `json:"month_end"`
	DaysInMonth        int       `json:"days_in_month"`
	PeriodDays         float64   `json:"period_days"`
	RemainingDays      float64   `json:"remaining_days"`
	DailyRateMinutes   float64   `json:"daily_rate_minutes"`
	MonthToDateMinutes *float64  `json:"month_to_date_minutes,omitempty"`
	ProjectedMinutes   float64   `json:"projected_minutes"`
}
