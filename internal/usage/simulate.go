package usage

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// This file replays the host's journals through the gate under each pacing mode (ADR 0026), so
// an operator can see what a mode would have done before trusting it. It only reads: the
// journals of every project and the pool snapshots. It never writes a journal line, a
// snapshot, a count estimate or an override, and it never asks a harness for a reading.

// SimLane is one lane the journals record: the claim, the readings the claim and the close
// carried, and the lane's measured cost. It is the unit a replay decides on.
type SimLane struct {
	Project   string
	Item      string
	ClaimedAt time.Time
	// ClosedAt is zero for a lane whose journal has no close yet: it counts as running.
	ClosedAt time.Time
	Harness  string
	Model    string
	Size     string
	// Start is the reading the claim carried and End the one the close carried.
	Start, End       Snapshot
	HasStart, HasEnd bool
	// Cost is the lane's measured cost, when its close recorded one.
	Cost *LaneCost
}

// ReadSimLanes reads every lane under stateRoot, oldest claim first. A claim that was taken
// back (claim_aborted) never ran and is left out. A missing stateRoot has no lanes; a damaged
// journal is an error, never a shorter history.
func ReadSimLanes(stateRoot string) ([]SimLane, error) {
	if stateRoot == "" {
		return nil, errors.New("usage: empty state root")
	}
	ents, err := os.ReadDir(stateRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("usage: read state directory %s: %w", stateRoot, err)
	}
	jr := &journal.Journal{Root: stateRoot}
	var out []SimLane
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		items, err := jr.Items(e.Name())
		if err != nil {
			return nil, fmt.Errorf("usage: %w", err)
		}
		for _, item := range items {
			entries, err := jr.Read(e.Name(), item)
			if err != nil {
				return nil, fmt.Errorf("usage: %w", err)
			}
			out = append(out, itemSimLanes(e.Name(), item, entries)...)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].ClaimedAt.Equal(out[j].ClaimedAt) {
			return out[i].ClaimedAt.Before(out[j].ClaimedAt)
		}
		if out[i].Project != out[j].Project {
			return out[i].Project < out[j].Project
		}
		return out[i].Item < out[j].Item
	})
	return out, nil
}

func itemSimLanes(project, item string, entries []journal.Entry) []SimLane {
	var (
		out   []SimLane
		cur   *SimLane
		claim journal.Entry
		run   []journal.Entry
	)
	for _, e := range entries {
		switch e.Kind {
		case lanerec.KindClaim:
			if cur != nil { // claimed again with no close between: the first ended there
				cur.ClosedAt = e.Time.UTC()
				out = append(out, *cur)
			}
			claim, run = e, nil
			l := SimLane{
				Project:   project,
				Item:      item,
				ClaimedAt: e.Time.UTC(),
				Harness:   stringField(e.Fields, "harness"),
				Model:     stringField(e.Fields, "model"),
				Size:      stringField(e.Fields, "size"),
			}
			l.Start, l.HasStart = SnapshotFromField(e.Fields["usage"])
			cur = &l
		case lanerec.KindClaimAborted:
			cur, run = nil, nil
		case lanerec.KindClose:
			if cur == nil {
				continue
			}
			cur.ClosedAt = e.Time.UTC()
			cur.End, cur.HasEnd = SnapshotFromField(e.Fields["usage"])
			if forced, _ := e.Fields["forced"].(bool); !forced {
				if lc, ok := closeEntryCost(&claim, run, e); ok {
					cur.Cost = &lc
				}
			}
			out = append(out, *cur)
			cur, run = nil, nil
		default:
			if cur != nil {
				run = append(run, e)
			}
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

// SimOptions say what a replay covers and how its modes are set.
type SimOptions struct {
	// Since and Until bound the claims that are decided. Lanes claimed earlier still count as
	// running, and their costs still teach the prediction. A zero Until is no upper bound.
	Since, Until time.Time
	// Window, when set, is the period the modes govern (WindowWeekly or WindowShort) instead
	// of the pool's own.
	Window string
	// Target, when above zero, is the fraction of the period's quota that gradual and race may
	// use, instead of the pool's own.
	Target float64
	// KeepEmpty reports a pool that has no claims in the period too, with no decisions.
	KeepEmpty bool
	// Loc is the time zone a pool's schedule is read in; nil is the host's.
	Loc *time.Location
}

// SimModes are the modes a replay tries, in the order it reports them.
var SimModes = []string{ModeGradual, ModeRace, ModeOff}

// Verdicts of a replayed claim.
const (
	SimAllowed = "allowed"
	SimRefused = "refused"
)

// SimDecision is what a mode would have done with one claim, from the reading the claim
// carried (less the cost of the lanes the mode had already refused).
type SimDecision struct {
	Time    time.Time `json:"time"`
	Project string    `json:"project"`
	Item    string    `json:"item"`
	Verdict string    `json:"verdict"`
	Gate    GateKind  `json:"gate,omitempty"`
	Reason  string    `json:"reason,omitempty"`
	Running int       `json:"running"`
	// Used, Cost and Limit are the figures of the governed window's gate: what it had used,
	// what the lanes running and this one were predicted to cost, and the line they had to
	// stay within.
	Used  float64 `json:"used"`
	Cost  float64 `json:"cost"`
	Limit float64 `json:"limit"`
}

// SimPoint is one reading of the governed window: what the quota showed, and what it would
// have shown had the mode refused the claims it refused.
type SimPoint struct {
	Time      time.Time `json:"time"`
	Actual    float64   `json:"actual"`
	Simulated float64   `json:"simulated"`
}

// SimModeResult is one mode's replay of one pool.
type SimModeResult struct {
	Mode string `json:"mode"`
	// Target is the fraction the mode ran at; zero for off.
	Target    float64       `json:"target,omitempty"`
	Allowed   int           `json:"allowed"`
	Refused   int           `json:"refused"`
	Decisions []SimDecision `json:"decisions"`
	// Avoided is the quota, as a fraction of the governed window, that the refused lanes
	// would have spent: their measured cost, or the predicted one for a lane with none.
	Avoided float64    `json:"avoided"`
	Curve   []SimPoint `json:"curve"`
}

// SimPool is the replay of one pool under every mode.
type SimPool struct {
	Pool    string          `json:"pool"`
	Harness string          `json:"harness"`
	Window  string          `json:"window"` // the governed quota window, e.g. seven_day
	Claims  int             `json:"claims"`
	Modes   []SimModeResult `json:"modes"`
}

// SimSkipped is a claim a replay could not decide, and why.
type SimSkipped struct {
	Time    time.Time `json:"time"`
	Project string    `json:"project"`
	Item    string    `json:"item"`
	Reason  string    `json:"reason"`
}

// SimReport is what hyp pace simulate prints.
type SimReport struct {
	Since   time.Time    `json:"since"`
	Until   time.Time    `json:"until"`
	Pools   []SimPool    `json:"pools"`
	Skipped []SimSkipped `json:"skipped,omitempty"`
}

// SimulateHost replays the journals under stateRoot through the gate for poolName (every
// pool in cfg when empty). It reads the journals and the pools' current snapshots, and writes
// nothing. A pool that is not in cfg is an error.
func SimulateHost(stateRoot string, cfg Config, poolName string, opt SimOptions) (SimReport, error) {
	var pools []Pool
	if poolName != "" {
		p, ok := cfg.Pools[poolName]
		if !ok {
			return SimReport{}, fmt.Errorf("usage: pool %q is not in pools.toml (pools: %s)", poolName, strings.Join(cfg.Names(), ", "))
		}
		pools = []Pool{p}
	} else {
		for _, name := range cfg.Names() {
			pools = append(pools, cfg.Pools[name])
		}
	}
	lanes, err := ReadSimLanes(stateRoot)
	if err != nil {
		return SimReport{}, err
	}
	now := map[string]Snapshot{}
	for _, p := range pools {
		// A pool with no readable snapshot just has no last point on its curve.
		if s, err := Read(stateRoot, p.Name); err == nil {
			now[p.Name] = s
		}
	}
	opt.KeepEmpty = poolName != ""
	rep := Simulate(lanes, pools, now, opt)
	if poolName == "" {
		// Claims on a pool that is not in pools.toml ran unpaced; say so rather than drop them.
		known := map[string]bool{}
		for _, p := range pools {
			known[p.Name] = true
		}
		for _, l := range lanes {
			if l.HasStart && !known[l.Start.Pool] && inSimRange(l, opt) && !hasPoolForHarness(cfg, l.Harness) {
				rep.Skipped = append(rep.Skipped, skipped(l, fmt.Sprintf("pool %q is not in pools.toml", l.Start.Pool)))
			}
		}
		sortSkipped(rep.Skipped)
	}
	return rep, nil
}

func hasPoolForHarness(cfg Config, harness string) bool {
	return len(cfg.PoolsForHarness(harness)) > 0
}

func inSimRange(l SimLane, opt SimOptions) bool {
	if l.ClaimedAt.Before(opt.Since) {
		return false
	}
	return opt.Until.IsZero() || !l.ClaimedAt.After(opt.Until)
}

func skipped(l SimLane, reason string) SimSkipped {
	return SimSkipped{Time: l.ClaimedAt, Project: l.Project, Item: l.Item, Reason: reason}
}

func sortSkipped(s []SimSkipped) {
	sort.SliceStable(s, func(i, j int) bool {
		if !s[i].Time.Equal(s[j].Time) {
			return s[i].Time.Before(s[j].Time)
		}
		return s[i].Item < s[j].Item
	})
}

// Simulate replays lanes through the gate for each of pools under every mode in SimModes.
// current holds each pool's latest snapshot, by pool name, and ends its curve; a pool without
// one has no such point. It touches no file.
//
// Each claim in range is decided on the reading it carried, as the gate would have: the pool's
// pace line or race target, its schedule, the staleness of the reading, and the predicted cost
// of the lanes running plus this one (from the lanes that closed before it, by Size and model
// class, else the pool's per_lane). A claim the mode refuses is dropped from what follows: it
// is not running, and the quota it would have spent is taken off every later reading of the
// same window. The replay cannot tell what an operator would have done in place of a refused
// claim, so it never adds claims.
func Simulate(lanes []SimLane, pools []Pool, current map[string]Snapshot, opt SimOptions) SimReport {
	rep := SimReport{Since: opt.Since.UTC(), Until: opt.Until.UTC()}
	var samples []CostSample
	for _, l := range lanes {
		if l.Cost != nil && !l.ClosedAt.IsZero() {
			samples = append(samples, CostSample{Project: l.Project, Item: l.Item, ClosedAt: l.ClosedAt, Cost: *l.Cost})
		}
	}
	sortCostSamples(samples)

	noted := map[string]bool{}
	for _, p := range pools {
		sp := SimPool{Pool: p.Name, Harness: p.Harness}
		var mine []SimLane // the pool's lanes, in range or not: the earlier ones are still running
		for _, l := range lanes {
			switch {
			case l.HasStart && l.Start.Pool == p.Name:
				mine = append(mine, l)
			case !l.HasStart && l.Harness == p.Harness:
				mine = append(mine, l)
			}
		}
		for _, l := range mine {
			if inSimRange(l, opt) {
				sp.Claims++
				if !l.HasStart && !noted[l.Project+"/"+l.Item+l.ClaimedAt.String()] {
					noted[l.Project+"/"+l.Item+l.ClaimedAt.String()] = true
					rep.Skipped = append(rep.Skipped, skipped(l, "the claim carried no usage reading"))
				}
			}
		}
		for _, mode := range SimModes {
			res, window := simulateMode(mine, samples, p, mode, current[p.Name], opt)
			sp.Window = window
			sp.Modes = append(sp.Modes, res)
		}
		if sp.Claims > 0 || opt.KeepEmpty {
			rep.Pools = append(rep.Pools, sp)
		}
	}
	sortSkipped(rep.Skipped)
	return rep
}

// refusedLane is a lane a mode refused: the quota it would have spent, by window, and the
// reset of the window it was measured against.
type refusedLane struct {
	at     time.Time
	cost   map[string]float64
	resets map[string]time.Time
}

func simModePool(p Pool, mode string, opt SimOptions) Pool {
	window := p.Window
	if opt.Window != "" {
		window = opt.Window
	}
	target := p.Target
	switch {
	case opt.Target > 0:
		target = opt.Target
	case opt.Window != "" && opt.Window != p.Window:
		target = 0 // the pool's own target is for its own period
	}
	p.Mode, p.Window, p.Target, p.Shadow = mode, window, target, false
	return p.withDefaults()
}

func simulateMode(lanes []SimLane, samples []CostSample, base Pool, mode string, now Snapshot, opt SimOptions) (SimModeResult, string) {
	p := simModePool(base, mode, opt)
	governed := p.WeeklyWindow
	if p.Window == WindowShort {
		governed = p.ShortWindow
	}
	res := SimModeResult{Mode: mode, Decisions: []SimDecision{}, Curve: []SimPoint{}}
	if mode != ModeOff {
		res.Target = p.Target
	}
	loc := opt.Loc
	if loc == nil {
		loc = time.Local
	}

	var refused []refusedLane
	dropped := map[int]bool{} // lanes (by index) that this mode refused
	// avoided is what the refused lanes would have spent in w's window by time at.
	avoided := func(name string, w Window, at time.Time) float64 {
		var sum float64
		for _, r := range refused {
			c, ok := r.cost[name]
			if !ok || !r.at.Before(at) {
				continue
			}
			if d := w.ResetsAt.Sub(r.resets[name]); d > resetJitter || d < -resetJitter {
				continue // an earlier window: it has reset since
			}
			sum += c
		}
		return sum
	}
	type reading struct {
		at   time.Time
		w    Window
		lane int // the lane the reading belongs to, -1 for the current snapshot
	}
	var readings []reading

	for i, l := range lanes {
		if l.HasStart {
			if w, ok := l.Start.Windows[governed]; ok {
				readings = append(readings, reading{l.ClaimedAt, w, i})
			}
		}
		if !inSimRange(l, opt) || !l.HasStart {
			continue
		}
		// What the mode saw: the claim's reading, less the quota of lanes it refused before.
		snap := Snapshot{Pool: l.Start.Pool, Windows: map[string]Window{}}
		for name, w := range l.Start.Windows {
			w.Used = math.Max(0, w.Used-avoided(name, w, l.ClaimedAt))
			snap.Windows[name] = w
		}
		running := 0
		for j, o := range lanes {
			if j == i || dropped[j] || !o.ClaimedAt.Before(l.ClaimedAt) {
				continue
			}
			if o.ClosedAt.IsZero() || o.ClosedAt.After(l.ClaimedAt) {
				running++
			}
		}
		target := CostTarget{Size: l.Size, Model: l.Model}
		before := samples[:sort.Search(len(samples), func(k int) bool { return !samples[k].ClosedAt.Before(l.ClaimedAt) })]
		weeklyPerLane, _ := PredictWindowCost(before, p, p.WeeklyWindow, target)
		shortPerLane, _ := PredictWindowCost(before, p, p.ShortWindow, target)
		c := checkSnapshotWithPerLane(snap, p, running, weeklyPerLane, shortPerLane, l.ClaimedAt.In(loc))

		d := SimDecision{Time: l.ClaimedAt, Project: l.Project, Item: l.Item, Verdict: SimAllowed, Running: running}
		gov := c.Windows[0]
		if p.Window == WindowShort {
			gov = c.Windows[1]
		}
		if !c.Allowed {
			d.Verdict = SimRefused
			d.Reason = c.Reason
			for _, w := range c.Windows {
				if !w.Allowed {
					gov = w
					break
				}
			}
			d.Gate = gov.Gate
		}
		d.Used, d.Cost, d.Limit = gov.Used, gov.Cost, gov.Limit
		if d.Verdict == SimAllowed {
			res.Allowed++
		} else {
			res.Refused++
			dropped[i] = true
			r := refusedLane{at: l.ClaimedAt, cost: map[string]float64{}, resets: map[string]time.Time{}}
			for name, w := range l.Start.Windows {
				predicted := weeklyPerLane
				if name == p.ShortWindow {
					predicted = shortPerLane
				}
				if name != p.WeeklyWindow && name != p.ShortWindow {
					continue
				}
				if l.Cost != nil {
					if v, ok := l.Cost.Windows[name]; ok {
						predicted = v
					}
				}
				r.cost[name], r.resets[name] = predicted, w.ResetsAt
			}
			refused = append(refused, r)
			res.Avoided += r.cost[governed]
		}
		res.Decisions = append(res.Decisions, d)
	}

	// The curve: every reading of the governed window, as it was and as it would have been.
	for i, l := range lanes {
		if l.HasEnd && !l.ClosedAt.IsZero() && !dropped[i] {
			if w, ok := l.End.Windows[governed]; ok {
				readings = append(readings, reading{l.ClosedAt, w, i})
			}
		}
	}
	if w, ok := now.Windows[governed]; ok {
		readings = append(readings, reading{w.SeenAt, w, -1})
	}
	sort.SliceStable(readings, func(a, b int) bool { return readings[a].at.Before(readings[b].at) })
	for _, r := range readings {
		if r.at.Before(opt.Since) || (!opt.Until.IsZero() && r.at.After(opt.Until) && r.lane >= 0) {
			continue
		}
		pt := SimPoint{Time: r.at.UTC(), Actual: r.w.Used}
		pt.Simulated = math.Max(0, r.w.Used-avoided(governed, r.w, r.at))
		res.Curve = append(res.Curve, pt)
	}
	res.Avoided = roundCost(res.Avoided)
	return res, governed
}
