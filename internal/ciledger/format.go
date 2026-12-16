package ciledger

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
)

// Format writes a human-readable summary and aligned table of the CI ledger.
func Format(w io.Writer, l Ledger) error {
	fmt.Fprintf(w, "CI ledger: %s (%s to %s, %.1fd; %d runs)\n",
		l.Repo,
		l.Since.UTC().Format("2006-01-02"),
		l.Until.UTC().Format("2006-01-02"),
		l.Projection.PeriodDays,
		l.Totals.Runs,
	)

	if len(l.Rows) == 0 {
		fmt.Fprintln(w, "  (no workflow runs in period)")
	} else {
		fmt.Fprintln(w)
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		var headers []string
		for _, d := range l.GroupBy {
			headers = append(headers, dimHeader(d))
		}
		headers = append(headers, "BILLED MIN", "FLAKE MIN", "SKIPPED", "JOBS")
		fmt.Fprintln(tw, strings.Join(headers, "\t"))

		for _, r := range l.Rows {
			var cols []string
			for _, d := range l.GroupBy {
				cols = append(cols, dimCell(d, r))
			}
			cols = append(cols,
				fmt.Sprintf("%.1f", r.BilledMinutes),
				fmt.Sprintf("%.1f", r.FlakeMinutes),
				fmt.Sprintf("%d", r.SkippedJobs),
				fmt.Sprintf("%d", r.Jobs),
			)
			fmt.Fprintln(tw, strings.Join(cols, "\t"))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}

	fmt.Fprintln(w)
	fmt.Fprintf(w, "Total: %.1f billed min (%.1f min on reruns/failures, %.1f%%; %d skipped jobs; %d jobs across %d runs)\n",
		l.Totals.BilledMinutes,
		l.Totals.FlakeMinutes,
		l.Totals.FlakePct,
		l.Totals.SkippedJobs,
		l.Totals.Jobs,
		l.Totals.Runs,
	)

	if len(l.Totals.ByOSMinutes) > 0 {
		osNames := make([]string, 0, len(l.Totals.ByOSMinutes))
		for k := range l.Totals.ByOSMinutes {
			osNames = append(osNames, k)
		}
		sort.Strings(osNames)
		parts := make([]string, 0, len(osNames))
		for _, osName := range osNames {
			parts = append(parts, fmt.Sprintf("%s %.1f min", osName, l.Totals.ByOSMinutes[osName]))
		}
		fmt.Fprintf(w, "By runner: %s\n", strings.Join(parts, ", "))
	}

	p := l.Projection
	if p.MonthToDateMinutes != nil {
		fmt.Fprintf(w, "Projection (%s): %.1f min by month end (%.1f min MTD, %.1f min/day; %.1fd remaining)\n",
			p.BillingMonth, p.ProjectedMinutes, *p.MonthToDateMinutes, p.DailyRateMinutes, p.RemainingDays)
	} else {
		fmt.Fprintf(w, "Projection (%s): %.1f min for billing month at %.1f min/day (%.1fd remaining)\n",
			p.BillingMonth, p.ProjectedMinutes, p.DailyRateMinutes, p.RemainingDays)
	}
	return nil
}

func dimHeader(d Dim) string {
	switch d {
	case DimWorkflow:
		return "WORKFLOW"
	case DimJob:
		return "JOB"
	case DimEvent:
		return "EVENT"
	case DimPR:
		return "PR"
	case DimAttempt:
		return "ATTEMPT"
	default:
		return strings.ToUpper(string(d))
	}
}

func dimCell(d Dim, r Row) string {
	switch d {
	case DimWorkflow:
		return r.Workflow
	case DimJob:
		return r.Job
	case DimEvent:
		return r.Event
	case DimPR:
		if r.PR == nil || *r.PR == 0 {
			return "-"
		}
		return fmt.Sprintf("#%d", *r.PR)
	case DimAttempt:
		if r.Attempt == nil {
			return "-"
		}
		return fmt.Sprintf("%d", *r.Attempt)
	default:
		return ""
	}
}
