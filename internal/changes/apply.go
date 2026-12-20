package changes

import (
	"context"
	"fmt"

	"github.com/tidefox/gh-hyperion/internal/board"
)

// Writer is the part of a board Apply writes to.
type Writer interface {
	Add(ctx context.Context, title, body string) (board.Item, error)
	Move(ctx context.Context, item, status string) (board.Item, error)
	SetTitle(ctx context.Context, item, title string) (board.Item, error)
	SetBody(ctx context.Context, item, body string) (board.Item, error)
	SetPriority(ctx context.Context, item, priority string) (board.Item, error)
	SetSize(ctx context.Context, item, size string) (board.Item, error)
}

// Act is one write Apply made, or in a dry run would make.
type Act struct {
	Op     string `json:"op"`
	Item   string `json:"item"`
	Detail string `json:"detail,omitempty"`
	// ID is the ID the board gave a new item, on its add; a resume needs it, so the item is
	// not made twice. It is set even when the add failed after the item was made.
	ID    string `json:"id,omitempty"`
	Error string `json:"error,omitempty"` // the write failed; nothing after it was tried
	Done  bool   `json:"done"`            // the write happened
}

// Apply writes the plan to the board: first every new item (so a block can name its ID), then
// each item's fields and body, then the moves out of Inbox and into Done. With dry set it
// writes nothing and says what it would write. Writes are in this fixed order and stop at the
// first that fails: the acts say how far it got, and no later write is tried.
//
// A plan built for a resume (Env.Resume) names the new items an earlier apply made: they are
// not added again, and only what is not yet in effect is written.
//
// The plan was checked against the board when it was built; build it again, from a fresh
// listing, just before applying it.
func (p *Plan) Apply(ctx context.Context, w Writer, dry bool) []Act {
	var acts []Act
	ids := map[string]string{} // name of a new item -> the ID the board gave it
	isNew := map[string]bool{}
	for _, t := range p.Targets {
		isNew[t.Name] = t.New
		if t.ID != "" {
			ids[t.Name] = t.ID
		}
	}
	idOf := func(t *Target) string {
		if t.New {
			return ids[t.Name]
		}
		return t.Name
	}
	failed := false
	do := func(op, item, detail string, write func() error) bool {
		if failed {
			return false
		}
		a := Act{Op: op, Item: item, Detail: detail}
		if dry {
			acts = append(acts, a)
			return true
		}
		if err := write(); err != nil {
			a.Error, failed = err.Error(), true
		} else {
			a.Done = true
		}
		acts = append(acts, a)
		return !failed
	}
	// known says the ID of an item a block or a link names: the one the board gave a new item,
	// or the reference itself for any other.
	known := func(ref string) (string, string, bool) {
		if !isNew[ref] {
			return ref, p.titleOf(ref), true
		}
		id, ok := ids[ref]
		if !ok && dry {
			return "new:" + ref, p.titleOf(ref), true
		}
		return id, p.titleOf(ref), ok
	}

	// The new items, with the body they can have before the others have IDs.
	stubs := map[string]string{}
	for _, t := range p.Targets {
		if !t.New || t.ID != "" {
			continue
		}
		body, err := t.render(known, true)
		if err != nil {
			do("add", t.Name, "", func() error { return err })
			break
		}
		stubs[t.Name] = body
		n := len(acts)
		do("add", "new:"+t.Name, t.Title, func() error {
			it, err := w.Add(ctx, t.Title, body)
			if it.ID != "" { // an add that stopped half way still made the draft
				ids[t.Name] = it.ID
			}
			return err
		})
		if len(acts) > n && !dry {
			acts[n].ID = ids[t.Name]
		}
	}
	for _, t := range p.Targets {
		id := func() string { return idOf(t) }
		self := t.Name
		if t.New {
			self = "new:" + self
		}
		if t.exists() && t.Title != t.Before.Title {
			do("title", self, t.Title, func() error { _, err := w.SetTitle(ctx, id(), t.Title); return err })
		}
		if t.Priority != t.Before.Priority {
			do("priority", self, t.Priority, func() error { _, err := w.SetPriority(ctx, id(), t.Priority); return err })
		}
		if t.Size != t.Before.Size {
			do("size", self, t.Size, func() error { _, err := w.SetSize(ctx, id(), t.Size); return err })
		}
	}
	for _, t := range p.Targets {
		self := t.Name
		if t.New {
			self = "new:" + self
		}
		have := t.Before.Body
		if t.New && t.ID == "" {
			have = stubs[t.Name]
		}
		if failed {
			break
		}
		body, err := t.render(known, false)
		if err != nil {
			do("body", self, "", func() error { return err })
			break
		}
		if body != have {
			do("body", self, fmt.Sprintf("%d bytes", len(body)), func() error { _, err := w.SetBody(ctx, idOf(t), body); return err })
		}
	}
	for _, t := range p.Targets {
		self := t.Name
		if t.New {
			self = "new:" + self
		}
		have := t.Before.Status
		if t.New && t.ID == "" {
			have = board.Inbox
		}
		if t.Status != have {
			do("move", self, t.Status, func() error { _, err := w.Move(ctx, idOf(t), t.Status); return err })
		}
	}
	return acts
}

func (p *Plan) titleOf(ref string) string {
	for _, t := range p.Targets {
		if t.Name == ref {
			return t.Title
		}
	}
	return p.titles[ref]
}
