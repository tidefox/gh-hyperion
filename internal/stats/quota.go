package stats

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/usage"
)

// ReadQuota reads host quota pool configuration (pools.toml) and snapshots (usage-<pool>.json)
// without writing anything, and splits weekly quota usage between factory and operator using
// the host-wide lane runs.
func ReadQuota(stateRoot, configDir string, hostRuns []LaneRun, since, until time.Time) (QuotaStats, QuotaSharePair, error) {
	sinceUTC := since.UTC()
	untilUTC := until.UTC()

	cfg, err := usage.LoadConfig(configDir)
	if err != nil {
		return QuotaStats{}, QuotaSharePair{}, err
	}

	type poolEntry struct {
		pool       usage.Pool
		configured bool
	}

	var entries []poolEntry
	if len(cfg.Pools) > 0 {
		for _, name := range cfg.Names() {
			entries = append(entries, poolEntry{pool: cfg.Pools[name], configured: true})
		}
	} else {
		for _, name := range discoverSnapshotPools(stateRoot) {
			p := usage.Pool{
				Name:         name,
				Harness:      name,
				PerLane:      usage.DefaultPerLane,
				MaxAge:       usage.DefaultMaxAge,
				WeeklyWindow: usage.DefaultWeeklyWindow,
				ShortWindow:  usage.DefaultShortWindow,
				WeeklyPeriod: usage.DefaultWeeklyPeriod,
			}
			entries = append(entries, poolEntry{pool: p, configured: false})
		}
	}

	if len(entries) == 0 {
		return QuotaStats{Unpaced: true, Pools: []PoolStats{}}, QuotaSharePair{}, nil
	}

	// The finished lanes whose measured cost prices the factory's lanes.
	var samples []usage.CostSample
	if stateRoot != "" {
		all, err := usage.ReadLaneCosts(stateRoot)
		if err != nil {
			return QuotaStats{}, QuotaSharePair{}, err
		}
		for _, s := range all {
			if !s.ClosedAt.After(untilUTC) {
				samples = append(samples, s)
			}
		}
	}

	qs := QuotaStats{
		Unpaced: false,
		Pools:   make([]PoolStats, 0, len(entries)),
	}

	var (
		usablePools   int
		factoryUsed   float64
		operatorUsed  float64
		unknown       []string
		basis         []string
		accountWide   bool
		shareSum      float64
		shareCount    int
		liveWinStart  time.Time
		hasLiveWindow bool
	)

	for _, pe := range entries {
		ps := evaluatePool(stateRoot, pe.pool, pe.configured, hostRuns, samples, sinceUTC, untilUTC)
		qs.Pools = append(qs.Pools, ps)

		if ps.Missing || ps.ResetPassed {
			continue
		}
		usablePools++
		qs.TotalUsed += ps.Used
		if ps.SplitUnknown != "" {
			unknown = append(unknown, ps.Pool+": "+ps.SplitUnknown)
		} else {
			factoryUsed += *ps.FactoryUsed
			operatorUsed += *ps.OperatorUsed
		}
		basis = append(basis, ps.Pool+": "+ps.Basis)
		if ps.AccountWide {
			accountWide = true
			if ps.WindowStart != nil && (!hasLiveWindow || ps.WindowStart.After(liveWinStart)) {
				liveWinStart = *ps.WindowStart
				hasLiveWindow = true
			}
		}
		if ps.WeeklyShare != nil {
			shareSum += *ps.WeeklyShare
			shareCount++
		}
	}

	if hasLiveWindow {
		ws := liveWinStart
		qs.WindowStart = &ws
	}

	qShare := QuotaSharePair{
		Available:   usablePools > 0,
		AccountWide: accountWide,
		TotalUsed:   qs.TotalUsed,
		Basis:       strings.Join(basis, "; "),
	}
	// One pool with an unknown split makes the host's sum unknown: a sum of the rest would
	// understate the factory.
	switch {
	case len(unknown) > 0:
		qs.SplitUnknown = strings.Join(unknown, "; ")
		qShare.SplitUnknown = qs.SplitUnknown
	case usablePools > 0:
		qs.FactoryUsed, qs.OperatorUsed = &factoryUsed, &operatorUsed
		qShare.FactoryUsed, qShare.OperatorUsed = &factoryUsed, &operatorUsed
		if qs.TotalUsed > 0 {
			factoryPct := (factoryUsed / qs.TotalUsed) * 100
			operatorPct := (operatorUsed / qs.TotalUsed) * 100
			qShare.FactoryPct, qShare.OperatorPct = &factoryPct, &operatorPct
		}
	}
	if shareCount > 0 {
		avg := (shareSum / float64(shareCount)) * 100
		opAvg := 100 - avg
		qShare.TargetFactory = &avg
		qShare.TargetOperator = &opAvg
	}
	return qs, qShare, nil
}

func evaluatePool(stateRoot string, p usage.Pool, configured bool, hostRuns []LaneRun, samples []usage.CostSample, sinceUTC, untilUTC time.Time) PoolStats {
	p = fillPoolDefaults(p)
	ps := PoolStats{
		Pool:        p.Name,
		Harness:     p.Harness,
		Window:      p.WeeklyWindow,
		ShortWindow: p.ShortWindow,
		Configured:  configured,
	}
	if configured {
		ws := p.WeeklyShare
		ps.WeeklyShare = &ws
	}

	snap, snapErr := usage.Read(stateRoot, p.Name)
	if snapErr == nil {
		if w, ok := snap.Windows[p.WeeklyWindow]; ok && w.Source != usage.CountSource {
			// Live reading (push or poll) from the harness itself.
			if !configured {
				ps.Harness = inferHarnessFromSource(p.Name, w.Source)
			}
			ps.Source = w.Source
			ps.AccountWide = true
			seen := w.SeenAt.UTC()
			resets := w.ResetsAt.UTC()
			ps.SeenAt = &seen
			ps.ResetsAt = &resets
			ps.Stale = w.Age(untilUTC) > p.MaxAge

			if !untilUTC.Before(resets) {
				ps.ResetPassed = true
				return ps
			}

			winStart := resets.Add(-p.WeeklyPeriod)
			ps.WindowStart = &winStart
			ps.Used = w.Used

			fLanes, oLanes, fHours, oHours := hostHarnessUsage(hostRuns, ps.Harness, winStart, untilUTC)
			ps.FactoryLanes = fLanes
			ps.OperatorLanes = oLanes
			ps.FactoryHours = fHours
			ps.OperatorHours = oHours

			if wb, ok := p.Windows[p.WeeklyWindow]; ok && wb.LaneHours > 0 {
				ps.Basis = laneHoursBasis(wb.LaneHours)
				ps.split(fHours / wb.LaneHours)
			} else {
				var est float64
				est, ps.Basis = laneCostEstimate(hostRuns, samples, p, ps.Harness, winStart, untilUTC)
				ps.split(est)
			}
			return ps
		}
	}

	// Count-budget fallback when configured and no live reading exists.
	if p.HasCountBudget() {
		if snapErr != nil && !errors.Is(snapErr, fs.ErrNotExist) {
			ps.Missing = true
			ps.Error = snapErr.Error()
			return ps
		}
		wb, hasWeekly := p.Windows[p.WeeklyWindow]
		if !hasWeekly || wb.LaneHours <= 0 {
			ps.Missing = true
			ps.Error = fmt.Sprintf("missing %s count budget", p.WeeklyWindow)
			return ps
		}
		counted, cerr := usage.Count(stateRoot, p, untilUTC)
		if cerr != nil {
			ps.Missing = true
			ps.Error = cerr.Error()
			return ps
		}
		ps.Source = usage.CountSource
		ps.AccountWide = false
		if cw, ok := counted[p.WeeklyWindow]; ok {
			resets := cw.ResetsAt.UTC()
			seen := cw.SeenAt.UTC()
			ps.ResetsAt = &resets
			ps.SeenAt = &seen
			winStart := resets.Add(-wb.Period)
			if !wb.UsedAt.IsZero() && !wb.UsedAt.Before(winStart) && wb.UsedAt.Before(resets) && !sinceUTC.Before(winStart) {
				// Operator correction active in the current window: honor the corrected total
				// and split out factory lane-hours.
				ps.WindowStart = &winStart
				fLanes, oLanes, fHours, oHours := hostHarnessUsage(hostRuns, ps.Harness, winStart, untilUTC)
				ps.FactoryLanes = fLanes
				ps.OperatorLanes = oLanes
				ps.FactoryHours = fHours
				ps.OperatorHours = oHours
				ps.Used = cw.Used
				ps.Basis = laneHoursBasis(wb.LaneHours)
				ps.split(fHours / wb.LaneHours)
				return ps
			}
		}

		// Standard count-budget computation over [since, until].
		ws := sinceUTC
		ps.WindowStart = &ws
		fLanes, oLanes, fHours, oHours := hostHarnessUsage(hostRuns, ps.Harness, sinceUTC, untilUTC)
		ps.FactoryLanes = fLanes
		ps.OperatorLanes = oLanes
		ps.FactoryHours = fHours
		ps.OperatorHours = oHours
		factory, operator := fHours/wb.LaneHours, oHours/wb.LaneHours
		ps.FactoryUsed, ps.OperatorUsed = &factory, &operator
		ps.Used = factory + operator
		ps.Basis = laneHoursBasis(wb.LaneHours)
		return ps
	}

	ps.Missing = true
	if snapErr != nil {
		ps.Error = snapErr.Error()
	} else {
		ps.Error = fmt.Sprintf("missing %s window", p.WeeklyWindow)
	}
	return ps
}

func fillPoolDefaults(p usage.Pool) usage.Pool {
	if p.PerLane <= 0 {
		p.PerLane = usage.DefaultPerLane
	}
	if p.MaxAge <= 0 {
		p.MaxAge = usage.DefaultMaxAge
	}
	if p.WeeklyWindow == "" {
		p.WeeklyWindow = usage.DefaultWeeklyWindow
	}
	if p.ShortWindow == "" {
		p.ShortWindow = usage.DefaultShortWindow
	}
	if p.WeeklyPeriod <= 0 {
		p.WeeklyPeriod = usage.DefaultWeeklyPeriod
	}
	return p
}

func inferHarnessFromSource(poolName, source string) string {
	switch source {
	case usage.ClaudeSource, usage.ClaudeStreamSource:
		return "claude"
	case usage.AgySource:
		return "agy"
	default:
		return poolName
	}
}

func discoverSnapshotPools(stateRoot string) []string {
	if stateRoot == "" {
		return nil
	}
	ents, err := os.ReadDir(stateRoot)
	if err != nil {
		return nil
	}
	var pools []string
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if rest, ok := strings.CutPrefix(name, "usage-"); ok {
			if pool, ok := strings.CutSuffix(rest, ".json"); ok && pool != "" {
				pools = append(pools, pool)
			}
		}
	}
	sort.Strings(pools)
	return pools
}

// hostHarnessUsage counts distinct factory and operator lane runs and active lane-hours for
// harness across the host during [from, until].
func hostHarnessUsage(runs []LaneRun, harness string, from, until time.Time) (factoryLanes, operatorLanes int, factoryHours, operatorHours float64) {
	var fDur, oDur time.Duration
	for _, r := range runs {
		if r.Harness != harness {
			continue
		}
		dur := overlapDuration(r.Intervals, from, until)
		if !runOverlapsWindow(r, from, until) {
			continue
		}
		if r.Operator {
			operatorLanes++
			oDur += dur
		} else {
			factoryLanes++
			fDur += dur
		}
	}
	return factoryLanes, operatorLanes, fDur.Hours(), oDur.Hours()
}

// splitSlack absorbs floating-point error, such as 4 lanes x 0.07 against 0.28 used.
const splitSlack = 1e-9

// split divides p.Used between the factory, estimated at est, and the operator, who has the
// rest. An estimate larger than what the account used is wrong by an unknown amount, so both
// shares stay unset rather than being clamped to fit.
func (p *PoolStats) split(est float64) {
	if math.IsNaN(est) || est > p.Used+splitSlack {
		p.SplitUnknown = fmt.Sprintf("the factory estimate (%.1f%%) is larger than the account used (%.1f%%)", est*100, p.Used*100)
		return
	}
	factory := math.Min(est, p.Used)
	operator := p.Used - factory
	p.FactoryUsed, p.OperatorUsed = &factory, &operator
}

func laneHoursBasis(hours float64) string {
	return fmt.Sprintf("lane hours against a budget of %g per window", hours)
}

// laneCostEstimate prices each factory lane of harness in [from, until] at the median weekly
// cost of finished lanes of its Size and model class, or at pool.PerLane where there are too
// few (usage.PredictWindowCost), and says how many lanes were priced which way.
func laneCostEstimate(runs []LaneRun, samples []usage.CostSample, pool usage.Pool, harness string, from, until time.Time) (float64, string) {
	var (
		sum               float64
		measured, assumed int
	)
	for _, r := range runs {
		if r.Operator || r.Harness != harness || !runOverlapsWindow(r, from, until) {
			continue
		}
		cost, ok := usage.PredictWindowCost(samples, pool, pool.WeeklyWindow, usage.CostTarget{Size: r.Size, Model: r.Model})
		sum += cost
		if ok {
			measured++
		} else {
			assumed++
		}
	}
	var parts []string
	if measured > 0 {
		parts = append(parts, fmt.Sprintf("measured median weekly cost for %d lanes", measured))
	}
	if assumed > 0 {
		parts = append(parts, fmt.Sprintf("per_lane %g for %d lanes", pool.PerLane, assumed))
	}
	if len(parts) == 0 {
		return 0, "no factory lanes"
	}
	return sum, strings.Join(parts, ", ")
}
