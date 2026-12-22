package stats

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

// ComparableReadings is the fewest cost readings a median needs to be compared with another.
const ComparableReadings = 3

// accountWideNote qualifies every quota reading in the report by model.
const accountWideNote = "A quota reading covers the whole account, so lanes that ran side by side share it."

// ModelCostRow is what the lanes of one exact model, effort and Size cost and how they went.
// Unlike the pacing buckets (usage.ModelClass), two releases of one family are two rows.
type ModelCostRow struct {
	// Model is as claimed; an escalated lane reads "first>second", as its cost covers both.
	Model              string     `json:"model"`
	Effort             string     `json:"effort"` // "unknown" when the lane recorded none
	Size               string     `json:"size"`
	Lanes              int        `json:"lanes"`
	Weekly             CostMedian `json:"weekly"`
	Short              CostMedian `json:"short"`
	TooFew             bool       `json:"too_few"` // either median has too few readings to compare
	FirstPushGreen     int        `json:"first_push_green"`
	FirstPushEvaluated int        `json:"first_push_evaluated"`
	FirstPushRatePct   *float64   `json:"first_push_rate_pct,omitempty"`
	Wakes              int        `json:"wakes"` // failure and review wakes
	WakesPerLane       float64    `json:"wakes_per_lane"`
}

// CostMedian is the median quota cost of the lanes that have a reading for one window.
type CostMedian struct {
	Median *float64 `json:"median,omitempty"` // fraction of the window
	Lanes  int      `json:"lanes"`            // lanes with a reading
}

// computeModelCosts groups every lane in the period, operator-run ones included, by exact
// model, effort and Size.
func computeModelCosts(runs []LaneRun, prByNum map[int]PR, pools []PoolStats, since, until time.Time) []ModelCostRow {
	windows := map[string]PoolStats{}
	for _, p := range pools {
		windows[p.Pool] = p
	}
	type key struct{ model, effort, size string }
	type group struct {
		row           ModelCostRow
		weekly, short []float64
	}
	groups := map[key]*group{}
	for _, r := range runs {
		aborted := slices.ContainsFunc(r.Entries, func(e journal.Entry) bool { return e.Kind == lanerec.KindClaimAborted })
		closedIn := r.Closed && !r.ClosedAt.Before(since) && !r.ClosedAt.After(until)
		if r.ClaimedAt.IsZero() || aborted || !closedIn && !runOverlapsWindow(r, since, until) {
			continue
		}
		models := []string{cmp.Or(r.Model, "unknown")}
		effort, wakes := "", 0
		var cost usage.LaneCost
		for _, e := range r.Entries {
			switch e.Kind {
			case lanerec.KindClaim:
				effort = strField(e.Fields, "effort")
			case lanerec.KindEscalate:
				if m := strField(e.Fields, "to_model"); m != "" && m != models[len(models)-1] {
					models = append(models, m)
				}
			case lanerec.KindWake, lanerec.KindReviewWake:
				wakes++
			case lanerec.KindClose:
				cost, _ = usage.LaneCostFromField(e.Fields["cost"])
			}
		}
		k := key{strings.Join(models, ">"), cmp.Or(effort, "unknown"), cmp.Or(r.Size, "-")}
		g := groups[k]
		if g == nil {
			g = &group{row: ModelCostRow{Model: k.model, Effort: k.effort, Size: k.size}}
			groups[k] = g
		}
		g.row.Lanes++
		g.row.Wakes += wakes
		switch classifyFirstPush(r, prByNum) {
		case FirstPushGreen:
			g.row.FirstPushGreen++
			g.row.FirstPushEvaluated++
		case FirstPushNotGreen:
			g.row.FirstPushEvaluated++
		}
		pool := windows[cost.Pool]
		if v, ok := cost.Windows[cmp.Or(pool.Window, usage.DefaultWeeklyWindow)]; ok {
			g.weekly = append(g.weekly, v)
		}
		if v, ok := cost.Windows[cmp.Or(pool.ShortWindow, usage.DefaultShortWindow)]; ok {
			g.short = append(g.short, v)
		}
	}

	out := []ModelCostRow{}
	for _, g := range groups {
		row := g.row
		row.Weekly, row.Short = costMedian(g.weekly), costMedian(g.short)
		row.TooFew = row.Weekly.Lanes < ComparableReadings || row.Short.Lanes < ComparableReadings
		if row.FirstPushEvaluated > 0 {
			v := float64(row.FirstPushGreen) / float64(row.FirstPushEvaluated) * 100
			row.FirstPushRatePct = &v
		}
		row.WakesPerLane = float64(row.Wakes) / float64(row.Lanes)
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b ModelCostRow) int {
		return cmp.Or(cmp.Compare(sizeRank(a.Size), sizeRank(b.Size)), cmp.Compare(a.Size, b.Size),
			cmp.Compare(a.Model, b.Model), cmp.Compare(effortRank(a.Effort), effortRank(b.Effort)), cmp.Compare(a.Effort, b.Effort))
	})
	return out
}

// effortRank orders effort levels lowest first, with "unknown" after them.
func effortRank(effort string) int {
	levels := []string{"low", "medium", "high", "xhigh", "max"}
	if i := slices.Index(levels, effort); i >= 0 {
		return i
	}
	return len(levels)
}

func costMedian(vals []float64) CostMedian {
	n := len(vals)
	if n == 0 {
		return CostMedian{}
	}
	slices.Sort(vals)
	v := (vals[(n-1)/2] + vals[n/2]) / 2
	return CostMedian{Median: &v, Lanes: n}
}

func writeModelCosts(w io.Writer, rows []ModelCostRow) error {
	fmt.Fprintln(w)
	if len(rows) == 0 {
		fmt.Fprintln(w, "Cost by model, effort and size: no lanes in period")
		return nil
	}
	fmt.Fprintln(w, "Cost by model, effort and size (median per lane; in brackets, the lanes with a reading):")
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "  MODEL\tEFFORT\tSIZE\tLANES\tWEEKLY\tSHORT\tFIRST-PUSH GREEN\tWAKES/LANE\tNOTE")
	cost := func(m CostMedian) string {
		if m.Median == nil {
			return "n/a (0)"
		}
		return fmt.Sprintf("%.1f%% (%d)", *m.Median*100, m.Lanes)
	}
	for _, r := range rows {
		green, note := "n/a", ""
		if r.FirstPushRatePct != nil {
			green = fmt.Sprintf("%.0f%% (%d/%d)", *r.FirstPushRatePct, r.FirstPushGreen, r.FirstPushEvaluated)
		}
		switch weekly, short := r.Weekly.Lanes < ComparableReadings, r.Short.Lanes < ComparableReadings; {
		case weekly && short:
			note = "too few to compare"
		case weekly:
			note = "weekly: too few to compare"
		case short:
			note = "short: too few to compare"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%d\t%s\t%s\t%s\t%.1f\t%s\n",
			r.Model, r.Effort, r.Size, r.Lanes, cost(r.Weekly), cost(r.Short), green, r.WakesPerLane, note)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(w, "  "+accountWideNote)
	return nil
}
