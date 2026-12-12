package planner

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// fakeBoard keeps items in memory, applies each write, and records it.
type fakeBoard struct {
	items []board.Item
	log   []string
	fail  map[string]error // "op:id" -> error
}

func (f *fakeBoard) List(context.Context, string) ([]board.Item, error) {
	return append([]board.Item(nil), f.items...), nil
}

func (f *fakeBoard) at(id string) *board.Item {
	for i := range f.items {
		if f.items[i].ID == id {
			return &f.items[i]
		}
	}
	return nil
}

func (f *fakeBoard) write(op, id, detail string) error {
	f.log = append(f.log, op+":"+id)
	if err := f.fail[op+":"+id]; err != nil {
		return err
	}
	if f.at(id) == nil {
		return fmt.Errorf("no item %s", id)
	}
	return nil
}

func (f *fakeBoard) Move(_ context.Context, id, status string) (board.Item, error) {
	if err := f.write("move", id, status); err != nil {
		return board.Item{}, err
	}
	f.at(id).Status = status
	return *f.at(id), nil
}

func (f *fakeBoard) SetBody(_ context.Context, id, body string) (board.Item, error) {
	if err := f.write("body", id, body); err != nil {
		return board.Item{}, err
	}
	f.at(id).Body = body
	return *f.at(id), nil
}

func (f *fakeBoard) SetSize(_ context.Context, id, size string) (board.Item, error) {
	if err := f.write("size", id, size); err != nil {
		return board.Item{}, err
	}
	f.at(id).Size = size
	return *f.at(id), nil
}

func (f *fakeBoard) Reorder(_ context.Context, ids []string) error {
	f.log = append(f.log, "reorder:"+strings.Join(ids, ","))
	return f.fail["reorder"]
}

func goodPlan(t *testing.T) Plan {
	t.Helper()
	p, err := Validate(input(), Proposal{Order: []string{"H", "A", "B"}, Items: []ItemShape{shape("A")}, Splits: []SplitIdea{split("G")}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestApplyShapesMovesAndReorders(t *testing.T) {
	b := &fakeBoard{items: input().Items}
	acts, err := Apply(context.Background(), b, input().Gates, goodPlan(t), false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"body:A", "size:A", "move:A", "reorder:H,A,B"}; !reflect.DeepEqual(b.log, want) {
		t.Fatalf("writes = %v, want %v", b.log, want)
	}
	for _, a := range acts {
		if !a.Done || a.Error != "" {
			t.Errorf("act = %+v", a)
		}
	}
	a := b.at("A")
	spec, found, err := lane.ParseSpec(a.Body)
	if err != nil || !found || spec.Type != "feat" || spec.Paths[0] != "internal/export" || spec.DoneWhen == "" || a.Size != "M" || a.Status != board.Ready {
		t.Errorf("A = %+v, spec %+v, %v", a, spec, err)
	}
	if !strings.HasPrefix(a.Body, "Export widgets.\n\n```hyperion\n") {
		t.Errorf("body = %q", a.Body)
	}
	// The held split changed nothing: no draft was added, G is where it was.
	if g := b.at("G"); g.Status != board.Inbox || g.Body != "Rotate the signing keys." || len(b.items) != 6 {
		t.Errorf("G = %+v, %d items", g, len(b.items))
	}
}

func TestApplyDryRunWritesNothing(t *testing.T) {
	b := &fakeBoard{items: input().Items}
	acts, err := Apply(context.Background(), b, input().Gates, goodPlan(t), true)
	if err != nil || len(b.log) != 0 {
		t.Fatalf("writes = %v, %v", b.log, err)
	}
	var ops []string
	for _, a := range acts {
		if a.Done {
			t.Errorf("a dry act is done: %+v", a)
		}
		ops = append(ops, a.Op)
	}
	if !reflect.DeepEqual(ops, []string{OpBody, OpSize, OpReady, OpReorder}) {
		t.Errorf("ops = %v", ops)
	}
}

func TestApplyIsIdempotent(t *testing.T) {
	b := &fakeBoard{items: input().Items}
	plan := goodPlan(t)
	Apply(context.Background(), b, input().Gates, plan, false)
	// The board as the first run left it, with the order it asked for.
	b.log = nil
	b.items = []board.Item{*b.at("H"), *b.at("A"), *b.at("B"), *b.at("G"), *b.at("R"), *b.at("D")}
	acts, _ := Apply(context.Background(), b, input().Gates, plan, false)
	if len(b.log) != 0 || len(acts) != 0 {
		t.Errorf("a second run wrote %v (%v)", b.log, acts)
	}
}

func TestApplyKeepsWhatAPersonWrote(t *testing.T) {
	in := input()
	in.Items[0].Body = "Export.\n\n```hyperion\npaths = [\"mine\"]\nlabels = [\"area:export\"]\n```\n"
	in.Items[0].Size = "L"
	b := &fakeBoard{items: in.Items}
	if _, err := Apply(context.Background(), b, in.Gates, goodPlan(t), false); err != nil {
		t.Fatal(err)
	}
	spec, _, _ := lane.ParseSpec(b.at("A").Body)
	if !reflect.DeepEqual(spec.Paths, []string{"mine"}) || !reflect.DeepEqual(spec.Labels, []string{"area:export"}) || spec.Type != "feat" {
		t.Errorf("spec = %+v", spec)
	}
	if b.at("A").Size != "L" {
		t.Errorf("the planner overwrote a size a person set: %s", b.at("A").Size)
	}
}

func TestApplyNeverMovesAGatedItemEvenIfThePlanAsks(t *testing.T) {
	// A plan built by hand, as a bug or an old cache might: it shapes a gated Inbox item.
	plan := Plan{Order: []string{"G"}, Shapes: []Shape{{ID: "G", Size: "M", Spec: lane.Spec{Type: "feat", Paths: []string{"a"}, DoneWhen: "x"}}}}
	b := &fakeBoard{items: input().Items}
	acts, _ := Apply(context.Background(), b, input().Gates, plan, false)
	if len(b.log) != 0 || len(acts) != 1 || acts[0].Op != OpSkip || !strings.Contains(acts[0].Detail, "human-gated") {
		t.Errorf("writes %v, acts %+v", b.log, acts)
	}
	// Nor does it touch a label.
	for _, a := range b.items {
		if a.ID == "G" && (a.Status != board.Inbox || len(a.Labels) != 1) {
			t.Errorf("G = %+v", a)
		}
	}
}

func TestApplyStopsAnItemAtItsFirstFailedWrite(t *testing.T) {
	p, err := Validate(input(), Proposal{Order: []string{"H", "B", "A"}, Items: []ItemShape{shape("A"), shape("B")}})
	if err != nil {
		t.Fatal(err)
	}
	for _, failing := range []string{"body:A", "size:A"} {
		b := &fakeBoard{items: input().Items, fail: map[string]error{failing: errors.New("502 bad gateway")}}
		acts, err := Apply(context.Background(), b, input().Gates, p, false)
		if err != nil {
			t.Fatal(err)
		}
		if b.at("A").Status != board.Inbox {
			t.Errorf("%s failed, and A was still moved to %s", failing, b.at("A").Status)
		}
		// B went on regardless, and the order covers what is Ready.
		if b.log[len(b.log)-1] != "reorder:H,B" {
			t.Errorf("%s: writes = %v", failing, b.log)
		}
		var bad int
		for _, a := range acts {
			if a.Error != "" {
				bad++
				if a.Done || !strings.Contains(a.Error, "502") {
					t.Errorf("act = %+v", a)
				}
			}
		}
		if bad != 1 {
			t.Errorf("%s: %d failed acts", failing, bad)
		}
	}
}

func TestApplySkipsAnItemThatMovedOrCannotBeRead(t *testing.T) {
	in := input()
	in.Items[1].Status = board.InProgress // B was claimed since the plan was made
	in.Items[0].Body = "```hyperion\nbad = ["
	b := &fakeBoard{items: in.Items}
	plan := goodPlan(t)
	plan.Shapes = append(plan.Shapes, Shape{ID: "B", Spec: lane.Spec{Type: "feat", Paths: []string{"x"}, DoneWhen: "y"}})
	acts, _ := Apply(context.Background(), b, in.Gates, plan, false)
	// A's block cannot be read, so it counts as gated and is left in Inbox; B is not Ready or
	// Inbox any more. Nothing is written, and the order has one item left, so it has no work.
	if len(b.log) != 0 || len(acts) != 2 || acts[0].Op != OpSkip || acts[1].Op != OpSkip {
		t.Errorf("writes %v, acts %+v", b.log, acts)
	}
}

func TestApplyReadsAnUnreadableBlockOnAReadyItemAsASkip(t *testing.T) {
	in := input()
	in.Items[1].Body = "```hyperion\nbad = ["
	b := &fakeBoard{items: in.Items}
	plan := Plan{Order: []string{"B"}, Shapes: []Shape{{ID: "B", Spec: lane.Spec{Type: "feat", Paths: []string{"x"}, DoneWhen: "y"}}}}
	acts, _ := Apply(context.Background(), b, in.Gates, plan, false)
	if len(b.log) != 0 || len(acts) != 1 || acts[0].Op != OpSkip || !strings.Contains(acts[0].Detail, "hyperion block") {
		t.Errorf("writes %v, acts %+v", b.log, acts)
	}
}
