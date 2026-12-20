package usage

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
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
	// GateWindowPace is the pace line on the short window, when a pool's gradual mode governs
	// it (ADR 0026).
	GateWindowPace GateKind = "window pace"
	// GateRace, GateOff and GateSchedule are the ADR 0026 refusals of race mode (target
	// reached), off mode, and a pool outside its working hours.
	GateRace     GateKind = "race target"
	GateOff      GateKind = "off"
	GateSchedule GateKind = "schedule"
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

	// Shadow is set for a pool in shadow mode (ADR 0026). Allowed is then always true: the
	// gates ran, and Verdict and ShadowReason say what they decided. Windows still carry
	// each gate's own verdict, and Reason the refusal that was not enforced.
	Shadow       bool   `json:"shadow,omitempty"`
	Verdict      string `json:"verdict,omitempty"`
	ShadowReason string `json:"shadow_reason,omitempty"`
	// ShadowErr is why the decision could not be journaled. It never refuses the claim.
	ShadowErr error `json:"-"`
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
	return checkHarness(stateRoot, cfg, harness, running, CostTarget{}, now)
}

// CheckHarnessFor is like CheckHarness, using the journal's median per-lane cost for each
// pool window matching target's Size and model class (at least MinCostSamples finished lanes),
// falling back to the pool's host per_lane setting and then DefaultPerLane (0.07).
//
// A pool in shadow mode is checked like any other but admits the claim, and the decision is
// journaled (see RecordShadow). CheckHarness, which only asks, journals nothing.
func CheckHarnessFor(stateRoot string, cfg Config, harness string, running int, target CostTarget, now time.Time) ([]PoolCheck, error) {
	checks, err := checkHarness(stateRoot, cfg, harness, running, target, now)
	for i := range checks {
		if checks[i].Shadow {
			checks[i].ShadowErr = RecordShadow(stateRoot, checks[i], target, now)
		}
	}
	return checks, err
}

func checkHarness(stateRoot string, cfg Config, harness string, running int, target CostTarget, now time.Time) ([]PoolCheck, error) {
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
	return applyShadow(checkPoolFor(stateRoot, pool, running, target, now))
}

func checkPoolFor(stateRoot string, pool Pool, running int, target CostTarget, now time.Time) PoolCheck {
	// A timed override replaces the configured mode until it lapses. One that cannot be read
	// refuses the claim: the operator's stop must not be lost to a damaged file.
	pool, _, _, oerr := PoolInForce(stateRoot, pool, now)
	pool = pool.withDefaults()
	if running < 0 {
		running = 0
	}
	weeklyPerLane, shortPerLane, perr := PredictPerLane(stateRoot, pool, target)
	detail := ""
	if perr != nil {
		detail = fmt.Sprintf("unreadable usage journal: %v", perr)
	}
	if oerr != nil {
		perr = oerr
		detail = fmt.Sprintf("unreadable pace override: %v", oerr)
	}
	if perr != nil {
		cost := pool.PerLane * float64(running+1)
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
	return applyShadow(checkSnapshotWithPerLane(snap, pool, running, pool.PerLane, pool.PerLane, now))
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

	// The pool's mode governs one period; the other keeps its ADR 0013 gate.
	gov := &weekly
	if pool.Window == WindowShort {
		gov = &short
	}
	switch pool.Mode {
	case ModeGradual:
		if pool.Window == WindowShort {
			short = checkPace(snap, pool, paceSpec{
				window: pool.ShortWindow, gate: GateWindowPace, period: shortPeriod(pool), share: pool.Target, mode: ModeGradual,
			}, shortPerLane, shortCost, now)
		}
	case ModeRace:
		*gov = raceCheck(*gov, pool)
	case ModeOff:
		*gov = offCheck(*gov, pool)
	default:
		*gov = modeRefusal(*gov, pool, GateOff, fmt.Sprintf("unknown mode %q (claims refused)", pool.Mode))
	}
	scheduleClosed := false
	if open, err := pool.Schedule.Open(now); err != nil || !open {
		scheduleClosed = true
		detail := fmt.Sprintf("outside schedule %s (now %s)", pool.Schedule, now.Format("Mon 15:04 MST"))
		if err != nil {
			detail = fmt.Sprintf("invalid schedule: %v (claims refused)", err)
		}
		*gov = modeRefusal(*gov, pool, GateSchedule, detail)
	}
	windows := []WindowCheck{weekly, short}
	if scheduleClosed && pool.Window == WindowShort {
		// The refusal that names the schedule comes first.
		windows = []WindowCheck{short, weekly}
	}
	res := PoolCheck{
		Pool:    pool,
		Running: running,
		Cost:    weeklyCost,
		Allowed: windows[0].Allowed && windows[1].Allowed,
		Windows: windows,
	}
	for _, w := range windows {
		if !w.Allowed {
			res.Reason = w.Reason
			break
		}
	}
	return res
}

// Shadow verdicts and the journal entry that records one (ADR 0026).
const (
	VerdictWouldAllow  = "would_allow"
	VerdictWouldRefuse = "would_refuse"
	// KindPace is the journal kind of a pacing decision.
	KindPace = "pace"
	// ShadowHostProject and ShadowHostItem name the host journal that takes a shadow decision
	// when the claim names no item of its own.
	ShadowHostProject = "host"
	ShadowHostItem    = "pace"
)

// applyShadow turns the decision of a pool in shadow mode into an admission: the gates have
// run and c keeps what they found, but the claim is allowed. A pool not in shadow mode comes
// back unchanged.
func applyShadow(c PoolCheck) PoolCheck {
	if !c.Pool.Shadow {
		return c
	}
	c.Shadow = true
	if c.Allowed {
		c.Verdict = VerdictWouldAllow
		parts := make([]string, 0, len(c.Windows))
		for _, w := range c.Windows {
			parts = append(parts, fmt.Sprintf("%s (%s): %s used + %s cost within %s", w.Window, w.Gate, pct(w.Used), pct(w.Cost), pct(w.Limit)))
		}
		c.ShadowReason = fmt.Sprintf("pool %s: %s", c.Pool.Name, strings.Join(parts, "; "))
		return c
	}
	c.Verdict = VerdictWouldRefuse
	c.ShadowReason = c.Reason
	c.Allowed = true
	return c
}

// RecordShadow appends c, the decision of a pool in shadow mode, to the journal of the item
// in target (the host journal when target names none) as a pace entry: pool, mode, verdict,
// reason and the figures of each window. It records nothing for a pool not in shadow mode.
func RecordShadow(stateRoot string, c PoolCheck, target CostTarget, now time.Time) error {
	if !c.Shadow {
		return nil
	}
	project, item := target.Project, target.Item
	if project == "" || item == "" {
		project, item = ShadowHostProject, ShadowHostItem
	}
	windows := make([]map[string]any, 0, len(c.Windows))
	for _, w := range c.Windows {
		windows = append(windows, map[string]any{
			"window":  w.Window,
			"gate":    string(w.Gate),
			"allowed": w.Allowed,
			"used":    w.Used,
			"cost":    w.Cost,
			"limit":   w.Limit,
			"missing": w.Missing,
			"stale":   w.Stale,
		})
	}
	jr := &journal.Journal{Root: stateRoot, Now: func() time.Time { return now }}
	_, err := jr.Append(project, item, KindPace, map[string]any{
		"pool":    c.Pool.Name,
		"harness": c.Pool.Harness,
		"mode":    c.Pool.Mode,
		"window":  c.Pool.Window,
		"shadow":  true,
		"verdict": c.Verdict,
		"reason":  c.ShadowReason,
		"running": c.Running,
		"cost":    c.Cost,
		"windows": windows,
	})
	return err
}

// shortPeriod is the length of the short window: its configured count budget's period when
// there is one, else the default.
func shortPeriod(pool Pool) time.Duration {
	if wb, ok := pool.Windows[pool.ShortWindow]; ok && wb.Period > 0 {
		return wb.Period
	}
	return DefaultShortPeriod
}

func pct(v float64) string { return fmt.Sprintf("%.1f%%", v*100) }

// modeRefusal turns base into a refusal under gate. It keeps base's numbers (used, cost, the
// reset) and drops its missing and stale flags: the mode, not the reading, is the reason.
func modeRefusal(base WindowCheck, pool Pool, gate GateKind, detail string) WindowCheck {
	c := base
	c.Gate = gate
	c.Allowed = false
	c.Missing = false
	c.Stale = false
	c.Limit = pool.Target
	used := "no reading"
	if !base.Missing {
		used = pct(base.Used) + " used"
	}
	c.Reason = fmt.Sprintf("pool %s: %s (%s): mode %s: %s; %s, %s target",
		pool.Name, base.Window, gate, pool.Mode, detail, used, pct(pool.Target))
	return c
}

// offCheck refuses every claim, whatever the reading says.
func offCheck(base WindowCheck, pool Pool) WindowCheck {
	return modeRefusal(base, pool, GateOff, "no claims from this pool")
}

// raceCheck admits a claim while used plus the in-flight estimate (cost: the running lanes
// and this item) stays within the pool's target, and refuses after. A missing or stale
// reading stays the refusal base already gave.
func raceCheck(base WindowCheck, pool Pool) WindowCheck {
	if base.Missing || base.Stale {
		return base
	}
	c := base
	c.Gate = GateRace
	c.Limit = pool.Target
	if c.Used+c.Cost <= pool.Target+gateEps {
		c.Allowed = true
		c.Reason = ""
		return c
	}
	c.Allowed = false
	resetText := "resets " + c.ResetsAt.Format(time.RFC3339)
	if c.ResetPassed {
		resetText = "reset passed"
	}
	c.Reason = fmt.Sprintf("pool %s: %s (%s): mode race: %s used + %s cost (%s) exceeds %s target (%s)",
		pool.Name, c.Window, GateRace, pct(c.Used), pct(c.Cost), pct(c.Used+c.Cost), pct(pool.Target), resetText)
	return c
}

// paceSpec names the window a pace line is drawn on.
type paceSpec struct {
	window string
	gate   GateKind
	period time.Duration
	share  float64
	// mode, when set, is named in the refusal; the non-governed period passes "".
	mode string
}

func checkWeekly(snap Snapshot, pool Pool, perLane, cost float64, now time.Time) WindowCheck {
	spec := paceSpec{window: pool.WeeklyWindow, gate: GateWeeklyPace, period: pool.WeeklyPeriod, share: pool.WeeklyShare}
	if pool.Window == WindowWeekly {
		spec.share = pool.Target
		if pool.Mode == ModeGradual {
			spec.mode = ModeGradual
		}
	}
	return checkPace(snap, pool, spec, perLane, cost, now)
}

// checkPace is the ADR 0013 pace line: used plus cost must stay within share of the quota
// times how far through the period now is. In ADR 0026 it is gradual mode's gate.
func checkPace(snap Snapshot, pool Pool, spec paceSpec, perLane, cost float64, now time.Time) WindowCheck {
	c := WindowCheck{
		Pool:    pool.Name,
		Window:  spec.window,
		Gate:    spec.gate,
		PerLane: perLane,
		Cost:    cost,
	}
	w, ok := snap.Windows[spec.window]
	if !ok {
		c.Missing = true
		c.Reason = fmt.Sprintf("pool %s: %s (%s): missing reading", pool.Name, spec.window, spec.gate)
		return c
	}
	age := w.Age(now)
	c.Age = age
	elapsed, nextReset, resetPassed := weeklyElapsed(w.ResetsAt, now, spec.period)
	c.Elapsed = elapsed
	c.ResetsAt = nextReset
	c.ResetPassed = resetPassed
	c.Limit = spec.share * elapsed
	if !resetPassed && age > pool.MaxAge {
		c.Stale = true
		c.Used = w.Used
		c.Reason = fmt.Sprintf("pool %s: %s (%s): stale reading (%s old, max_age %s; resets %s)",
			pool.Name, spec.window, spec.gate, shortDuration(age), shortDuration(pool.MaxAge), nextReset.Format(time.RFC3339))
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
	modeText := ""
	if spec.mode != "" {
		modeText = "mode " + spec.mode + ": "
	}
	c.Reason = fmt.Sprintf("pool %s: %s (%s): %s%.1f%% used + %.1f%% cost (%.1f%%) exceeds %.1f%% pace (resets %s)",
		pool.Name, spec.window, spec.gate, modeText, used*100, cost*100, (used+cost)*100, c.Limit*100, nextReset.Format(time.RFC3339))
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
