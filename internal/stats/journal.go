package stats

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// Interval is a half-open [Start, End) active lane time span.
type Interval struct {
	Start time.Time
	End   time.Time
}

// ReviewWakeEvent is one journaled review_wake entry for a reviewer's CHANGES_REQUESTED.
type ReviewWakeEvent struct {
	Time        time.Time
	SubmittedAt time.Time
	Item        string
	PR          int
	ReviewID    string
	Author      string
	Round       int
	Operator    bool
}

// LaneRun is one claim-to-close (or still-open) execution of a lane extracted from a
// single item's journal.
type LaneRun struct {
	Project      string
	Item         string
	ClaimedAt    time.Time
	ClosedAt     time.Time
	Closed       bool
	ForcedClose  bool
	Operator     bool // true when claimed with mode == "operator"
	Harness      string
	Model        string
	Size         string // the board Size at the claim, "" when it had none
	Branch       string
	Habits       string // "on" or "off": the habit-block variant the claim journaled; "" for a lane claimed before it existed
	PR           int
	Pushes       int
	FirstPushAt  time.Time
	FirstGreenAt time.Time
	FirstPushRed bool // true if CI failed or a second push happened before green/review
	Intervals    []Interval
	ReviewWakes  []ReviewWakeEvent
	Entries      []journal.Entry
}

// JournalData holds parsed lane runs for the target project and across every project on the
// host (for host-wide quota pool accounting).
type JournalData struct {
	ProjectRuns []LaneRun
	HostRuns    []LaneRun
	// Shadow is every shadow-mode pacing decision on the host: pools are host-wide, so the
	// decisions are not split by project.
	Shadow []ShadowDecision
}

// Journals reads the journals under one state directory, as *journal.Journal does.
type Journals interface {
	Items(project string) ([]string, error)
	Read(project, item string) ([]journal.Entry, error)
}

// ReadJournals reads every journal under stateRoot (across all projects for host-wide pool
// accounting) and extracts lane runs up to until. A missing stateRoot or project directory
// yields empty data and no error; a damaged journal file returns an error.
func ReadJournals(stateRoot, project string, until time.Time) (JournalData, error) {
	return ReadJournalsFrom(&journal.Journal{Root: stateRoot}, stateRoot, project, until)
}

// ReadJournalsFrom is ReadJournals with the journals of stateRoot read through jr, by which a
// caller may keep what it has read. It does not change the entries jr returns.
func ReadJournalsFrom(jr Journals, stateRoot, project string, until time.Time) (JournalData, error) {
	if stateRoot == "" {
		return JournalData{}, nil
	}
	ents, err := os.ReadDir(stateRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return JournalData{}, nil
	}
	if err != nil {
		return JournalData{}, fmt.Errorf("stats: read state directory %s: %w", stateRoot, err)
	}
	var out JournalData
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		proj := e.Name()
		items, err := jr.Items(proj)
		if err != nil {
			return JournalData{}, err
		}
		for _, item := range items {
			entries, err := jr.Read(proj, item)
			if err != nil {
				return JournalData{}, err
			}
			out.Shadow = append(out.Shadow, extractShadow(entries, until)...)
			runs := extractRuns(proj, item, entries, until)
			out.HostRuns = append(out.HostRuns, runs...)
			if proj == project {
				out.ProjectRuns = append(out.ProjectRuns, runs...)
			}
		}
	}
	return out, nil
}

// extractRuns segments one item's chronological journal into individual lane runs (each
// claim starts a new run) up to until.
func extractRuns(project, item string, entries []journal.Entry, until time.Time) []LaneRun {
	untilUTC := until.UTC()
	var (
		runs    []LaneRun
		cur     *LaneRun
		active  bool
		ivStart time.Time
	)

	closeInterval := func(r *LaneRun, end time.Time) {
		if r == nil || !active {
			return
		}
		if end.After(ivStart) {
			r.Intervals = append(r.Intervals, Interval{Start: ivStart, End: end})
		}
		active = false
	}

	finishRun := func(end time.Time) {
		if cur == nil {
			return
		}
		closeInterval(cur, end)
		runs = append(runs, *cur)
		cur = nil
	}

	ensureRun := func() *LaneRun {
		if cur == nil {
			cur = &LaneRun{Project: project, Item: item}
		}
		return cur
	}

	for _, e := range entries {
		if e.Time.UTC().After(untilUTC) {
			break
		}
		ts := e.Time.UTC()

		switch e.Kind {
		case lanerec.KindClaim:
			finishRun(ts)
			cur = &LaneRun{
				Project:   project,
				Item:      item,
				ClaimedAt: ts,
				Operator:  strField(e.Fields, "mode") == lanerec.ModeOperator,
				Harness:   strField(e.Fields, "harness"),
				Model:     strField(e.Fields, "model"),
				Size:      strField(e.Fields, "size"),
				Branch:    strField(e.Fields, "branch"),
				Habits:    strField(e.Fields, "habits"),
			}
			cur.Entries = append(cur.Entries, e)
			active = true
			ivStart = ts

		case lanerec.KindClose, lanerec.KindClaimAborted:
			r := ensureRun()
			r.Entries = append(r.Entries, e)
			if b := strField(e.Fields, "branch"); b != "" && r.Branch == "" {
				r.Branch = b
			}
			if e.Kind == lanerec.KindClose {
				r.Closed = true
				r.ClosedAt = ts
				r.ForcedClose = boolField(e.Fields, "forced")
			}
			finishRun(ts)

		case lanerec.KindPush:
			r := ensureRun()
			r.Entries = append(r.Entries, e)
			if pr := intField(e.Fields, "pr"); pr > 0 {
				r.PR = pr
			}
			if b := strField(e.Fields, "branch"); b != "" && r.Branch == "" {
				r.Branch = b
			}
			r.Pushes++
			if r.Pushes == 1 {
				r.FirstPushAt = ts
			} else if r.FirstGreenAt.IsZero() {
				// Another push occurred before CI ever reached green/review_requested.
				r.FirstPushRed = true
			}

		case lanerec.KindCISeen:
			r := ensureRun()
			r.Entries = append(r.Entries, e)
			if pr := intField(e.Fields, "pr"); pr > 0 && r.PR == 0 {
				r.PR = pr
			}

		case lanerec.KindReview:
			r := ensureRun()
			r.Entries = append(r.Entries, e)
			if pr := intField(e.Fields, "pr"); pr > 0 && r.PR == 0 {
				r.PR = pr
			}
			if !r.FirstPushAt.IsZero() && r.FirstGreenAt.IsZero() && !r.FirstPushRed && r.Pushes == 1 {
				r.FirstGreenAt = ts
			}
			closeInterval(r, ts)

		case lanerec.KindReviewWake:
			r := ensureRun()
			r.Entries = append(r.Entries, e)
			pr := intField(e.Fields, "pr")
			if pr > 0 && r.PR == 0 {
				r.PR = pr
			}
			if pr == 0 {
				pr = r.PR
			}
			var sub time.Time
			if raw := strField(e.Fields, "submitted_at"); raw != "" {
				if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
					sub = parsed.UTC()
				}
			}
			r.ReviewWakes = append(r.ReviewWakes, ReviewWakeEvent{
				Time:        ts,
				SubmittedAt: sub,
				Item:        item,
				PR:          pr,
				ReviewID:    strField(e.Fields, "review_id"),
				Author:      strField(e.Fields, "author"),
				Round:       intField(e.Fields, "round"),
				Operator:    r.Operator,
			})
			// A review_wake means a reviewer reviewed the PR; if the lane hadn't yet recorded
			// review_requested, a subsequent push is rework rather than a CI fix.
			if !r.FirstPushAt.IsZero() && r.FirstGreenAt.IsZero() && !r.FirstPushRed && r.Pushes == 1 {
				r.FirstGreenAt = ts
			}
			if !active {
				active = true
				ivStart = ts
			}

		case lanerec.KindFailure:
			r := ensureRun()
			r.Entries = append(r.Entries, e)
			if !r.FirstPushAt.IsZero() && r.FirstGreenAt.IsZero() && isCIFailureKind(failureKind(e.Fields)) {
				r.FirstPushRed = true
			}

		case lanerec.KindWake:
			r := ensureRun()
			r.Entries = append(r.Entries, e)
			if !r.FirstPushAt.IsZero() && r.FirstGreenAt.IsZero() && isCIFailureKind(failureKind(e.Fields)) {
				r.FirstPushRed = true
			}
			if !active {
				active = true
				ivStart = ts
			}

		case lanerec.KindNeedsYou:
			r := ensureRun()
			r.Entries = append(r.Entries, e)
			if !r.FirstPushAt.IsZero() && r.FirstGreenAt.IsZero() && isCIFailureKind(failureKind(e.Fields)) {
				r.FirstPushRed = true
			}
			closeInterval(r, ts)

		case lanerec.KindParked:
			r := ensureRun()
			r.Entries = append(r.Entries, e)
			closeInterval(r, ts)

		case lanerec.KindResumed:
			r := ensureRun()
			r.Entries = append(r.Entries, e)
			if !active {
				active = true
				ivStart = ts
			}

		default:
			if cur != nil {
				cur.Entries = append(cur.Entries, e)
			}
		}
	}

	finishRun(untilUTC)
	return runs
}

// isCIFailureKind reports whether a failure kind represents a failed or blocked CI check
// on a pushed pull request.
func isCIFailureKind(kind string) bool {
	switch kind {
	case watch.KindCIFailed, watch.KindCICancelled, watch.KindCIInfra, watch.KindActionRequired, watch.KindCINoStart, watch.KindCIDeadline, watch.KindConflict:
		return true
	default:
		return false
	}
}

func failureKind(fields map[string]any) string {
	if k := strField(fields, "failure_kind"); k != "" {
		return k
	}
	return strField(fields, "kind")
}

func strField(fields map[string]any, key string) string {
	if fields == nil {
		return ""
	}
	s, _ := fields[key].(string)
	return strings.TrimSpace(s)
}

func boolField(fields map[string]any, key string) bool {
	if fields == nil {
		return false
	}
	b, _ := fields[key].(bool)
	return b
}

func intField(fields map[string]any, key string) int {
	if fields == nil {
		return 0
	}
	switch v := fields[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, _ := strconv.Atoi(v)
		return n
	}
	return 0
}

// overlapDuration sums the portions of intervals overlapping [from, until].
func overlapDuration(ivs []Interval, from, until time.Time) time.Duration {
	if !until.After(from) {
		return 0
	}
	var total time.Duration
	for _, iv := range ivs {
		a := iv.Start
		if a.Before(from) {
			a = from
		}
		b := iv.End
		if b.After(until) {
			b = until
		}
		if b.After(a) {
			total += b.Sub(a)
		}
	}
	return total
}

// runOverlapsWindow reports whether run had any activity or was claimed inside [from, until].
func runOverlapsWindow(r LaneRun, from, until time.Time) bool {
	if overlapDuration(r.Intervals, from, until) > 0 {
		return true
	}
	if !r.ClaimedAt.IsZero() && !r.ClaimedAt.Before(from) && !r.ClaimedAt.After(until) {
		return true
	}
	return false
}

// sortedKeys returns a map's keys in lexicographical order.
func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
