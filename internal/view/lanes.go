package view

import (
	"cmp"
	"slices"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/stats"
)

// trackSpan is how far back Trends.Lanes looks.
const trackSpan = time.Hour

// laneTracks is what each lane slot did in the hour before now, from the project's runs. The
// slot is the claim's; a run whose claim names none is left out.
func laneTracks(runs []stats.LaneRun, items map[string]foreman.SnapshotItem, now time.Time) []LaneTrack {
	type held struct {
		stats.LaneRun
		end time.Time
	}
	slots := map[string][]held{}
	for i, r := range runs {
		if r.ClaimedAt.IsZero() {
			continue
		}
		slot, _ := r.Entries[0].Fields["lane"].(string) // a claimed run starts with its claim
		if slot == "" {
			continue
		}
		h := held{r, now}
		switch last := r.Entries[len(r.Entries)-1]; {
		case r.Closed:
			h.end = r.ClosedAt
		case last.Kind == lanerec.KindClaimAborted:
			h.end = last.Time.UTC()
		case i+1 < len(runs) && runs[i+1].Item == r.Item && !runs[i+1].ClaimedAt.IsZero():
			h.end = runs[i+1].ClaimedAt // claimed again with no close
		}
		slots[slot] = append(slots[slot], h)
	}
	from := now.Add(-trackSpan)
	var out []LaneTrack
	for slot, hs := range slots {
		slices.SortStableFunc(hs, func(a, b held) int { return a.ClaimedAt.Compare(b.ClaimedAt) })
		t := LaneTrack{Slot: slot}
		for i, h := range hs {
			// A slot holds one item at a time: the next claim of it ends a run with no close.
			if i+1 < len(hs) && hs[i+1].ClaimedAt.Before(h.end) {
				h.end = hs[i+1].ClaimedAt
			}
			for _, b := range runBars(h.LaneRun, h.end) {
				if b.Start.Before(from) {
					b.Start = from
				}
				if b.End.After(b.Start) {
					b.Item, b.Ref = h.Item, items[h.Item].Ref
					t.Bars = append(t.Bars, b)
				}
			}
		}
		if len(t.Bars) > 0 {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b LaneTrack) int { // 2 before 10
		return cmp.Or(cmp.Compare(len(a.Slot), len(b.Slot)), cmp.Compare(a.Slot, b.Slot))
	})
	return out
}

// runBars cuts a run that ended at end into its states. The entries that change the state are
// those that move the item on the board, by which laneState draws a lane, and those that start
// or end an interval of stats. A parked lane neither works nor waits for anyone, so its time has
// no bar. A stop or an aborted claim ends the run at once, so what it cut short is the failed bar.
func runBars(r stats.LaneRun, end time.Time) []LaneBar {
	var out []LaneBar
	state, start := BarWorking, r.ClaimedAt
	to := func(next string, at time.Time) {
		if next == state {
			return
		}
		if state != "" && at.After(start) {
			out = append(out, LaneBar{Span: Span{Start: start, End: at}, State: state})
		}
		state, start = next, at
	}
	// An item given back to In review waits for its approval again.
	back := func(status any) string {
		if status == board.InReview {
			return BarNeedsYou
		}
		return BarWorking
	}
	for _, e := range r.Entries {
		at := e.Time.UTC()
		if at.After(end) {
			break
		}
		switch e.Kind {
		case lanerec.KindNeedsYou, lanerec.KindReview:
			to(BarNeedsYou, at)
		case lanerec.KindWake, lanerec.KindReviewWake, lanerec.KindResumed:
			to(BarWorking, at)
		case lanerec.KindOverride:
			to(back(e.Fields["to"]), at)
		case lanerec.KindRuling:
			to(back(e.Fields["to_status"]), at)
		case lanerec.KindParked:
			to("", at)
		case lanerec.KindFailure:
			to(BarFailed, at)
		case lanerec.KindEscalate, lane.KindTurn, lanerec.KindPush:
			if state == BarFailed {
				to(BarWorking, at) // the lane went on without a wake
			}
		case foreman.KindStop, lanerec.KindClaimAborted:
			state = BarFailed
		}
	}
	to("end", end)
	if merged(r) {
		failed := slices.DeleteFunc(out, func(b LaneBar) bool { return b.State != BarFailed })
		return append([]LaneBar{{Span: Span{Start: r.ClaimedAt, End: end}, State: BarMerged}}, failed...)
	}
	return out
}
