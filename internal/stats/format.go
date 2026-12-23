package stats

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
)

// Format writes a plain-text, terminal-friendly summary of the factory stats report
// (no ANSI colour codes).
func Format(w io.Writer, r Report) error {
	fmt.Fprintf(w, "Stats: %s (%s; %s to %s, %.1fd)\n",
		r.Project,
		r.Repo,
		r.Since.UTC().Format("2006-01-02"),
		r.Until.UTC().Format("2006-01-02"),
		r.PeriodDays,
	)

	// Merged changes & throughput per week of quota.
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Merged changes: %d total (%d factory, %d operator: %d lane, %d direct; %.1f/week)\n",
		r.Merged.Total,
		r.Merged.Factory,
		r.Merged.Operator,
		r.Merged.OperatorLane,
		r.Merged.OperatorDirect,
		r.Merged.PerCalendarWeek,
	)
	switch {
	case r.Merged.PerQuotaWeek != nil:
		extra := ""
		if r.Merged.FactoryPerQuotaWeek != nil {
			extra = fmt.Sprintf("; factory %.1f/factory-quota-week", *r.Merged.FactoryPerQuotaWeek)
		}
		if r.Merged.FactoryPerQuotaWeekUnknown != "" {
			extra = "; factory per factory-quota-week unknown: " + r.Merged.FactoryPerQuotaWeekUnknown
		}
		winNote := ""
		if r.Quota.WindowStart != nil && r.Quota.WindowStart.After(r.Since) {
			winNote = fmt.Sprintf(" since %s", r.Quota.WindowStart.UTC().Format("2006-01-02"))
		}
		fmt.Fprintf(w, "  Per week of quota: %.1f merged/quota-week (%d merged%s / %.1f%% weekly quota%s)\n",
			*r.Merged.PerQuotaWeek,
			r.Merged.InQuotaWindow,
			winNote,
			r.Quota.TotalUsed*100,
			extra,
		)
	case r.Quota.Unpaced:
		fmt.Fprintln(w, "  Per week of quota: n/a (no usage pools or snapshots configured)")
	case !r.Share.Quota.Available:
		fmt.Fprintln(w, "  Per week of quota: n/a (no active weekly quota reading)")
	default:
		fmt.Fprintln(w, "  Per week of quota: n/a (0.0% weekly quota used)")
	}

	// Operator's share against the factory's.
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Operator vs factory share:")
	if r.Share.Changes.Total > 0 {
		fmt.Fprintf(w, "  Merged changes: operator %d (%.1f%%) vs factory %d (%.1f%%)\n",
			r.Share.Changes.Operator, r.Share.Changes.OperatorPct,
			r.Share.Changes.Factory, r.Share.Changes.FactoryPct,
		)
	} else {
		fmt.Fprintln(w, "  Merged changes: none in period")
	}
	if r.Share.Quota.Available {
		target := ""
		if r.Share.Quota.TargetFactory != nil && r.Share.Quota.TargetOperator != nil {
			target = fmt.Sprintf(" [target: operator %.0f%%, factory %.0f%%]", *r.Share.Quota.TargetOperator, *r.Share.Quota.TargetFactory)
		}
		scope := ""
		if !r.Share.Quota.AccountWide {
			scope = " (lanes only; interactive sessions outside lanes not counted)"
		}
		q := r.Share.Quota
		switch {
		case q.SplitUnknown != "":
			fmt.Fprintf(w, "  Weekly quota:   %.1f%% used; operator vs factory split unknown: %s%s%s\n",
				q.TotalUsed*100, q.SplitUnknown, target, scope)
		case q.TotalUsed > 0:
			fmt.Fprintf(w, "  Weekly quota:   operator %.1f%% (%.1f%% of used) vs factory %.1f%% (%.1f%% of used)%s%s\n",
				*q.OperatorUsed*100, *q.OperatorPct,
				*q.FactoryUsed*100, *q.FactoryPct,
				target, scope,
			)
		default:
			fmt.Fprintf(w, "  Weekly quota:   0.0%% used%s%s\n", target, scope)
		}
		if q.Basis != "" {
			fmt.Fprintf(w, "    The split is an estimate. Basis: %s\n", q.Basis)
		}
	} else {
		fmt.Fprintln(w, "  Weekly quota:   unavailable")
	}
	if r.Share.LaneHours.TotalHours > 0 {
		fmt.Fprintf(w, "  Lane hours:     operator %.1fh (%.1f%%) vs factory %.1fh (%.1f%%)\n",
			r.Share.LaneHours.OperatorHours, r.Share.LaneHours.OperatorPct,
			r.Share.LaneHours.FactoryHours, r.Share.LaneHours.FactoryPct,
		)
	} else {
		fmt.Fprintln(w, "  Lane hours:     0.0h")
	}

	// Quota pool table when pools exist.
	if len(r.Quota.Pools) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Quota pools:")
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "  POOL\tHARNESS\tSOURCE\tUSED\tFACTORY\tOPERATOR\tTARGET\tSTATE")
		for _, p := range r.Quota.Pools {
			src := p.Source
			if src == "" {
				src = "-"
			}
			used, fac, op := "-", "-", "-"
			if !p.Missing && !p.ResetPassed {
				used = fmt.Sprintf("%.1f%%", p.Used*100)
				switch {
				case p.SplitUnknown != "":
					fac, op = "unknown", "unknown"
				case p.FactoryUsed != nil && p.OperatorUsed != nil:
					fac = fmt.Sprintf("~%.1f%%", *p.FactoryUsed*100)
					op = fmt.Sprintf("~%.1f%%", *p.OperatorUsed*100)
				}
			}
			target := "-"
			if p.WeeklyShare != nil {
				target = fmt.Sprintf("%.0f%%", *p.WeeklyShare*100)
			}
			state := poolStateText(p)
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				p.Pool, p.Harness, src, used, fac, op, target, state)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		fmt.Fprintln(w, "  FACTORY and OPERATOR are estimates (~), on the basis above.")
	}

	// First-push green rate.
	fmt.Fprintln(w)
	if r.FirstPush.Evaluated > 0 && r.FirstPush.RatePct != nil {
		parts := []string{fmt.Sprintf("%d/%d", r.FirstPush.Green, r.FirstPush.Evaluated)}
		if r.FirstPush.FactoryEvaluated > 0 && r.FirstPush.FactoryRatePct != nil {
			parts = append(parts, fmt.Sprintf("factory %d/%d = %.1f%%",
				r.FirstPush.FactoryGreen, r.FirstPush.FactoryEvaluated, *r.FirstPush.FactoryRatePct))
		}
		if r.FirstPush.OperatorEvaluated > 0 && r.FirstPush.OperatorRatePct != nil {
			parts = append(parts, fmt.Sprintf("operator %d/%d = %.1f%%",
				r.FirstPush.OperatorGreen, r.FirstPush.OperatorEvaluated, *r.FirstPush.OperatorRatePct))
		}
		if r.FirstPush.Pending > 0 {
			parts = append(parts, fmt.Sprintf("%d pending", r.FirstPush.Pending))
		}
		fmt.Fprintf(w, "First-push green rate: %.1f%% (%s)\n", *r.FirstPush.RatePct, strings.Join(parts, "; "))
	} else if r.FirstPush.Pending > 0 {
		fmt.Fprintf(w, "First-push green rate: n/a (0 evaluated, %d pending)\n", r.FirstPush.Pending)
	} else {
		fmt.Fprintln(w, "First-push green rate: n/a (no pushed lanes in period)")
	}

	// Rework requests & wake friction.
	fmt.Fprintln(w)
	var rwParts []string
	rwParts = append(rwParts, fmt.Sprintf("%d factory, %d operator", r.Rework.FactoryRequests, r.Rework.OperatorRequests))
	if r.Rework.PerMergedPR != nil {
		rwParts = append(rwParts, fmt.Sprintf("%.2f/merged PR", *r.Rework.PerMergedPR))
	}
	rwParts = append(rwParts, fmt.Sprintf("%d review wakes", r.Rework.ReviewWakes))
	if r.Rework.ThreeRoundStops > 0 {
		rwParts = append(rwParts, fmt.Sprintf("%d three-round stops", r.Rework.ThreeRoundStops))
	}
	fmt.Fprintf(w, "Rework requests: %d across %d PRs (%s)\n",
		r.Rework.Requests, r.Rework.PRsWithRework, strings.Join(rwParts, "; "))

	if len(r.Rework.ByAuthor) > 0 {
		authors := sortedKeys(r.Rework.ByAuthor)
		ap := make([]string, 0, len(authors))
		for _, a := range authors {
			ap = append(ap, fmt.Sprintf("%s %d", a, r.Rework.ByAuthor[a]))
		}
		fmt.Fprintf(w, "  By reviewer: %s\n", strings.Join(ap, ", "))
	}

	var wakeDetail string
	if len(r.Wakes.ByKind) > 0 {
		kinds := sortedKeys(r.Wakes.ByKind)
		kp := make([]string, 0, len(kinds))
		for _, k := range kinds {
			kp = append(kp, fmt.Sprintf("%s=%d", k, r.Wakes.ByKind[k]))
		}
		wakeDetail = " (" + strings.Join(kp, ", ") + ")"
	}
	fmt.Fprintf(w, "  Wakes & friction: %d wakes%s, %d verify_failed, %d pre_pr_failed, %d needs_you, %d parked, %d overrides\n",
		r.Wakes.Total, wakeDetail, r.Wakes.VerifyFailed, r.Wakes.PrePRFailed, r.Wakes.NeedsYou, r.Wakes.Parked, r.Wakes.Overrides)

	writeHabits(w, r.Habits)
	writeShadow(w, r.Shadow)
	if err := writeRunners(w, r.Runners, r.Cells); err != nil {
		return err
	}
	return writeModelCosts(w, r.CostByModel)
}

func poolStateText(p PoolStats) string {
	switch {
	case p.Missing:
		if p.Error != "" {
			return "missing (" + p.Error + ")"
		}
		return "missing"
	case p.ResetPassed:
		return "reset passed"
	case p.ResetsAt != nil:
		s := "resets " + p.ResetsAt.UTC().Format(time.RFC3339)
		if p.Stale {
			s += " (stale)"
		}
		return s
	default:
		return "ok"
	}
}
