package view

import (
	"slices"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// The foreman writes the snapshot before it claims, so a claim is newer than the snapshot
// until the next tick. The risk the other way: an old or ended claim that moves a Ready item.
func TestBuildShowsAClaimNewerThanTheSnapshot(t *testing.T) {
	taken := time.Date(2026, 12, 20, 11, 59, 0, 0, time.UTC) // the fixture snapshot's
	type entry struct {
		at   time.Duration // from taken
		kind string
	}
	for _, c := range []struct {
		name    string
		entries []entry
		claimed bool
	}{
		{"claimed after", []entry{{time.Second, lanerec.KindClaim}}, true},
		{"claimed before", []entry{{-time.Second, lanerec.KindClaim}}, false},
		{"closed since", []entry{{time.Second, lanerec.KindClaim}, {2 * time.Second, lanerec.KindClose}}, false},
		{"aborted", []entry{{time.Second, lanerec.KindClaim}, {2 * time.Second, lanerec.KindClaimAborted}}, false},
		{"claimed again", []entry{{-time.Hour, lanerec.KindClaim}, {-time.Minute, lanerec.KindClose}, {time.Second, lanerec.KindClaim}}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := stateDir(t)
			jr, err := journal.New(root)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range c.entries {
				jr.Now = func() time.Time { return taken.Add(e.at) }
				if _, err := jr.Append("acme-widgets", "PVTI_v5", e.kind, map[string]any{"lane": "5"}); err != nil {
					t.Fatal(err)
				}
			}
			v := build(t, options(t, root))

			status, group, lane := board.Ready, GroupReady, ""
			if c.claimed {
				status, group, lane = board.InProgress, GroupWorking, "5"
			}
			g, _ := v.Group(group)
			if !slices.Contains(ids(g.Items), "PVTI_v5") {
				t.Errorf("group %s = %v", group, ids(g.Items))
			}
			for _, col := range v.Columns {
				for _, it := range col.Items {
					if it.ID == "PVTI_v5" && (col.Status != status || it.Status != status || it.Lane != lane) {
						t.Errorf("column %s: status %q, lane %q", col.Status, it.Status, it.Lane)
					}
				}
			}
			i := slices.IndexFunc(v.Lanes, func(l Lane) bool { return l.Item == "PVTI_v5" })
			switch {
			case !c.claimed && i >= 0:
				t.Errorf("lane = %+v", v.Lanes[i])
			case c.claimed && i < 0:
				t.Errorf("no lane: %+v", v.Lanes)
			case c.claimed && (v.Lanes[i].Slot != "5" || v.Lanes[i].State != LaneWorking):
				t.Errorf("lane = %+v", v.Lanes[i])
			}
		})
	}
}
