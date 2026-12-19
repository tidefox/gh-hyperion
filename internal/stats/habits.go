package stats

import (
	"fmt"
	"io"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// Habit block variants a claim journals in its "habits" field (internal/lane/habit.go).
const (
	habitsOn  = "on"
	habitsOff = "off"
)

// HabitStats splits the lane metrics a habit block is meant to move by whether the lane's
// brief carried it, so the weekly retro can compare the two sides. A lane claimed before the
// block existed has no variant and is in neither.
type HabitStats struct {
	On  HabitVariantStats `json:"on"`
	Off HabitVariantStats `json:"off"`
}

// HabitVariantStats is one side of the comparison.
type HabitVariantStats struct {
	Lanes          int            `json:"lanes"` // lanes claimed in the period
	FirstPush      FirstPushStats `json:"first_push"`
	Wakes          WakeStats      `json:"wakes"`
	StrayFiles     int            `json:"stray_files"`      // files outside the predicted paths, in each lane's last push in the period
	LanesWithStray int            `json:"lanes_with_stray"` // lanes whose last push in the period had any
}

// Any reports whether any lane ran this side.
func (h HabitStats) Any() bool { return h.On.Lanes+h.Off.Lanes > 0 }

func computeHabits(runs []LaneRun, prByNum map[int]PR, sinceUTC, untilUTC time.Time) HabitStats {
	var on, off []LaneRun
	for _, r := range runs {
		switch r.Habits {
		case habitsOn:
			on = append(on, r)
		case habitsOff:
			off = append(off, r)
		}
	}
	side := func(rs []LaneRun) HabitVariantStats {
		v := HabitVariantStats{
			FirstPush: computeFirstPush(rs, prByNum, sinceUTC, untilUTC),
			Wakes:     computeWakes(rs, sinceUTC, untilUTC),
		}
		for _, r := range rs {
			if !r.ClaimedAt.Before(sinceUTC) && !r.ClaimedAt.After(untilUTC) {
				v.Lanes++
			}
			if n := strayFiles(r, sinceUTC, untilUTC); n > 0 {
				v.StrayFiles += n
				v.LanesWithStray++
			}
		}
		return v
	}
	return HabitStats{On: side(on), Off: side(off)}
}

// strayFiles is how many files the run's last push in [since, until] changed outside the
// item's predicted paths, as hyp push journaled them.
func strayFiles(r LaneRun, sinceUTC, untilUTC time.Time) int {
	n := 0
	for _, e := range r.Entries {
		ts := e.Time.UTC()
		if e.Kind != lanerec.KindPush || ts.Before(sinceUTC) || ts.After(untilUTC) {
			continue
		}
		switch v := e.Fields["stray_files"].(type) {
		case []string:
			n = len(v)
		case []any:
			n = len(v)
		default:
			n = 0
		}
	}
	return n
}

func writeHabits(w io.Writer, h HabitStats) {
	if !h.Any() {
		return
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Habit block (lanes by whether the brief carried it):")
	for _, s := range []struct {
		name string
		v    HabitVariantStats
	}{{"on", h.On}, {"off", h.Off}} {
		rate := "n/a"
		if s.v.FirstPush.RatePct != nil {
			rate = fmt.Sprintf("%.0f%%", *s.v.FirstPush.RatePct)
		}
		fmt.Fprintf(w, "  %-3s %d lanes; first-push green %d/%d (%s); %d wakes; %d pre_pr_failed; %d files outside predicted paths in %d lanes\n",
			s.name, s.v.Lanes, s.v.FirstPush.Green, s.v.FirstPush.Evaluated, rate, s.v.Wakes.Total, s.v.Wakes.PrePRFailed, s.v.StrayFiles, s.v.LanesWithStray)
	}
}
