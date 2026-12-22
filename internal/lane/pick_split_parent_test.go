package lane

import (
	"slices"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
)

// splitItem is a Ready item with a block that names deps, followed by text.
func splitItem(id string, deps []string, text string) board.Item {
	quoted := ""
	for _, d := range deps {
		quoted += `"` + d + `",`
	}
	return board.Item{ID: id, Title: id, Kind: board.KindIssue, Status: board.Ready,
		Body: "```hyperion\npaths = [\"internal/" + id + "\"]\ndepends_on = [" + quoted + "]\n```\n\n" + text + "\n"}
}

func doneItem(id, text string) board.Item {
	it := splitItem(id, nil, text)
	it.Status = board.Done
	return it
}

func TestPickPassesOverASplitParent(t *testing.T) {
	parts := []string{"PVTI_a", "PVTI_b"}
	parent := splitItem("PVTI_p", parts, "Split into: PVTI_a (one, and (two)), PVTI_b")
	items := []board.Item{parent, doneItem("PVTI_a", ""), doneItem("PVTI_b", ""), splitItem("PVTI_next", nil, "")}

	plan, err := Pick(PickInput{Items: items, MaxLanes: 2})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Item.ID != "PVTI_next" || len(plan.Skipped) != 1 || plan.Skipped[0].Reason != splitParentReason {
		t.Fatalf("claimed %s, skipped %+v; want PVTI_next past the parent", plan.Item.ID, plan.Skipped)
	}
	// Named, and with everything that lifts other refusals.
	_, err = Pick(PickInput{Items: items, MaxLanes: 2, Only: "PVTI_p", Attended: true, AnySize: true})
	if err == nil || !strings.Contains(err.Error(), splitParentReason) {
		t.Fatalf("claim of the parent: %v, want %q", err, splitParentReason)
	}
}

func TestPickTakesAnItemThatOnlyDepends(t *testing.T) {
	for name, text := range map[string]string{
		"no link":       "",
		"prose":         "Split into: three phases, as below.",
		"quoted":        "```\nSplit into: PVTI_a (one)\n```",
		"part of a set": "Split from: PVTI_z (all)",
	} {
		items := []board.Item{splitItem("PVTI_p", []string{"PVTI_a"}, text), doneItem("PVTI_a", "")}
		if _, err := Pick(PickInput{Items: items, MaxLanes: 1}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFinishedSplitParents(t *testing.T) {
	parent := splitItem("PVTI_p", nil, "Split into: PVTI_a (a), PVTI_b (b)")
	open := func(id string) board.Item { return splitItem(id, nil, "") }
	ids := func(items ...board.Item) []string {
		var out []string
		for _, it := range FinishedSplitParents(items, "PVTI_a") {
			out = append(out, it.ID)
		}
		return out
	}
	// The listing may still show the merged part as not Done.
	merged := open("PVTI_a")

	if got := ids(parent, merged, open("PVTI_b")); got != nil {
		t.Errorf("a part is still open, got %v", got)
	}
	if got := ids(parent, merged, doneItem("PVTI_b", "")); !slices.Equal(got, []string{"PVTI_p"}) {
		t.Errorf("last part merged, got %v", got)
	}
	// A part that was archived once done is not waited for.
	if got := ids(parent, merged); !slices.Equal(got, []string{"PVTI_p"}) {
		t.Errorf("archived sibling, got %v", got)
	}
	// A sibling closed by its own split is finished only when its parts are.
	closed := doneItem("PVTI_b", "Split into: PVTI_c (c), PVTI_d (d)")
	if got := ids(parent, merged, closed, open("PVTI_c")); got != nil {
		t.Errorf("a sibling's part is still open, got %v", got)
	}
	// A parent that is finished finishes its own parent in turn.
	top := splitItem("PVTI_top", nil, "Split into: PVTI_p (p), PVTI_e (e)")
	if got := ids(top, parent, merged, doneItem("PVTI_b", ""), doneItem("PVTI_e", "")); !slices.Equal(got, []string{"PVTI_p", "PVTI_top"}) {
		t.Errorf("nested parents, got %v", got)
	}
}
