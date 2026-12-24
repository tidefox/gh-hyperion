package view

import (
	"slices"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// A claim turns a draft into an issue after the snapshot was written, so only the claim's
// journal entry has the number until the next tick.
func TestBuildNumbersAClaimedDraftFromItsClaim(t *testing.T) {
	root := stateDir(t)
	jr, err := journal.New(root)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := foreman.ReadSnapshot(jr, "acme-widgets")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(snap.Items, func(it foreman.SnapshotItem) bool { return it.ID == "PVTI_v5" })
	snap.Items[i].Ref, snap.Items[i].Kind = "", board.KindDraft
	if err := foreman.WriteSnapshot(jr, snap); err != nil {
		t.Fatal(err)
	}
	jr.Now = func() time.Time { return snap.Taken.Add(time.Second) }
	claim := map[string]any{"lane": "5", "ref": "acme/widgets#21"}
	if _, err := jr.Append("acme-widgets", "PVTI_v5", lanerec.KindClaim, claim); err != nil {
		t.Fatal(err)
	}

	v := build(t, options(t, root))

	g, _ := v.Group(GroupWorking)
	j := slices.IndexFunc(g.Items, func(it Item) bool { return it.ID == "PVTI_v5" })
	if j < 0 {
		t.Fatalf("working = %v", ids(g.Items))
	}
	if it := g.Items[j]; it.Ref != "acme/widgets#21" || it.Kind != board.KindIssue {
		t.Errorf("card: ref %q, kind %q", it.Ref, it.Kind)
	}
	k := slices.IndexFunc(v.Lanes, func(l Lane) bool { return l.Item == "PVTI_v5" })
	if k < 0 || v.Lanes[k].Ref != "acme/widgets#21" {
		t.Errorf("lanes = %+v", v.Lanes)
	}
}
