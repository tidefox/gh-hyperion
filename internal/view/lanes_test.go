package view

import (
	"reflect"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

// step is one journal entry, ago minutes before trendsNow.
type step struct {
	ago    int
	kind   string
	fields map[string]any
}

func slot(s string) map[string]any { return map[string]any{"lane": s} }

func steps(t *testing.T, root, item string, ss ...step) {
	t.Helper()
	for _, s := range ss {
		trendsAdd(t, root, item, time.Duration(s.ago)*time.Minute, s.kind, s.fields)
	}
}

// bar is a LaneBar in minutes before trendsNow.
type bar struct {
	item     string
	from, to int
	state    string
}

func bars(track LaneTrack) []bar {
	var out []bar
	for _, b := range track.Bars {
		out = append(out, bar{b.Item, int(trendsNow.Sub(b.Start) / time.Minute), int(trendsNow.Sub(b.End) / time.Minute), b.State})
	}
	return out
}

func TestLaneBars(t *testing.T) {
	needs := map[string]any{"previous_status": board.InProgress}
	for name, c := range map[string]struct {
		steps []step
		want  []bar
	}{
		"cut to the hour": {
			[]step{{90, lanerec.KindClaim, slot("1")}},
			[]bar{{"PVTI_a", 60, 0, BarWorking}},
		},
		"failure, wake, approval": {
			[]step{{50, lanerec.KindClaim, slot("1")}, {40, lanerec.KindFailure, nil}, {38, lanerec.KindWake, nil}, {30, lanerec.KindReview, nil}, {20, lanerec.KindReviewWake, nil}},
			[]bar{{"PVTI_a", 50, 40, BarWorking}, {"PVTI_a", 40, 38, BarFailed}, {"PVTI_a", 38, 30, BarWorking}, {"PVTI_a", 30, 20, BarNeedsYou}, {"PVTI_a", 20, 0, BarWorking}},
		},
		"needs you, answered": {
			[]step{{50, lanerec.KindClaim, slot("1")}, {40, lanerec.KindNeedsYou, needs}, {30, lanerec.KindRuling, map[string]any{"to_status": board.InProgress}}, {20, lanerec.KindNeedsYou, needs}, {10, lanerec.KindOverride, map[string]any{"to": board.InReview}}},
			[]bar{{"PVTI_a", 50, 40, BarWorking}, {"PVTI_a", 40, 30, BarNeedsYou}, {"PVTI_a", 30, 20, BarWorking}, {"PVTI_a", 20, 0, BarNeedsYou}},
		},
		"parked": {
			[]step{{50, lanerec.KindClaim, slot("1")}, {40, lanerec.KindParked, nil}, {10, lanerec.KindResumed, nil}},
			[]bar{{"PVTI_a", 50, 40, BarWorking}, {"PVTI_a", 10, 0, BarWorking}},
		},
		"stopped": {
			[]step{{50, lanerec.KindClaim, slot("1")}, {40, lanerec.KindReview, nil}, {30, foreman.KindStop, nil}, {30, lanerec.KindClose, map[string]any{"stopped": true}}},
			[]bar{{"PVTI_a", 50, 40, BarWorking}, {"PVTI_a", 40, 30, BarFailed}},
		},
		"claim aborted": {
			[]step{{50, lanerec.KindClaim, slot("1")}, {48, lanerec.KindClaimAborted, nil}},
			[]bar{{"PVTI_a", 50, 48, BarFailed}},
		},
		"merged, with a failure over it": {
			[]step{{90, lanerec.KindClaim, slot("1")}, {40, lanerec.KindFailure, nil}, {38, lanerec.KindWake, nil}, {30, lanerec.KindReview, nil}, {10, lanerec.KindClose, map[string]any{"status": board.Done}}},
			[]bar{{"PVTI_a", 60, 10, BarMerged}, {"PVTI_a", 40, 38, BarFailed}},
		},
		"closed without a merge": {
			[]step{{50, lanerec.KindClaim, slot("1")}, {10, lanerec.KindClose, map[string]any{"forced": true, "status": board.Done}}},
			[]bar{{"PVTI_a", 50, 10, BarWorking}},
		},
		"no slot in the claim": {[]step{{50, lanerec.KindClaim, nil}}, nil},
		"before the hour":      {[]step{{90, lanerec.KindClaim, slot("1")}, {70, lanerec.KindClose, nil}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			steps(t, root, "PVTI_a", c.steps...)
			var got []bar
			for _, tr := range buildTrends(t, root, usage.Config{}).Lanes {
				got = append(got, bars(tr)...)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("bars = %v\nwant   %v", got, c.want)
			}
		})
	}
}

// A lane finished on another host has no close here: the slot's next claim ends its run.
func TestLaneTracksOfASlotNeverOverlap(t *testing.T) {
	root := t.TempDir()
	steps(t, root, "PVTI_a", step{50, lanerec.KindClaim, slot("2")})
	steps(t, root, "PVTI_b", step{30, lanerec.KindClaim, slot("2")})
	steps(t, root, "PVTI_c", step{20, lanerec.KindClaim, slot("10")})
	tracks := buildTrends(t, root, usage.Config{}).Lanes
	if len(tracks) != 2 || tracks[0].Slot != "2" || tracks[1].Slot != "10" {
		t.Fatalf("tracks = %+v", tracks)
	}
	if got, want := bars(tracks[0]), []bar{{"PVTI_a", 50, 30, BarWorking}, {"PVTI_b", 30, 0, BarWorking}}; !reflect.DeepEqual(got, want) {
		t.Errorf("bars = %v, want %v", got, want)
	}
}

func TestDayNumbersOfMergesAndRefusals(t *testing.T) {
	root := t.TempDir()
	done := map[string]any{"status": board.Done}
	for i, took := range []int{10, 20, 60, 90} {
		steps(t, root, "PVTI_"+string(rune('a'+i)), step{100, lanerec.KindClaim, nil}, step{100 - took, lanerec.KindClose, done})
	}
	steps(t, root, "PVTI_x", step{300, lanerec.KindClaim, nil}, step{200, lane.KindPermissionDenied, nil}, step{199, lane.KindPermissionDenied, nil},
		step{1, lanerec.KindClose, map[string]any{"forced": true}})
	days := buildTrends(t, root, usage.Config{}).Days
	today, yesterday := days[TrendDays-1], days[TrendDays-2]
	if today.ClaimToMerge != 40*time.Minute || today.Refused != 2 {
		t.Errorf("today: claim to merge %s, refused %d", today.ClaimToMerge, today.Refused)
	}
	if yesterday.ClaimToMerge != 0 || yesterday.Refused != 0 {
		t.Errorf("yesterday: %+v", yesterday)
	}
}

func TestCostAndLanesNameTheirItem(t *testing.T) {
	root := t.TempDir()
	for id, lane := range map[string]string{"PVTI_a": "1", "PVTI_gone": "2"} {
		steps(t, root, id, step{50, lanerec.KindClaim, slot(lane)}, step{45, usage.KindHeadlessTurn, nil},
			step{40, usage.KindTurnUsage, usage.TurnUsage{Session: id, CostUSD: 1}.Fields()}, step{40, lanerec.KindClose, nil})
	}
	jr := &journal.Journal{Root: root, Now: time.Now}
	items := []board.Item{{ID: "PVTI_a", Title: "Export widgets", Repo: "acme/acme-widgets", Number: 41, Status: board.InProgress}}
	if err := foreman.WriteSnapshot(jr, foreman.BuildSnapshot("acme-widgets", trendsNow, items, nil, nil)); err != nil {
		t.Fatal(err)
	}
	tr := buildTrends(t, root, usage.Config{})
	if len(tr.Cost) != 2 || tr.Cost[0].Ref != "acme/acme-widgets#41" || tr.Cost[0].Title != "Export widgets" || tr.Cost[1].Ref != "" || tr.Cost[1].Title != "" {
		t.Errorf("cost = %+v", tr.Cost)
	}
	if len(tr.Lanes) != 2 || tr.Lanes[0].Bars[0].Ref != "acme/acme-widgets#41" || tr.Lanes[1].Bars[0].Ref != "" {
		t.Errorf("lanes = %+v", tr.Lanes)
	}
}
