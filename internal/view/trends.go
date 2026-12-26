package view

import (
	"cmp"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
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
	Slot string `json:"slot"`
	// Bars are oldest first. They do not overlap, but for one case: a failure during a run that
	// merged, until the lane went on, is a BarFailed over that run's BarMerged, and comes after it.
	Bars []LaneBar `json:"bars"`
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
	// Unmeasured is how many headless turns ended that day and reported no usage: CostUSD is
	// short by what they spent.
	Unmeasured int `json:"unmeasured,omitempty"`
	// ClaimToMerge is the median time from the claim to the merge of the day's merges; zero
	// when there were none. The journals date a merge by the close of its lane.
	ClaimToMerge time.Duration `json:"claim_to_merge,omitempty"`
	// Refused counts the refused tool calls the journals hold: a few of each turn, at most.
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

// trends fills v.Trends from the journals and the pools' latest readings; snap names the items.
func (b builder) trends(v *View, snap foreman.Snapshot) {
	journals, err := stats.ReadJournalsFrom(b.journals(), b.jr.Root, b.o.Project, b.now)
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
	b.countUnmeasured(v, runs)

	items := map[string]foreman.SnapshotItem{}
	for _, it := range snap.Items {
		items[it.ID] = it
	}
	for i := range v.Trends.Cost {
		c := &v.Trends.Cost[i]
		c.Ref, c.Title = items[c.Item].Ref, items[c.Item].Title
	}
	v.Trends.Lanes = laneTracks(runs, items, b.now)
}

// merged says whether the run ended with its pull request merged.
func merged(r stats.LaneRun) bool {
	return r.Closed && slices.ContainsFunc(r.Entries, closedMerged)
}

// closedMerged says whether the entry closed a lane on a merged pull request, as far as the
// journals say: `hyp lane done` then moves the item to Done, or records why it could not.
func closedMerged(e journal.Entry) bool {
	forced, _ := e.Fields["forced"].(bool)
	_, done := e.Fields["status"]
	_, failed := e.Fields["status_error"]
	return e.Kind == lanerec.KindClose && !forced && (done || failed)
}

// days works out each day's numbers and what each item cost over them.
func days(project string, journals stats.JournalData, since, now time.Time) ([]DayNumbers, []ItemCost) {
	var prs []stats.PR
	for _, r := range journals.ProjectRuns {
		if merged(r) {
			prs = append(prs, stats.PR{Number: r.PR, MergedAt: r.ClosedAt, HeadBranch: r.Branch})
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
		var took []time.Duration
		for _, r := range journals.ProjectRuns {
			if merged(r) && !r.ClaimedAt.IsZero() && !r.ClosedAt.Before(day) && !r.ClosedAt.After(end) {
				took = append(took, r.ClosedAt.Sub(r.ClaimedAt))
			}
			for _, e := range r.Entries {
				if e.Time.Before(day) || e.Time.After(end) {
					continue
				}
				if e.Kind == lane.KindPermissionDenied {
					d.Refused++
				}
				if e.Kind != usage.KindTurnUsage {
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
		if n := len(took); n > 0 {
			slices.Sort(took)
			d.ClaimToMerge = (took[(n-1)/2] + took[n/2]) / 2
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

// countUnmeasured counts on each day the turns that ended on it and reported no usage. It
// reads each item's journal whole: what shows that a run's last turn is over may be in the
// next run.
func (b builder) countUnmeasured(v *View, runs []stats.LaneRun) {
	seen := map[string]bool{}
	for _, r := range runs {
		if seen[r.Item] {
			continue
		}
		seen[r.Item] = true
		for _, end := range b.unmeasuredEnds(v, r.Item) {
			day := end.UTC().Truncate(24 * time.Hour)
			for i := range v.Trends.Days {
				if v.Trends.Days[i].Day.Equal(day) {
					v.Trends.Days[i].Unmeasured++
				}
			}
		}
	}
}

// unmeasuredEnds is when each of the item's turns that reported no usage ended.
func (b builder) unmeasuredEnds(v *View, item string) []time.Time {
	read := func() []journal.Entry {
		entries, err := b.journals().Read(b.o.Project, item)
		if err != nil {
			b.problem(v, "trends: %v", err)
		}
		return entries
	}
	ends, open := lostTurns(read())
	if open < 0 {
		return ends
	}
	// The last turn may still run. The journal is read again after the look: a turn writes its
	// usage before it frees its lock.
	running, err := lane.TurnRunning(b.jr, b.o.Project, item)
	if err != nil {
		b.problem(v, "trends: turn of %s: %v", item, err)
		return ends
	}
	if running {
		return ends
	}
	entries := read()
	ends, last := lostTurns(entries)
	if last == open {
		ends = append(ends, turnEnd(entries[open:]))
	}
	return ends
}

// lostTurns is when the turns that another turn or a claim followed, with no usage between,
// ended. open is where the journal's last turn starts if it has no usage, else -1.
func lostTurns(entries []journal.Entry) (ends []time.Time, open int) {
	open = -1
	for i, e := range entries {
		switch e.Kind {
		case usage.KindHeadlessTurn, lanerec.KindClaim:
			if open >= 0 {
				ends = append(ends, turnEnd(entries[open:i+1]))
				open = -1
			}
			if e.Kind == usage.KindHeadlessTurn {
				open = i
			}
		case usage.KindTurnUsage:
			open = -1
		}
	}
	return ends, open
}

// turnEnd is when the turn that starts entries ended, as near as the journal says: a killed
// turn writes nothing at its end, so it is the first entry that a verdict on the turn or what
// came after it left, else the last one there is.
func turnEnd(entries []journal.Entry) time.Time {
	for _, e := range entries[1:] {
		switch e.Kind {
		case lanerec.KindVerifyPassed, lanerec.KindFailure, lanerec.KindParked, lanerec.KindWake,
			lanerec.KindReviewWake, lanerec.KindEscalate, lanerec.KindNeedsYou, lanerec.KindClose,
			lanerec.KindClaim, lane.KindLeftoverEnded, usage.KindHeadlessTurn:
			return e.Time
		}
	}
	return entries[len(entries)-1].Time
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
