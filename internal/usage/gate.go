package usage

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"
)

// gateEps avoids IEEE-754 representation artifacts at exact gate boundaries (for example,
// 0.28 + 0.07 == 0.70 * 0.50 or 0.63 + 0.07 == 1 - 0.30).
const gateEps = 1e-9

// GateKind names which ADR 0013 quota gate evaluated a window.
type GateKind string

const (
	GateWeeklyPace    GateKind = "weekly pace"
	GateWindowReserve GateKind = "window reserve"
	GateLargeQuota    GateKind = "large quota threshold"
)

// WindowCheck is the evaluation of one quota window of a pool against its gate.
type WindowCheck struct {
	Pool        string        `json:"pool"`
	Window      string        `json:"window"`
	Gate        GateKind      `json:"gate"`
	Allowed     bool          `json:"allowed"`
	Reason      string        `json:"reason,omitempty"`
	Missing     bool          `json:"missing,omitempty"`
	Stale       bool          `json:"stale,omitempty"`
	ResetPassed bool          `json:"reset_passed,omitempty"`
	Used        float64       `json:"used"`
	PerLane     float64       `json:"per_lane,omitempty"`
	Cost        float64       `json:"cost"`
	Limit       float64       `json:"limit"`
	Elapsed     float64       `json:"elapsed,omitempty"`
	ResetsAt    time.Time     `json:"resets_at,omitempty"`
	Age         time.Duration `json:"age,omitempty"`
}

// PoolCheck is the evaluation of all gates on one pool (weekly pace first, then window reserve).
type PoolCheck struct {
	Pool    Pool          `json:"pool"`
	Running int           `json:"running"`
	Cost    float64       `json:"cost"`
	Allowed bool          `json:"allowed"`
	Windows []WindowCheck `json:"windows"`
	Reason  string        `json:"reason,omitempty"`
	Err     error         `json:"-"`
}

// RefusalError is returned when a quota gate refuses a claim. Its message names the pool,
// the window and the gate.
type RefusalError struct {
	Pool   string
	Window string
	Gate   GateKind
	Check  WindowCheck
	Err    error
}

func (e *RefusalError) Error() string { return e.Check.Reason }
func (e *RefusalError) Unwrap() error { return e.Err }

// Refusal returns a *RefusalError for the first failing window of c, or nil when Allowed.
func (c PoolCheck) Refusal() *RefusalError {
	if c.Allowed {
		return nil
	}
	for _, w := range c.Windows {
		if !w.Allowed {
			return &RefusalError{
				Pool:   c.Pool.Name,
				Window: w.Window,
				Gate:   w.Gate,
				Check:  w,
				Err:    c.Err,
			}
		}
	}
	return &RefusalError{
		Pool:  c.Pool.Name,
		Check: WindowCheck{Pool: c.Pool.Name, Reason: c.Reason},
		Err:   c.Err,
	}
}

// CheckHarness checks every pool configured for harness against its snapshot under stateRoot.
// When no pool is configured for harness, it returns nil, nil (unpaced). When any pool
// refuses, it returns every checked pool and a *RefusalError for the first failing gate.
func CheckHarness(stateRoot string, cfg Config, harness string, running int, now time.Time) ([]PoolCheck, error) {
	return CheckHarnessFor(stateRoot, cfg, harness, running, CostTarget{}, now)
}

// CheckHarnessFor is like CheckHarness, using the journal's median per-lane cost for each
// pool window matching target's Size and model class (at least MinCostSamples finished lanes),
// falling back to the pool's host per_lane setting and then DefaultPerLane (0.07).
func CheckHarnessFor(stateRoot string, cfg Config, harness string, running int, target CostTarget, now time.Time) ([]PoolCheck, error) {
	pools := cfg.PoolsForHarness(harness)
	if len(pools) == 0 {
		return nil, nil
	}
	checks := make([]PoolCheck, 0, len(pools))
	var firstErr error
	for _, p := range pools {
		c := CheckPoolFor(stateRoot, p, running, target, now)
		checks = append(checks, c)
		if !c.Allowed && firstErr == nil {
			firstErr = c.Refusal()
		}
	}
	return checks, firstErr
}

// CheckLargeQuota reports whether any evaluated window in checks has remaining quota
// (1 - used) strictly below minRemaining (a fraction in (0, 1]). When minRemaining <= 0 or
// len(checks) == 0, it returns nil. Missing or stale readings fail closed with a refusal.
func CheckLargeQuota(checks []PoolCheck, minRemaining float64) *RefusalError {
	if minRemaining <= 0 || len(checks) == 0 {
		return nil
	}
	for _, c := range checks {
		for _, w := range c.Windows {
			if w.Missing || w.Stale {
				chk := w
				chk.Gate = GateLargeQuota
				chk.Allowed = false
				return &RefusalError{
					Pool:   c.Pool.Name,
					Window: w.Window,
					Gate:   GateLargeQuota,
					Check:  chk,
					Err:    c.Err,
				}
			}
			remaining := 1 - w.Used
			if remaining+gateEps < minRemaining {
				resetText := "reset passed"
				if !w.ResetPassed && !w.ResetsAt.IsZero() {
					resetText = "resets " + w.ResetsAt.UTC().Format(time.RFC3339)
				}
				chk := w
				chk.Gate = GateLargeQuota
				chk.Allowed = false
				chk.Limit = 1 - minRemaining
				chk.Reason = fmt.Sprintf("pool %s: %s (%s): %.1f%% remaining is below %.1f%% floor for large claims (%s)",
					c.Pool.Name, w.Window, GateLargeQuota, remaining*100, minRemaining*100, resetText)
				return &RefusalError{
					Pool:   c.Pool.Name,
					Window: w.Window,
					Gate:   GateLargeQuota,
					Check:  chk,
				}
			}
		}
	}
	return nil
}

// CheckPool reads pool's snapshot under stateRoot and evaluates both ADR 0013 gates against
// it. For a pool with count budgets and no registered push or poll source for its harness, it
// first fills count windows from the host's journals (never overwriting a push or poll
// reading). A missing, unreadable or damaged snapshot or journal refuses both gates and never
// counts as plenty.
func CheckPool(stateRoot string, pool Pool, running int, now time.Time) PoolCheck {
	return CheckPoolFor(stateRoot, pool, running, CostTarget{}, now)
}

// CheckPoolFor is like CheckPool, using the predicted per-lane cost from the host's finished
// lane journals under stateRoot for target's Size and model class (at least MinCostSamples
// lanes), else pool.PerLane (host setting), else DefaultPerLane (0.07).
func CheckPoolFor(stateRoot string, pool Pool, running int, target CostTarget, now time.Time) PoolCheck {
	pool = pool.withDefaults()
	if running < 0 {
		running = 0
	}
	weeklyPerLane, shortPerLane, perr := PredictPerLane(stateRoot, pool, target)
	if perr != nil {
		cost := pool.PerLane * float64(running+1)
		detail := fmt.Sprintf("unreadable usage journal: %v", perr)
		weekly := WindowCheck{
			Pool:    pool.Name,
			Window:  pool.WeeklyWindow,
			Gate:    GateWeeklyPace,
			Missing: true,
			PerLane: pool.PerLane,
			Cost:    cost,
			Reason:  fmt.Sprintf("pool %s: %s (%s): %s", pool.Name, pool.WeeklyWindow, GateWeeklyPace, detail),
		}
		short := WindowCheck{
			Pool:    pool.Name,
			Window:  pool.ShortWindow,
			Gate:    GateWindowReserve,
			Missing: true,
			PerLane: pool.PerLane,
			Cost:    cost,
			Limit:   1 - pool.WindowReserve,
			Reason:  fmt.Sprintf("pool %s: %s (%s): %s", pool.Name, pool.ShortWindow, GateWindowReserve, detail),
		}
		return PoolCheck{
			Pool:    pool,
			Running: running,
			Cost:    cost,
			Allowed: false,
			Windows: []WindowCheck{weekly, short},
			Reason:  weekly.Reason,
			Err:     perr,
		}
	}
	weeklyCost := weeklyPerLane * float64(running+1)
	shortCost := shortPerLane * float64(running+1)
	var (
		snap Snapshot
		err  error
	)
	if pool.HasCountBudget() {
		if _, live := LiveSourceFor(pool.Harness); !live {
			snap, err = RecordCount(stateRoot, pool, now)
		} else {
			snap, err = Read(stateRoot, pool.Name)
		}
	} else {
		snap, err = Read(stateRoot, pool.Name)
	}
	if err != nil {
		detail := fmt.Sprintf("unreadable usage snapshot: %v", err)
		if errors.Is(err, fs.ErrNotExist) {
			detail = "missing usage snapshot"
		}
		weekly := WindowCheck{
			Pool:    pool.Name,
			Window:  pool.WeeklyWindow,
			Gate:    GateWeeklyPace,
			Missing: true,
			PerLane: weeklyPerLane,
			Cost:    weeklyCost,
			Reason:  fmt.Sprintf("pool %s: %s (%s): %s", pool.Name, pool.WeeklyWindow, GateWeeklyPace, detail),
		}
		short := WindowCheck{
			Pool:    pool.Name,
			Window:  pool.ShortWindow,
			Gate:    GateWindowReserve,
			Missing: true,
			PerLane: shortPerLane,
			Cost:    shortCost,
			Limit:   1 - pool.WindowReserve,
			Reason:  fmt.Sprintf("pool %s: %s (%s): %s", pool.Name, pool.ShortWindow, GateWindowReserve, detail),
		}
		return PoolCheck{
			Pool:    pool,
			Running: running,
			Cost:    weeklyCost,
			Allowed: false,
			Windows: []WindowCheck{weekly, short},
			Reason:  weekly.Reason,
			Err:     err,
		}
	}
	return checkSnapshotWithPerLane(snap, pool, running, weeklyPerLane, shortPerLane, now)
}

// CheckSnapshot evaluates pool's weekly pace gate and window reserve gate against an already
// read snapshot at now. Weekly pace is evaluated first.
func CheckSnapshot(snap Snapshot, pool Pool, running int, now time.Time) PoolCheck {
	pool = pool.withDefaults()
	return checkSnapshotWithPerLane(snap, pool, running, pool.PerLane, pool.PerLane, now)
}

func checkSnapshotWithPerLane(snap Snapshot, pool Pool, running int, weeklyPerLane, shortPerLane float64, now time.Time) PoolCheck {
	pool = pool.withDefaults()
	if running < 0 {
		running = 0
	}
	weeklyCost := weeklyPerLane * float64(running+1)
	shortCost := shortPerLane * float64(running+1)
	weekly := checkWeekly(snap, pool, weeklyPerLane, weeklyCost, now)
	short := checkWindowReserve(snap, pool, shortPerLane, shortCost, now)
	res := PoolCheck{
		Pool:    pool,
		Running: running,
		Cost:    weeklyCost,
		Allowed: weekly.Allowed && short.Allowed,
		Windows: []WindowCheck{weekly, short},
	}
	if !weekly.Allowed {
		res.Reason = weekly.Reason
	} else if !short.Allowed {
		res.Reason = short.Reason
	}
	return res
}

func checkWeekly(snap Snapshot, pool Pool, perLane, cost float64, now time.Time) WindowCheck {
	c := WindowCheck{
		Pool:    pool.Name,
		Window:  pool.WeeklyWindow,
		Gate:    GateWeeklyPace,
		PerLane: perLane,
		Cost:    cost,
	}
	w, ok := snap.Windows[pool.WeeklyWindow]
	if !ok {
		c.Missing = true
		c.Reason = fmt.Sprintf("pool %s: %s (%s): missing reading", pool.Name, pool.WeeklyWindow, GateWeeklyPace)
		return c
	}
	age := w.Age(now)
	c.Age = age
	elapsed, nextReset, resetPassed := weeklyElapsed(w.ResetsAt, now, pool.WeeklyPeriod)
	c.Elapsed = elapsed
	c.ResetsAt = nextReset
	c.ResetPassed = resetPassed
	c.Limit = pool.WeeklyShare * elapsed
	if !resetPassed && age > pool.MaxAge {
		c.Stale = true
		c.Used = w.Used
		c.Reason = fmt.Sprintf("pool %s: %s (%s): stale reading (%s old, max_age %s; resets %s)",
			pool.Name, pool.WeeklyWindow, GateWeeklyPace, shortDuration(age), shortDuration(pool.MaxAge), nextReset.Format(time.RFC3339))
		return c
	}
	used := w.Used
	if resetPassed {
		used = 0
	}
	c.Used = used
	if used+cost <= c.Limit+gateEps {
		c.Allowed = true
		return c
	}
	c.Reason = fmt.Sprintf("pool %s: %s (%s): %.1f%% used + %.1f%% cost (%.1f%%) exceeds %.1f%% pace (resets %s)",
		pool.Name, pool.WeeklyWindow, GateWeeklyPace, used*100, cost*100, (used+cost)*100, c.Limit*100, nextReset.Format(time.RFC3339))
	return c
}

func checkWindowReserve(snap Snapshot, pool Pool, perLane, cost float64, now time.Time) WindowCheck {
	limit := 1 - pool.WindowReserve
	c := WindowCheck{
		Pool:    pool.Name,
		Window:  pool.ShortWindow,
		Gate:    GateWindowReserve,
		PerLane: perLane,
		Cost:    cost,
		Limit:   limit,
	}
	w, ok := snap.Windows[pool.ShortWindow]
	if !ok {
		c.Missing = true
		c.Reason = fmt.Sprintf("pool %s: %s (%s): missing reading", pool.Name, pool.ShortWindow, GateWindowReserve)
		return c
	}
	age := w.Age(now)
	c.Age = age
	c.ResetsAt = w.ResetsAt.UTC()
	resetPassed := !now.Before(w.ResetsAt)
	c.ResetPassed = resetPassed
	if !resetPassed && age > pool.MaxAge {
		c.Stale = true
		c.Used = w.Used
		c.Reason = fmt.Sprintf("pool %s: %s (%s): stale reading (%s old, max_age %s; resets %s)",
			pool.Name, pool.ShortWindow, GateWindowReserve, shortDuration(age), shortDuration(pool.MaxAge), c.ResetsAt.Format(time.RFC3339))
		return c
	}
	used := w.Used
	if resetPassed {
		used = 0
	}
	c.Used = used
	if used+cost <= limit+gateEps {
		c.Allowed = true
		return c
	}
	resetText := "resets " + c.ResetsAt.Format(time.RFC3339)
	if resetPassed {
		resetText = "reset passed"
	}
	c.Reason = fmt.Sprintf("pool %s: %s (%s): %.1f%% used + %.1f%% cost (%.1f%%) exceeds %.1f%% limit (%.1f%% reserve; %s)",
		pool.Name, pool.ShortWindow, GateWindowReserve, used*100, cost*100, (used+cost)*100, limit*100, pool.WindowReserve*100, resetText)
	return c
}

// weeklyElapsed returns how far through the current weekly period now is (0 to 1), the
// next reset time in UTC, and whether the snapshot's own reset time has already passed.
// When now is past resetsAt, the weekly boundary repeats every period so elapsed starts
// again from 0 at the new week rather than staying at 1.
func weeklyElapsed(resetsAt, now time.Time, period time.Duration) (elapsed float64, nextReset time.Time, resetPassed bool) {
	if !now.Before(resetsAt) {
		since := now.Sub(resetsAt) % period
		return float64(since) / float64(period), now.Add(period - since).UTC(), true
	}
	rem := resetsAt.Sub(now)
	if rem >= period {
		return 0, resetsAt.UTC(), false
	}
	return 1 - float64(rem)/float64(period), resetsAt.UTC(), false
}

// shortDuration formats d without trailing zero seconds when it is at least a minute.
func shortDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return d.Round(time.Second).String()
	}
	s := d.Round(time.Minute).String()
	return strings.TrimSuffix(s, "0s")
}
