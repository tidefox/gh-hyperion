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

// ThinCellLanes is the fewest lanes a Size x harness/model cell needs to be more than a hint.
const ThinCellLanes = 5

// The two ways a lane runs. An operator-run lane is neither: nothing launches it.
const (
	RunnerHeadless = lanerec.RunnerHeadless
	RunnerPane     = "pane"
)

// RunnerStats is what the lanes of one runner did. A lane is in the period if it was claimed,
// active or closed in it, and counts with all it did up to the period's end.
type RunnerStats struct {
	Runner              string   `json:"runner"`
	Lanes               int      `json:"lanes"`
	FirstPushGreen      int      `json:"first_push_green"`
	FirstPushEvaluated  int      `json:"first_push_evaluated"`
	Wakes               int      `json:"wakes"` // failure and review wakes
	TurnEnds            int      `json:"turn_ends"`
	TurnEndDelaySeconds *float64 `json:"turn_end_delay_seconds,omitempty"` // median, from the Stop hook's passing verdict to the push

	// Cost per merged change is what every closed lane spent, merged or not, over the lanes
	// among them that merged. Quota is the estimate, which both runners have; USD and Tokens
	// are measured, from headless turns.
	QuotaLanes         int           `json:"quota_lanes"` // closed lanes with an estimate
	QuotaMerged        int           `json:"quota_merged"`
	QuotaPerMerged     *float64      `json:"quota_per_merged,omitempty"` // fraction of the weekly window
	MeasuredLanes      int           `json:"measured_lanes"`
	MeasuredMerged     int           `json:"measured_merged"`
	USDPerMerged       *float64      `json:"usd_per_merged,omitempty"`
	TokensPerMerged    *usage.Tokens `json:"tokens_per_merged,omitempty"`
	TurnsWithoutResult int           `json:"turns_without_result,omitempty"` // the measured figures are short by these
}

// CellStats is one Size x harness/model cell.
type CellStats struct {
	Size    string        `json:"size"`
	Model   string        `json:"model"` // harness/model, as claimed
	Lanes   int           `json:"lanes"`
	Thin    bool          `json:"thin"`
	Runners []RunnerStats `json:"runners"`
}

func comparedLanes(runs []LaneRun, since, until time.Time) []LaneRun {
	var out []LaneRun
	for _, r := range runs {
		aborted := slices.ContainsFunc(r.Entries, func(e journal.Entry) bool { return e.Kind == lanerec.KindClaimAborted })
		closedIn := r.Closed && !r.ClosedAt.Before(since) && !r.ClosedAt.After(until)
		if r.ClaimedAt.IsZero() || r.Operator || aborted || !closedIn && !runOverlapsWindow(r, since, until) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// weeklyWindows is each pool's weekly quota window, by pool name.
func weeklyWindows(q QuotaStats) map[string]string {
	out := map[string]string{}
	for _, p := range q.Pools {
		out[p.Pool] = p.Window
	}
	return out
}

// computeRunners is the comparison of the runners that have a lane among lanes, headless first.
func computeRunners(lanes []LaneRun, prByNum map[int]PR, weekly map[string]string) []RunnerStats {
	out := []RunnerStats{}
	for _, runner := range []string{RunnerHeadless, RunnerPane} {
		var (
			s      = RunnerStats{Runner: runner}
			delays []float64
			quota  float64
			usd    float64
			tokens usage.Tokens
		)
		for _, r := range lanes {
			turns, headless := usage.RunTurnCost(r.Entries)
			if headless != (runner == RunnerHeadless) {
				continue
			}
			s.Lanes++
			switch classifyFirstPush(r, prByNum) {
			case FirstPushGreen:
				s.FirstPushGreen++
				s.FirstPushEvaluated++
			case FirstPushNotGreen:
				s.FirstPushEvaluated++
			}
			delays = append(delays, turnEndDelays(r)...)
			merged := prByNum[r.PR].Merged()
			var cost usage.LaneCost
			for _, e := range r.Entries {
				switch e.Kind {
				case lanerec.KindWake, lanerec.KindReviewWake:
					s.Wakes++
				case lanerec.KindClose:
					merged = merged || strField(e.Fields, "status") == "Done"
					cost, _ = usage.LaneCostFromField(e.Fields["cost"])
				}
			}
			if !r.Closed {
				continue
			}
			window := cmp.Or(weekly[cost.Pool], usage.DefaultWeeklyWindow)
			if v, ok := cost.Windows[window]; ok {
				s.QuotaLanes++
				quota += v
				if merged {
					s.QuotaMerged++
				}
			}
			if turns.Measured > 0 {
				s.MeasuredLanes++
				s.TurnsWithoutResult += turns.Turns - turns.Measured
				usd += turns.CostUSD
				tokens = tokens.Add(turns.Tokens)
				if merged {
					s.MeasuredMerged++
				}
			}
		}
		if s.Lanes == 0 {
			continue
		}
		s.TurnEnds = len(delays)
		if n := len(delays); n > 0 {
			slices.Sort(delays)
			median := (delays[(n-1)/2] + delays[n/2]) / 2
			s.TurnEndDelaySeconds = &median
		}
		if s.QuotaMerged > 0 {
			v := quota / float64(s.QuotaMerged)
			s.QuotaPerMerged = &v
		}
		if n := int64(s.MeasuredMerged); n > 0 {
			v := usd / float64(n)
			s.USDPerMerged = &v
			s.TokensPerMerged = &usage.Tokens{Input: tokens.Input / n, CacheWrite: tokens.CacheWrite / n, CacheRead: tokens.CacheRead / n, Output: tokens.Output / n}
		}
		out = append(out, s)
	}
	return out
}

// turnEndDelays is, for each of the run's pushes that followed a turn, the seconds since the
// Stop hook passed it. A verify_passed with a source is Hyperion's own, not a turn's end.
func turnEndDelays(r LaneRun) []float64 {
	var (
		out   []float64
		ended time.Time
	)
	for _, e := range r.Entries {
		switch e.Kind {
		case lanerec.KindVerifyPassed:
			if strField(e.Fields, "source") == "" {
				ended = e.Time
			}
		case lanerec.KindWake, lanerec.KindReviewWake:
			ended = time.Time{}
		case lanerec.KindPush:
			if !ended.IsZero() {
				out = append(out, e.Time.Sub(ended).Seconds())
				ended = time.Time{}
			}
		}
	}
	return out
}

var sizeOrder = []string{"XS", "S", "M", "L", "XL"}

// sizeRank orders Sizes smallest first, with any other after them.
func sizeRank(size string) int {
	if i := slices.Index(sizeOrder, strings.ToUpper(size)); i >= 0 {
		return i
	}
	return len(sizeOrder)
}

func computeCells(lanes []LaneRun, prByNum map[int]PR, weekly map[string]string) []CellStats {
	type key struct{ size, model string }
	cells := map[key][]LaneRun{}
	for _, r := range lanes {
		k := key{cmp.Or(r.Size, "-"), cmp.Or(r.Harness, "-") + "/" + cmp.Or(r.Model, "-")}
		cells[k] = append(cells[k], r)
	}
	var out []CellStats
	for k, runs := range cells {
		out = append(out, CellStats{
			Size: k.size, Model: k.model, Lanes: len(runs), Thin: len(runs) < ThinCellLanes,
			Runners: computeRunners(runs, prByNum, weekly),
		})
	}
	slices.SortFunc(out, func(a, b CellStats) int {
		return cmp.Or(cmp.Compare(sizeRank(a.Size), sizeRank(b.Size)), cmp.Compare(a.Size, b.Size), cmp.Compare(a.Model, b.Model))
	})
	return out
}

func writeRunners(w io.Writer, runners []RunnerStats, cells []CellStats) error {
	fmt.Fprintln(w)
	if len(runners) == 0 {
		fmt.Fprintln(w, "Headless vs pane lanes: no lanes in period")
		return nil
	}
	fmt.Fprintln(w, "Headless vs pane lanes (cost is per merged change, over closed lanes):")
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	const head = "RUNNER\tLANES\tFIRST-PUSH GREEN\tWAKES/LANE\tTURN-END DELAY\tQUOTA (ESTIMATE)\tMEASURED"
	fmt.Fprintln(tw, "  "+head)
	for _, s := range runners {
		fmt.Fprintln(tw, "  "+runnerRow(s))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(cells) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintf(w, "By size and model (thin: fewer than %d lanes):\n", ThinCellLanes)
		fmt.Fprintln(tw, "  SIZE\tHARNESS/MODEL\t"+head+"\tNOTE")
		for _, c := range cells {
			note := ""
			if c.Thin {
				note = "thin"
			}
			for _, s := range c.Runners {
				fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", c.Size, c.Model, runnerRow(s), note)
			}
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	fmt.Fprintln(w, "  The quota estimate counts your own sessions too; a pane lane has nothing better.")
	for _, s := range runners {
		if s.TurnsWithoutResult > 0 {
			fmt.Fprintf(w, "  Measured figures are short by %d turns that reported no usage.\n", s.TurnsWithoutResult)
		}
	}
	return nil
}

// runnerRow is s as tab-separated cells.
func runnerRow(s RunnerStats) string {
	green, delay, quota, measured := "n/a", "n/a", "n/a", "n/a"
	if s.FirstPushEvaluated > 0 {
		green = fmt.Sprintf("%d/%d", s.FirstPushGreen, s.FirstPushEvaluated)
	}
	if s.TurnEndDelaySeconds != nil {
		delay = time.Duration(*s.TurnEndDelaySeconds * float64(time.Second)).Round(time.Second).String()
	}
	if s.QuotaPerMerged != nil {
		quota = fmt.Sprintf("%.1f%%", *s.QuotaPerMerged*100)
	}
	if s.USDPerMerged != nil {
		measured = fmt.Sprintf("$%.2f (%s)", *s.USDPerMerged, s.TokensPerMerged)
	}
	return fmt.Sprintf("%s\t%d\t%s\t%.1f\t%s\t%s\t%s",
		s.Runner, s.Lanes, green, float64(s.Wakes)/float64(s.Lanes), delay, quota, measured)
}
