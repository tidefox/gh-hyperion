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

	qs := QuotaStats{
		Unpaced: false,
		Pools:   make([]PoolStats, 0, len(entries)),
	}

	var (
		usablePools   int
		accountWide   bool
		shareSum      float64
		shareCount    int
		liveWinStart  time.Time
		hasLiveWindow bool
	)

	for _, pe := range entries {
		ps := evaluatePool(stateRoot, pe.pool, pe.configured, hostRuns, sinceUTC, untilUTC)
		qs.Pools = append(qs.Pools, ps)

		if ps.Missing || ps.ResetPassed {
			continue
		}
		usablePools++
		qs.TotalUsed += ps.Used
		qs.FactoryUsed += ps.FactoryUsed
		qs.OperatorUsed += ps.OperatorUsed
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
		Available:    usablePools > 0,
		AccountWide:  accountWide,
		TotalUsed:    qs.TotalUsed,
		FactoryUsed:  qs.FactoryUsed,
		OperatorUsed: qs.OperatorUsed,
	}
	if qs.TotalUsed > 0 {
		qShare.FactoryPct = (qs.FactoryUsed / qs.TotalUsed) * 100
		qShare.OperatorPct = (qs.OperatorUsed / qs.TotalUsed) * 100
	}
	if shareCount > 0 {
		avg := (shareSum / float64(shareCount)) * 100
		opAvg := 100 - avg
		qShare.TargetFactory = &avg
		qShare.TargetOperator = &opAvg
	}
	return qs, qShare, nil
}

func evaluatePool(stateRoot string, p usage.Pool, configured bool, hostRuns []LaneRun, sinceUTC, untilUTC time.Time) PoolStats {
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

			var factoryEst float64
			if wb, ok := p.Windows[p.WeeklyWindow]; ok && wb.LaneHours > 0 {
				factoryEst = fHours / wb.LaneHours
			} else {
				factoryEst = float64(fLanes) * p.PerLane
			}
			ps.FactoryUsed = clamp(factoryEst, 0, ps.Used)
			ps.OperatorUsed = math.Max(0, ps.Used-ps.FactoryUsed)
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
				ps.FactoryUsed = clamp(fHours/wb.LaneHours, 0, ps.Used)
				ps.OperatorUsed = math.Max(0, ps.Used-ps.FactoryUsed)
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
		ps.FactoryUsed = fHours / wb.LaneHours
		ps.OperatorUsed = oHours / wb.LaneHours
		ps.Used = ps.FactoryUsed + ps.OperatorUsed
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
	case usage.ClaudeSource:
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
		overlaps := dur > 0 || (!r.ClaimedAt.IsZero() && !r.ClaimedAt.Before(from) && !r.ClaimedAt.After(until))
		if !overlaps {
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

func clamp(v, lo, hi float64) float64 {
	if math.IsNaN(v) || v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
