package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const (
	// MinCostSamples is the minimum number of finished lanes of a pool, Size and model class
	// required before their median replaces the host per_lane setting (or DefaultPerLane).
	MinCostSamples = 3

	// MaxCostSamples bounds the rolling window of recent finished lanes contributing to the
	// median predicted cost, so predictions adapt as costs shift over time.
	MaxCostSamples = 10

	// resetJitter tolerates small clock or rounding drift in resets_at within the same active
	// window while treating any shift larger than a minute as a window reset.
	resetJitter = time.Minute
)

// LaneOutcome summarizes what happened during a finished lane for quota cost attribution.
type LaneOutcome struct {
	Merged     bool `json:"merged"`
	CIAttempts int  `json:"ci_attempts"`
	Wakes      int  `json:"wakes"`
}

// LaneCost is the measured quota cost of one finished lane: the drop in remaining quota
// (rise in Used) for each window between its claim snapshot and its lane-done snapshot,
// with the pool, harness, model, model class, board Size and outcome. A window that reset
// during the lane is omitted from Windows.
//
// Windows is always an estimate, and is what the quota gate predicts from. A headless lane's
// cost is measured besides: Source is CostTurns and Turns holds the sum of its turns.
type LaneCost struct {
	Pool       string             `json:"pool"`
	Harness    string             `json:"harness,omitempty"`
	Model      string             `json:"model,omitempty"`
	ModelClass string             `json:"model_class,omitempty"`
	Size       string             `json:"size,omitempty"`
	Effort     string             `json:"effort,omitempty"` // the effort level on the claim; "" when it had none
	Windows    map[string]float64 `json:"windows,omitempty"`
	Outcome    LaneOutcome        `json:"outcome"`
	Source     string             `json:"source,omitempty"` // CostEstimate or CostTurns
	Turns      *TurnCost          `json:"turns,omitempty"`
}

// CostTarget identifies the Size and model class bucket whose predicted per-lane cost is
// queried for quota gating (docs/adr/0013-subscription-pacing.md).
type CostTarget struct {
	Size       string
	Model      string
	ModelClass string
	// Project and Item name the journal that records a shadow pool's decision for this
	// claim. Both empty, it goes to the host journal (ShadowHostProject, ShadowHostItem).
	Project string
	Item    string
}

func (t CostTarget) class() string {
	if c := strings.TrimSpace(t.ModelClass); c != "" {
		return ModelClass(c)
	}
	return ModelClass(t.Model)
}

// CostSample is one finished lane's recorded cost read from a host journal.
type CostSample struct {
	Project  string
	Item     string
	ClosedAt time.Time
	Cost     LaneCost
}

// ModelClass normalizes a model name into its model class by lowercasing, stripping trailing
// effort tokens (low, medium, high, ...) and dropping purely numeric version/date tokens so
// releases and effort levels of one model family share a cost bucket (for example,
// "claude-sonnet-5-5-high" -> "claude-sonnet", "gemini-4-neon-high" -> "gemini-neon").
func ModelClass(model string) string {
	tokens := normTokens(model)
	if len(tokens) == 0 {
		return ""
	}
	tokens = stripEffort(tokens)
	out := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if !isAllDigits(tok) {
			out = append(out, tok)
		}
	}
	if len(out) == 0 {
		return strings.Join(tokens, "-")
	}
	return strings.Join(out, "-")
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// SnapshotFromField decodes a Snapshot stored in a journal entry's Fields map (such as
// Fields["usage"]) and validates it.
func SnapshotFromField(raw any) (Snapshot, bool) {
	if raw == nil {
		return Snapshot{}, false
	}
	var snap Snapshot
	switch v := raw.(type) {
	case Snapshot:
		snap = v
	case *Snapshot:
		if v == nil {
			return Snapshot{}, false
		}
		snap = *v
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return Snapshot{}, false
		}
		if err := json.Unmarshal(b, &snap); err != nil {
			return Snapshot{}, false
		}
	}
	if err := snap.validate(); err != nil {
		return Snapshot{}, false
	}
	return snap, true
}

// LaneCostFromField decodes a LaneCost stored in a journal entry's Fields map (such as
// Fields["cost"]).
func LaneCostFromField(raw any) (LaneCost, bool) {
	if raw == nil {
		return LaneCost{}, false
	}
	var lc LaneCost
	switch v := raw.(type) {
	case LaneCost:
		lc = v
	case *LaneCost:
		if v == nil {
			return LaneCost{}, false
		}
		lc = *v
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return LaneCost{}, false
		}
		if err := json.Unmarshal(b, &lc); err != nil {
			return LaneCost{}, false
		}
	}
	// A headless lane on a host with no pool still has its measured cost.
	if strings.TrimSpace(lc.Pool) == "" && lc.Turns == nil {
		return LaneCost{}, false
	}
	return lc, true
}

// LaneOutcomeFromJournal counts CI attempts and wakes in the lane's current run (the entries
// after its latest claim). Each push entry counts as a CI attempt, as does any ci_seen entry
// for a commit not already pushed; each wake and review_wake counts as a wake (usage-limit
// parks and resumes are not wakes).
func LaneOutcomeFromJournal(entries []journal.Entry, merged bool) LaneOutcome {
	start := -1
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Kind == lanerec.KindClaim {
			start = i
			break
		}
	}
	run := entries
	if start >= 0 {
		run = entries[start+1:]
	}
	out := LaneOutcome{Merged: merged}
	seenSHAs := map[string]bool{}
	for _, e := range run {
		switch e.Kind {
		case lanerec.KindPush:
			out.CIAttempts++
			if sha := stringField(e.Fields, "sha"); sha != "" {
				seenSHAs[sha] = true
			}
		case lanerec.KindCISeen:
			sha := stringField(e.Fields, "sha")
			if sha == "" || !seenSHAs[sha] {
				out.CIAttempts++
				if sha != "" {
					seenSHAs[sha] = true
				}
			}
		case lanerec.KindWake, lanerec.KindReviewWake:
			out.Wakes++
		}
	}
	return out
}

// MeasureLaneCost computes a lane's quota cost from its claim snapshot (start) and its
// lane-done snapshot (end). For each window present in both snapshots of the same pool, the
// cost is the rise in Used (equivalently, the drop in remaining quota). A window that reset
// during the lane, whose usage dropped, whose end snapshot predates the start snapshot, or
// that was never refreshed between claim and done records no cost.
func MeasureLaneCost(start, end Snapshot, harness, model, size string, outcome LaneOutcome) (LaneCost, bool) {
	if start.Pool == "" || end.Pool == "" || start.Pool != end.Pool {
		return LaneCost{}, false
	}
	if len(start.Windows) == 0 || len(end.Windows) == 0 {
		return LaneCost{}, false
	}
	windows := make(map[string]float64, len(start.Windows))
	for name, sw := range start.Windows {
		ew, ok := end.Windows[name]
		if !ok {
			continue
		}
		if sw.Validate() != nil || ew.Validate() != nil {
			continue
		}
		if ew.SeenAt.Before(sw.SeenAt) {
			continue
		}
		if windowReset(sw, ew) {
			continue
		}
		if sameReading(sw, ew) {
			continue
		}
		delta := ew.Used - sw.Used
		if delta < -gateEps {
			continue
		}
		if delta < 0 {
			delta = 0
		}
		windows[name] = roundCost(delta)
	}
	lc := LaneCost{
		Pool:       end.Pool,
		Harness:    strings.TrimSpace(harness),
		Model:      strings.TrimSpace(model),
		ModelClass: ModelClass(model),
		Size:       strings.TrimSpace(size),
		Outcome:    outcome,
		Source:     CostEstimate,
	}
	if len(windows) > 0 {
		lc.Windows = windows
	}
	return lc, true
}

func windowReset(start, end Window) bool {
	if start.ResetsAt.IsZero() || end.ResetsAt.IsZero() {
		return true
	}
	if !end.SeenAt.Before(start.ResetsAt) {
		return true
	}
	diff := end.ResetsAt.Sub(start.ResetsAt)
	if diff < 0 {
		diff = -diff
	}
	return diff > resetJitter
}

func sameReading(start, end Window) bool {
	return end.SeenAt.Equal(start.SeenAt) &&
		end.Used == start.Used &&
		end.ResetsAt.Equal(start.ResetsAt) &&
		end.Source == start.Source
}

func roundCost(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

// ReadLaneCosts reads finished lane cost records from every project's item journals under
// stateRoot, sorted oldest to newest by close time. A missing stateRoot returns (nil, nil);
// a damaged journal returns an error so callers fail closed. Forced closes and open or
// aborted claims are excluded.
func ReadLaneCosts(stateRoot string) ([]CostSample, error) {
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
	var out []CostSample
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		project := e.Name()
		items, err := jr.Items(project)
		if err != nil {
			return nil, fmt.Errorf("usage: %w", err)
		}
		for _, item := range items {
			entries, err := jr.Read(project, item)
			if err != nil {
				return nil, fmt.Errorf("usage: %w", err)
			}
			out = append(out, itemLaneCosts(project, item, entries)...)
		}
	}
	sortCostSamples(out)
	return out, nil
}

func itemLaneCosts(project, item string, entries []journal.Entry) []CostSample {
	var (
		out   []CostSample
		claim *journal.Entry
		run   []journal.Entry
	)
	for i := range entries {
		e := entries[i]
		switch e.Kind {
		case lanerec.KindClaim:
			c := e
			claim = &c
			run = run[:0]
		case lanerec.KindClaimAborted:
			claim = nil
			run = run[:0]
		case lanerec.KindClose:
			if forced, _ := e.Fields["forced"].(bool); forced {
				claim = nil
				run = run[:0]
				continue
			}
			lc, ok := closeEntryCost(claim, run, e)
			if ok {
				out = append(out, CostSample{
					Project:  project,
					Item:     item,
					ClosedAt: e.Time.UTC(),
					Cost:     lc,
				})
			}
			claim = nil
			run = run[:0]
		default:
			if claim != nil {
				run = append(run, e)
			}
		}
	}
	return out
}

func closeEntryCost(claim *journal.Entry, run []journal.Entry, closeEntry journal.Entry) (LaneCost, bool) {
	if lc, ok := LaneCostFromField(closeEntry.Fields["cost"]); ok {
		if claim != nil {
			if lc.Harness == "" {
				lc.Harness = stringField(claim.Fields, "harness")
			}
			if lc.Model == "" {
				lc.Model = stringField(claim.Fields, "model")
			}
			if lc.Size == "" {
				lc.Size = stringField(claim.Fields, "size")
			}
			if lc.Effort == "" {
				lc.Effort = stringField(claim.Fields, "effort")
			}
		}
		if lc.ModelClass == "" && lc.Model != "" {
			lc.ModelClass = ModelClass(lc.Model)
		}
		return lc, true
	}
	if claim == nil {
		return LaneCost{}, false
	}
	startSnap, hasStart := SnapshotFromField(claim.Fields["usage"])
	endSnap, hasEnd := SnapshotFromField(closeEntry.Fields["usage"])
	if !hasStart || !hasEnd {
		return LaneCost{}, false
	}
	merged := stringField(closeEntry.Fields, "status") == "Done"
	fullRun := make([]journal.Entry, 0, len(run)+1)
	fullRun = append(fullRun, *claim)
	fullRun = append(fullRun, run...)
	outcome := LaneOutcomeFromJournal(fullRun, merged)
	lc, ok := MeasureLaneCost(
		startSnap,
		endSnap,
		stringField(claim.Fields, "harness"),
		stringField(claim.Fields, "model"),
		stringField(claim.Fields, "size"),
		outcome,
	)
	lc.Effort = stringField(claim.Fields, "effort")
	return lc, ok
}

func sortCostSamples(samples []CostSample) {
	sort.SliceStable(samples, func(i, j int) bool {
		if !samples[i].ClosedAt.Equal(samples[j].ClosedAt) {
			return samples[i].ClosedAt.Before(samples[j].ClosedAt)
		}
		if samples[i].Project != samples[j].Project {
			return samples[i].Project < samples[j].Project
		}
		return samples[i].Item < samples[j].Item
	})
}

// PredictWindowCost returns the predicted per-lane quota cost for window of pool given
// finished lane samples and target (Size and model class), and reports whether the value
// came from the journal median (true) or fell back to the host setting / DefaultPerLane
// (false).
//
// When at least MinCostSamples (3) finished lanes of pool matching target's Size and model
// class recorded a cost for window, the prediction is the median of the last MaxCostSamples
// (10) such lanes; otherwise it falls back to pool.PerLane (the host setting if configured,
// else DefaultPerLane = 0.07).
func PredictWindowCost(samples []CostSample, pool Pool, window string, target CostTarget) (cost float64, measured bool) {
	pool = pool.withDefaults()
	fallback := pool.PerLane
	size := strings.TrimSpace(target.Size)
	class := target.class()
	if size == "" || class == "" {
		return fallback, false
	}
	var matched []CostSample
	for _, s := range samples {
		if s.Cost.Pool != pool.Name {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(s.Cost.Size), size) {
			continue
		}
		sc := strings.TrimSpace(s.Cost.ModelClass)
		if sc == "" {
			sc = ModelClass(s.Cost.Model)
		} else {
			sc = ModelClass(sc)
		}
		if sc != class {
			continue
		}
		v, ok := s.Cost.Windows[window]
		if !ok || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			continue
		}
		matched = append(matched, s)
	}
	if len(matched) < MinCostSamples {
		return fallback, false
	}
	sortCostSamples(matched)
	if len(matched) > MaxCostSamples {
		matched = matched[len(matched)-MaxCostSamples:]
	}
	vals := make([]float64, len(matched))
	for i, s := range matched {
		vals[i] = s.Cost.Windows[window]
	}
	return roundCost(medianFloat64(vals)), true
}

// PredictPerLane reads the host's finished lane costs under stateRoot and returns the
// predicted per-lane costs for pool's weekly and short windows for target.
func PredictPerLane(stateRoot string, pool Pool, target CostTarget) (weekly, short float64, err error) {
	pool = pool.withDefaults()
	if strings.TrimSpace(target.Size) == "" || target.class() == "" {
		return pool.PerLane, pool.PerLane, nil
	}
	samples, err := ReadLaneCosts(stateRoot)
	if err != nil {
		return 0, 0, err
	}
	weekly, _ = PredictWindowCost(samples, pool, pool.WeeklyWindow, target)
	short, _ = PredictWindowCost(samples, pool, pool.ShortWindow, target)
	return weekly, short, nil
}

func medianFloat64(vals []float64) float64 {
	sort.Float64s(vals)
	n := len(vals)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return vals[n/2]
	}
	return (vals[n/2-1] + vals[n/2]) / 2
}
