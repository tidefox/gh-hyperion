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

// CountSource is the Source of a quota reading computed by counting lane-hours from the
// host's journals against the pool's configured budget (docs/adr/0013-subscription-pacing.md).
const CountSource = "count"

const (
	kindParked  = "parked"
	kindResumed = "resumed"
)

func init() {
	RegisterSource(Source{Name: CountSource, Kind: SourceCount})
}

// LaneHours returns the active lane-hours of harness recorded in every project's journals
// under stateRoot during [from, until]. A missing stateRoot has zero lane-hours; a damaged
// journal is an error, never read as zero.
func LaneHours(stateRoot, harness string, from, until time.Time) (float64, error) {
	ivs, err := harnessIntervals(stateRoot, harness, until)
	if err != nil {
		return 0, err
	}
	return sumOverlap(ivs, from, until).Hours(), nil
}

// Count computes the count-source quota windows for pool at now from the journals under
// stateRoot. Each window in pool.Windows gets Used = lane-hours since the window started (or
// since an active operator correction in the current window) divided by its lane_hours budget,
// clamped to [0, 1], with Source set to CountSource. Returns nil, nil when pool has no count
// budgets configured.
func Count(stateRoot string, pool Pool, now time.Time) (map[string]Window, error) {
	pool = pool.withDefaults()
	if !pool.HasCountBudget() {
		return nil, nil
	}
	names := make([]string, 0, len(pool.Windows))
	for name := range pool.Windows {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		wb := pool.Windows[name]
		if !namePat.MatchString(name) {
			return nil, fmt.Errorf("usage: count pool %s: window name %q is not a lowercase word", pool.Name, name)
		}
		if math.IsNaN(wb.LaneHours) || math.IsInf(wb.LaneHours, 0) || wb.LaneHours <= 0 {
			return nil, fmt.Errorf("usage: count pool %s: window %s lane_hours %v must be greater than 0", pool.Name, name, wb.LaneHours)
		}
		if wb.Period <= 0 {
			return nil, fmt.Errorf("usage: count pool %s: window %s period %v must be positive", pool.Name, name, wb.Period)
		}
		if !wb.UsedAt.IsZero() && !inUnitRange(wb.Used) {
			return nil, fmt.Errorf("usage: count pool %s: window %s used %v must be between 0 and 1", pool.Name, name, wb.Used)
		}
	}

	ivs, err := harnessIntervals(stateRoot, pool.Harness, now)
	if err != nil {
		return nil, fmt.Errorf("usage: count pool %s: %w", pool.Name, err)
	}

	nowUTC := now.UTC()
	out := make(map[string]Window, len(names))
	for _, name := range names {
		wb := pool.Windows[name]
		winStart, resetsAt := windowBounds(wb.Reset, nowUTC, wb.Period)
		baseUsed := 0.0
		countFrom := winStart
		if !wb.UsedAt.IsZero() && !wb.UsedAt.Before(winStart) && wb.UsedAt.Before(resetsAt) {
			baseUsed = wb.Used
			countFrom = wb.UsedAt.UTC()
		}
		hours := sumOverlap(ivs, countFrom, nowUTC).Hours()
		used := math.Min(baseUsed+hours/wb.LaneHours, 1)
		if used < 0 {
			used = 0
		}
		out[name] = Window{
			Used:     used,
			ResetsAt: resetsAt,
			SeenAt:   nowUTC,
			Source:   CountSource,
		}
	}
	return out, nil
}

// RecordCount fills pool's snapshot under stateRoot from the host's journals when pool has
// count budgets and no push or poll source is registered for pool.Harness. Existing windows
// from a push or poll source are preserved untouched, and a corrupt snapshot fails closed
// instead of being overwritten. Returns the resulting snapshot.
func RecordCount(stateRoot string, pool Pool, now time.Time) (Snapshot, error) {
	pool = pool.withDefaults()
	if !pool.HasCountBudget() {
		return Read(stateRoot, pool.Name)
	}
	if _, live := LiveSourceFor(pool.Harness); live {
		return Read(stateRoot, pool.Name)
	}
	existing, err := Read(stateRoot, pool.Name)
	hasExisting := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Snapshot{}, err
	}
	counted, err := Count(stateRoot, pool, now)
	if err != nil {
		return Snapshot{}, err
	}
	toWrite := make(map[string]Window, len(counted))
	for name, w := range counted {
		if hasExisting {
			if prev, ok := existing.Windows[name]; ok && prev.Source != CountSource {
				continue
			}
		}
		toWrite[name] = w
	}
	if len(toWrite) == 0 {
		if hasExisting {
			return existing, nil
		}
		return Read(stateRoot, pool.Name)
	}
	if err := Write(stateRoot, pool.Name, toWrite); err != nil {
		return Snapshot{}, err
	}
	return Read(stateRoot, pool.Name)
}

type interval struct {
	start time.Time
	end   time.Time
}

// windowBounds returns the repeating [start, resetsAt) window of length period containing now,
// aligned to anchor, in UTC. Both past and future anchors work.
func windowBounds(anchor, now time.Time, period time.Duration) (start, resetsAt time.Time) {
	rem := now.Sub(anchor) % period
	if rem < 0 {
		rem += period
	}
	start = now.Add(-rem).UTC()
	resetsAt = start.Add(period).UTC()
	return start, resetsAt
}

// harnessIntervals reads every project's item journals under stateRoot and returns all active
// lane intervals for harness up to now.
func harnessIntervals(stateRoot, harness string, now time.Time) ([]interval, error) {
	if stateRoot == "" {
		return nil, errors.New("empty state root")
	}
	ents, err := os.ReadDir(stateRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read state directory %s: %w", stateRoot, err)
	}
	jr := &journal.Journal{Root: stateRoot}
	var out []interval
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		items, err := jr.Items(e.Name())
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			entries, err := jr.Read(e.Name(), item)
			if err != nil {
				return nil, err
			}
			out = append(out, itemIntervals(entries, harness, now)...)
		}
	}
	return out, nil
}

// itemIntervals extracts active intervals for targetHarness from one item's chronological
// journal entries up to now. A lane counts while actively running: from claim (or wake /
// resumed) until close, claim_aborted, review_requested, needs_you or parked (or now if
// still open).
func itemIntervals(entries []journal.Entry, targetHarness string, now time.Time) []interval {
	var (
		out     []interval
		active  bool
		harness string
		start   time.Time
	)
	closeInterval := func(end time.Time) {
		if active && harness == targetHarness && end.After(start) {
			out = append(out, interval{start: start, end: end})
		}
		active = false
	}
	for _, e := range entries {
		if e.Time.After(now) {
			break
		}
		switch e.Kind {
		case lanerec.KindClaim:
			closeInterval(e.Time)
			harness = stringField(e.Fields, "harness")
			if harness != "" {
				start = e.Time
				active = true
			}
		case lanerec.KindClose, lanerec.KindClaimAborted:
			closeInterval(e.Time)
			harness = ""
		case lanerec.KindReview, lanerec.KindNeedsYou, kindParked:
			closeInterval(e.Time)
		case lanerec.KindWake, kindResumed:
			if !active && harness != "" {
				start = e.Time
				active = true
			}
		}
	}
	closeInterval(now)
	return out
}

func stringField(fields map[string]any, key string) string {
	if fields == nil {
		return ""
	}
	s, _ := fields[key].(string)
	return strings.TrimSpace(s)
}

func sumOverlap(ivs []interval, from, until time.Time) time.Duration {
	if !until.After(from) {
		return 0
	}
	var total time.Duration
	for _, iv := range ivs {
		a := iv.start
		if a.Before(from) {
			a = from
		}
		b := iv.end
		if b.After(until) {
			b = until
		}
		if b.After(a) {
			total += b.Sub(a)
		}
	}
	return total
}
