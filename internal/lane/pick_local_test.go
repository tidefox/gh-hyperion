package lane

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
)

func TestPickCountsLocalOpenLanesWhenBoardLags(t *testing.T) {
	a := ready("PVTI_a", "P0", "2026-01-01T00:00:00Z", paths("internal/a"))
	overlap := ready("PVTI_ov", "P0", "2026-01-02T00:00:00Z", paths("internal/a/sub.go"))
	conflict := ready("PVTI_cf", "P0", "2026-01-03T00:00:00Z", block("paths = [\"internal/c\"]\nconflicts_with = [\"PVTI_a\"]"))
	b := ready("PVTI_b", "P1", "2026-01-04T00:00:00Z", paths("internal/b"))
	localA := []Info{{Item: "PVTI_a", Lane: "1", Title: a.Title, Ref: "acme/widgets#31"}}

	// Bare claim: PVTI_a still shows Ready with empty Lane on the lagging board, yet its
	// local record marks it running in slot 1, so PVTI_a, the overlapping item, and the
	// conflicting item are all skipped and PVTI_b takes slot 2.
	items := []board.Item{a, overlap, conflict, b}
	p, err := Pick(PickInput{Items: items, Local: localA, MaxLanes: 2})
	if err != nil {
		t.Fatalf("pick with local lane: %v", err)
	}
	if p.Item.ID != "PVTI_b" || p.Slot != "2" {
		t.Fatalf("picked %s in slot %q, want PVTI_b in slot 2", p.Item.ID, p.Slot)
	}
	if len(p.Skipped) != 3 {
		t.Fatalf("skipped = %+v, want 3 items", p.Skipped)
	}
	if p.Skipped[0].Item.ID != "PVTI_a" || p.Skipped[0].Reason != "already in lane 1" {
		t.Errorf("skip[0] = %+v, want PVTI_a already in lane 1", p.Skipped[0])
	}
	if p.Skipped[1].Item.ID != "PVTI_ov" || !strings.Contains(p.Skipped[1].Reason, "overlap lane 1") {
		t.Errorf("skip[1] = %+v, want PVTI_ov overlap lane 1", p.Skipped[1])
	}
	if p.Skipped[2].Item.ID != "PVTI_cf" || !strings.Contains(p.Skipped[2].Reason, "conflicts with lane 1") {
		t.Errorf("skip[2] = %+v, want PVTI_cf conflicts with lane 1", p.Skipped[2])
	}
	// The caller's slice is never mutated.
	if items[0].Lane != "" || items[0].Number != 0 {
		t.Errorf("caller's items[0] mutated: %+v", items[0])
	}

	// Named claim by item ID or by the Ref recorded after draft conversion is refused.
	for _, only := range []string{"PVTI_a", "acme/widgets#31", "#31"} {
		if _, err := Pick(PickInput{Items: items, Local: localA, MaxLanes: 2, Only: only}); err == nil || !strings.Contains(err.Error(), "already in lane 1") {
			t.Errorf("Only=%q: err = %v, want already in lane 1", only, err)
		}
	}

	// MaxLanes limit counts the locally-open lane even though the board shows none running.
	if _, err := Pick(PickInput{Items: items, Local: localA, MaxLanes: 1}); err == nil ||
		!strings.Contains(err.Error(), "1 of 1 lanes are running") || !strings.Contains(err.Error(), "lane 1: acme/widgets#31") {
		t.Errorf("full with local lane: err = %v", err)
	}
}

func TestPickDeduplicatesBoardAndLocalLane(t *testing.T) {
	run1 := running("PVTI_r1", "1", paths("internal/a"))
	b := ready("PVTI_b", "P0", "2026-01-01T00:00:00Z", paths("internal/b"))
	local1 := []Info{{Item: "PVTI_r1", Lane: "1", Title: run1.Title}}

	// Once the board catches up, PVTI_r1 appears in both Items and Local and must count once.
	p, err := Pick(PickInput{Items: []board.Item{run1, b}, Local: local1, MaxLanes: 2})
	if err != nil {
		t.Fatalf("board caught up: %v", err)
	}
	if p.Item.ID != "PVTI_b" || p.Slot != "2" {
		t.Fatalf("picked %s in slot %q, want PVTI_b in slot 2", p.Item.ID, p.Slot)
	}

	// A remote host's board lane (slot 1) and this host's lagging local lane (slot 2) combine.
	a := ready("PVTI_a", "P0", "2026-01-01T00:00:00Z", paths("internal/c"))
	local2 := []Info{{Item: "PVTI_a", Lane: "2", Title: a.Title}}
	if _, err := Pick(PickInput{Items: []board.Item{run1, a, b}, Local: local2, MaxLanes: 2}); err == nil ||
		!strings.Contains(err.Error(), "2 of 2 lanes are running") {
		t.Fatalf("remote + local full: err = %v", err)
	}
	p, err = Pick(PickInput{Items: []board.Item{run1, a, b}, Local: local2, MaxLanes: 3})
	if err != nil || p.Item.ID != "PVTI_b" || p.Slot != "3" {
		t.Fatalf("remote + local slot 3: plan=%+v, err=%v", p, err)
	}
}

func TestPickCountsLocalLaneMissingFromBoard(t *testing.T) {
	b := ready("PVTI_b", "P0", "2026-01-01T00:00:00Z", paths("internal/b"))
	ghost := []Info{{Item: "PVTI_ghost", Lane: "1", Title: "Just added and claimed", Ref: "acme/widgets#99"}}

	// Full at MaxLanes=1.
	if _, err := Pick(PickInput{Items: []board.Item{b}, Local: ghost, MaxLanes: 1}); err == nil ||
		!strings.Contains(err.Error(), "1 of 1 lanes are running") || !strings.Contains(err.Error(), "acme/widgets#99") {
		t.Fatalf("missing item full: err = %v", err)
	}

	// With a free slot, a local lane missing from the board has unknown paths and conservatively
	// overlaps every Ready candidate.
	if _, err := Pick(PickInput{Items: []board.Item{b}, Local: ghost, MaxLanes: 2}); err == nil ||
		!strings.Contains(err.Error(), "that lane predicts no paths, so it may overlap lane 1") {
		t.Fatalf("missing item overlap: err = %v", err)
	}

	// An item that depends on a local-only lane waits for it instead of treating it as archived.
	dep := ready("PVTI_dep", "P0", "2026-01-01T00:00:00Z", block("paths = [\"internal/d\"]\ndepends_on = [\"PVTI_ghost\"]"))
	if _, err := Pick(PickInput{Items: []board.Item{dep}, Local: ghost, MaxLanes: 2}); err == nil ||
		!strings.Contains(err.Error(), "it depends on acme/widgets#99") {
		t.Fatalf("missing item dependency: err = %v", err)
	}
}
