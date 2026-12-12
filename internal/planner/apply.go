package planner

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// Board is the part of a board Apply writes to.
type Board interface {
	List(ctx context.Context, status string) ([]board.Item, error)
	Move(ctx context.Context, item, status string) (board.Item, error)
	SetBody(ctx context.Context, item, body string) (board.Item, error)
	SetSize(ctx context.Context, item, size string) (board.Item, error)
	Reorder(ctx context.Context, ids []string) error
}

// Ops Apply performs, in the order it performs them for one item.
const (
	OpBody    = "body"    // write the item's hyperion block
	OpSize    = "size"    // write the Size field
	OpReady   = "ready"   // move the item from Inbox to Ready
	OpReorder = "reorder" // put the Ready items in the plan's order
	OpSkip    = "skip"    // the plan said something the board no longer allows
)

// Act is one write Apply made, or in a dry run would make.
type Act struct {
	Op     string `json:"op"`
	Item   string `json:"item,omitempty"`
	Detail string `json:"detail,omitempty"`
	Error  string `json:"error,omitempty"` // the write failed; the item's later writes were not tried
	Done   bool   `json:"done"`            // the write happened
}

// Apply carries out a checked plan on the board: for each item to shape it writes the block,
// the size and then the move to Ready, and finally puts the Ready items in the plan's order.
// With dry set it reads the board and writes nothing. It never merges or splits, never
// touches a label, and re-checks each human gate against the board as it is now, however
// the plan came about.
//
// A write that fails stops that item (an item is moved to Ready only after its block and size
// are written) but not the others. The error returned is only for a board that cannot be
// read; failed writes are in the acts.
func Apply(ctx context.Context, b Board, gates []string, plan Plan, dry bool) ([]Act, error) {
	items, err := b.List(ctx, "")
	if err != nil {
		return nil, err
	}
	byID := map[string]board.Item{}
	for _, it := range items {
		byID[it.ID] = it
	}
	var acts []Act
	add := func(a Act) *Act { acts = append(acts, a); return &acts[len(acts)-1] }
	// do runs a write, or records it as one that would be made.
	do := func(op, id, detail string, write func() error) bool {
		a := add(Act{Op: op, Item: id, Detail: detail})
		if dry {
			return true
		}
		if err := write(); err != nil {
			a.Error = err.Error()
			return false
		}
		a.Done = true
		return true
	}

	moved := map[string]bool{} // items that are Ready now, or will be after this plan
	for _, it := range items {
		if it.Status == board.Ready {
			moved[it.ID] = true
		}
	}
	for _, sh := range plan.Shapes {
		it, ok := byID[sh.ID]
		switch {
		case !ok || (it.Status != board.Inbox && it.Status != board.Ready) || it.Lane != "":
			add(Act{Op: OpSkip, Item: sh.ID, Detail: "it is no longer an Inbox or Ready item"})
			continue
		case it.Status == board.Inbox && lane.Gated(it, gates) != "":
			add(Act{Op: OpSkip, Item: sh.ID, Detail: "it is human-gated; a person moves it out of Inbox"})
			continue
		}
		have, _, err := lane.ParseSpec(it.Body)
		if err != nil {
			add(Act{Op: OpSkip, Item: sh.ID, Detail: err.Error()})
			continue
		}
		want := Merge(have, sh)
		if !reflect.DeepEqual(norm(have), norm(want)) {
			body, err := lane.SetSpec(it.Body, want)
			if err == nil {
				// The gate is read from the body written: it must be what it was.
				now := it
				now.Body = body
				if (lane.Gated(it, gates) == "") != (lane.Gated(now, gates) == "") {
					err = fmt.Errorf("the new block would change the item's human gate")
				}
			}
			if err != nil {
				add(Act{Op: OpSkip, Item: sh.ID, Detail: err.Error()})
				continue
			}
			if !do(OpBody, sh.ID, fmt.Sprintf("type=%s paths=%v", want.Type, want.Paths), func() error {
				_, err := b.SetBody(ctx, sh.ID, body)
				return err
			}) {
				continue
			}
		}
		if sh.Size != "" && it.Size == "" {
			if !do(OpSize, sh.ID, sh.Size, func() error { _, err := b.SetSize(ctx, sh.ID, sh.Size); return err }) {
				continue
			}
		}
		if it.Status == board.Inbox {
			if !do(OpReady, sh.ID, "", func() error { _, err := b.Move(ctx, sh.ID, board.Ready); return err }) {
				continue
			}
			moved[sh.ID] = true
		}
	}

	// The order: the plan's Ready items, as they will stand, in the plan's order.
	var target []string
	for _, id := range plan.Order {
		if moved[id] {
			target = append(target, id)
		}
	}
	var current []string
	for _, it := range items {
		if moved[it.ID] && slices.Contains(target, it.ID) {
			current = append(current, it.ID)
		}
	}
	// Items moved to Ready just now stand where they were on the board, which a real run reads
	// back; a dry run reads the same list, so both agree on what is out of order.
	if len(target) > 1 && !slices.Equal(current, target) {
		do(OpReorder, "", fmt.Sprintf("%d items", len(target)), func() error { return b.Reorder(ctx, target) })
	}
	return acts, nil
}

// norm makes a missing list and an empty one equal, for comparing two specs.
func norm(s lane.Spec) lane.Spec {
	for _, l := range []*[]string{&s.Paths, &s.Labels, &s.DependsOn, &s.ConflictsWith} {
		if len(*l) == 0 {
			*l = nil
		}
	}
	return s
}
