package view

import (
	"cmp"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/stats"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

// The facts the Telemetry view draws over time. Merges, first push green and wakes are not
// counted here: each day's are what stats.Build, the code behind `hyp stats`, makes of the same
// journals.

// TrendDays is how many days the trend covers, today included.
const TrendDays = 7

// resetSlack is how far apart two readings' reset times may be and still mean one window: the
// same window's reset is reported a little differently from one reading to the next.
const resetSlack = 10 * time.Minute

// Trends is what happened over time.
type Trends struct {
	// Unread is true when a journal could not be read: nothing here is known, and
	// View.Problems names the file.
	Unread bool `json:"unread,omitempty"`
	// Quota is each configured pool's weekly window now, in pool name order.
	Quota []QuotaTrend `json:"quota,omitempty"`
	// Since is the project's first journal entry: before it nothing is known. Zero if there
	// is no journal.
	Since time.Time `json:"since,omitzero"`
	// Active are the spans in which the project's lanes were working, one per lane and span.
	Active []Span `json:"active,omitempty"`
	// Lanes are what each lane slot did in the hour before the build, in slot order; a slot
	// that did nothing in it is left out.
	Lanes []LaneTrack `json:"lanes,omitempty"`
	// Days are the last TrendDays UTC days, oldest first, the last the day of the build; nil
	// if there is no journal.
	Days []DayNumbers `json:"days,omitempty"`
	// Cost is what the headless turns of the same days cost, per item, the dearest first.
	Cost []ItemCost `json:"cost,omitempty"`
}

// QuotaTrend is the readings of one pool's weekly window.
type QuotaTrend struct {
	Pool string `json:"pool"`
	// Start and Reset bound the window; both are zero when no reading of the window that is
	// running now is known.
	Start time.Time `json:"start,omitzero"`
	Reset time.Time `json:"reset,omitzero"`
	// MaxAge is how old a reading may be before it is stale.
	MaxAge time.Duration `json:"max_age,omitempty"`
	// Readings are those of this window, oldest first.
	Readings []Reading `json:"readings,omitempty"`
}

// Reading is the share of a window used, from 0 to 1, when it was seen.
type Reading struct {
	At   time.Time `json:"at"`
	Used float64   `json:"used"`
}

// Span is a half-open stretch of time.
type Span struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// The states of a LaneBar.
const (
	BarWorking  = "working"
	BarNeedsYou = "needs-you" // it waits for the operator, or for an approval
	BarFailed   = "failed"    // the lane was stopped, its claim taken back, or its try budget ran out
	BarMerged   = "merged"    // the whole of a run that ended with its pull request merged
)

// LaneTrack is one lane slot over the last hour.
type LaneTrack struct {
	Slot string    `json:"slot"`
	Bars []LaneBar `json:"bars"` // oldest first, none overlapping
}

// LaneBar is a stretch of one item's run in one state, cut to the hour.
type LaneBar struct {
	Span
	Item  string `json:"item"`
	Ref   string `json:"ref,omitempty"`
	State string `json:"state"`
}

// DayNumbers is one UTC day's numbers.
type DayNumbers struct {
	Day time.Time `json:"day"` // its midnight
	// Known is false for a day before the first journal entry: its counts are not zero, they
	// are not known.
	Known bool `json:"known"`
	// Merged counts the pull requests lanes merged. One merged outside any lane has no journal.
	Merged int `json:"merged"`
	// Green of Evaluated first pushes passed CI.
	Green     int `json:"green"`
	Evaluated int `json:"evaluated"`
	Wakes     int `json:"wakes"`
	// Measured is how many headless turns reported a cost, CostUSD their sum (the CLI's own
	// estimate, not a bill).
	Measured int     `json:"measured"`
	CostUSD  float64 `json:"cost_usd"`
	// ClaimToMerge is the median time from the claim to the merge of the day's merges; zero
	// when there were none.
	ClaimToMerge time.Duration `json:"claim_to_merge,omitempty"`
	// Refused counts the refused tool calls the journals hold.
	Refused int `json:"refused"`
}

// ItemCost is what one item's measured turns cost over the trend's days.
type ItemCost struct {
	Item    string    `json:"item"`
	Ref     string    `json:"ref,omitempty"`   // empty when the snapshot does not have the item
	Title   string    `json:"title,omitempty"` // likewise
	CostUSD float64   `json:"cost_usd"`
	Last    time.Time `json:"last"` // the latest measured turn
}

// trends fills v.Trends from the journals and the pools' latest readings.
func (b builder) trends(v *View) {
	journals, err := stats.ReadJournals(b.jr.Root, b.o.Project, b.now)
	if err != nil {
		v.Trends.Unread = true
		// A damaged journal of this project is already named by what read it before.
		if !slices.ContainsFunc(v.Problems, func(p string) bool { return strings.Contains(p, err.Error()) }) {
			b.problem(v, "trends: %v", err)
		}
		return
	}
	v.Trends.Quota = b.quotaTrends(v, journals.HostRuns)

	runs := journals.ProjectRuns
	for _, r := range runs {
		for _, e := range r.Entries {
			if v.Trends.Since.IsZero() || e.Time.Before(v.Trends.Since) {
				v.Trends.Since = e.Time.UTC()
			}
		}
		for _, iv := range r.Intervals {
			v.Trends.Active = append(v.Trends.Active, Span{Start: iv.Start, End: iv.End})
		}
	}
	if v.Trends.Since.IsZero() {
		return
	}
	v.Trends.Days, v.Trends.Cost = days(b.o.Project, journals, v.Trends.Since, b.now)
}

// days works out each day's numbers and what each item cost over them.
func days(project string, journals stats.JournalData, since, now time.Time) ([]DayNumbers, []ItemCost) {
	// What GitHub would call merged, as far as the journals say: a lane closed on a merged
	// pull request moves its item to Done, or records why it could not.
	var prs []stats.PR
	for _, r := range journals.ProjectRuns {
		if !r.Closed || r.ForcedClose {
			continue
		}
		for _, e := range r.Entries {
			if e.Kind != lanerec.KindClose {
				continue
			}
			_, done := e.Fields["status"]
			_, failed := e.Fields["status_error"]
			if done || failed {
				prs = append(prs, stats.PR{Number: r.PR, MergedAt: r.ClosedAt, HeadBranch: r.Branch})
			}
		}
	}

	today := now.UTC().Truncate(24 * time.Hour)
	out := make([]DayNumbers, TrendDays)
	costs := map[string]*ItemCost{}
	for i := range out {
		day := today.AddDate(0, 0, i-TrendDays+1)
		end := day.AddDate(0, 0, 1).Add(-time.Nanosecond)
		if end.After(now) {
			end = now
		}
		d := DayNumbers{Day: day, Known: !end.Before(since)}
		rep := stats.Build(stats.Options{Project: project, Since: day, Until: end}, prs, journals, stats.QuotaStats{}, stats.QuotaSharePair{})
		d.Merged, d.Wakes = rep.Merged.Total, rep.Wakes.Total
		d.Green, d.Evaluated = rep.FirstPush.Green, rep.FirstPush.Evaluated
		for _, r := range journals.ProjectRuns {
			for _, e := range r.Entries {
				if e.Kind != usage.KindTurnUsage || e.Time.Before(day) || e.Time.After(end) {
					continue
				}
				// The sum of one entry: it reads the figures as every lane cost does.
				c, _ := usage.RunTurnCost(append(r.Entries[:0:0], e))
				if c.Measured == 0 {
					continue
				}
				d.Measured++
				d.CostUSD += c.CostUSD
				ic := costs[r.Item]
				if ic == nil {
					ic = &ItemCost{Item: r.Item}
					costs[r.Item] = ic
				}
				ic.CostUSD += c.CostUSD
				if e.Time.After(ic.Last) {
					ic.Last = e.Time.UTC()
				}
			}
		}
		out[i] = d
	}
	var byItem []ItemCost
	for _, c := range costs {
		byItem = append(byItem, *c)
	}
	slices.SortFunc(byItem, func(a, b ItemCost) int {
		return cmp.Or(cmp.Compare(b.CostUSD, a.CostUSD), cmp.Compare(a.Item, b.Item))
	})
	return out, byItem
}

// quotaTrends collects each pool's weekly readings: the latest one, and those every lane's
// claim and close recorded. A pool is host-wide, so every project's lanes are read.
func (b builder) quotaTrends(v *View, runs []stats.LaneRun) []QuotaTrend {
	var out []QuotaTrend
	for _, name := range b.o.Usage.Names() {
		p := usage.WithDefaults(b.o.Usage.Pools[name])
		window := cmp.Or(p.WeeklyWindow, usage.DefaultWeeklyWindow)
		period := cmp.Or(p.WeeklyPeriod, usage.DefaultWeeklyPeriod)
		q := QuotaTrend{Pool: name, MaxAge: cmp.Or(p.MaxAge, usage.DefaultMaxAge)}
		snap, err := usage.Read(b.jr.Root, name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			b.problem(v, "trends: %v", err)
		}
		latest, ok := snap.Windows[window]
		if !ok || !b.now.Before(latest.ResetsAt) {
			out = append(out, q)
			continue
		}
		q.Reset, q.Start = latest.ResetsAt.UTC(), latest.ResetsAt.Add(-period).UTC()
		add := func(s usage.Snapshot) {
			w, ok := s.Windows[window]
			if !ok || s.Pool != name || w.ResetsAt.Sub(q.Reset).Abs() > resetSlack ||
				w.SeenAt.Before(q.Start) || w.SeenAt.After(b.now) {
				return
			}
			q.Readings = append(q.Readings, Reading{At: w.SeenAt.UTC(), Used: w.Used})
		}
		add(snap)
		for _, r := range runs {
			for _, e := range r.Entries {
				if e.Kind != lanerec.KindClaim && e.Kind != lanerec.KindClose {
					continue
				}
				if s, ok := usage.SnapshotFromField(e.Fields["usage"]); ok {
					add(s)
				}
			}
		}
		slices.SortFunc(q.Readings, func(a, b Reading) int {
			return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.Used, b.Used))
		})
		q.Readings = slices.Compact(q.Readings)
		out = append(out, q)
	}
	return out
}
