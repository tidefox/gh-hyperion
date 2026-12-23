package board

import (
	"context"
	"slices"
	"time"
)

// Archiver is a Tracker that can archive an item: a listing then leaves it out, and nothing
// is deleted.
type Archiver interface {
	Archive(ctx context.Context, id string) error
}

var _ Archiver = (*GitHub)(nil)

// Archive implements Archiver. id is a board item ID.
func (g *GitHub) Archive(ctx context.Context, id string) error {
	return g.archiveItem(ctx, g.id, id)
}

// ArchiveCandidates returns the Done items beyond the newest keep, oldest first. Newest is
// by when the item last changed on the board (which its move to Done did), or else by when it
// was added. An item that holds a lane or is in needed is never returned, nor is a redacted
// one, whose links cannot be read.
func ArchiveCandidates(items []Item, keep int, needed map[string]bool) []Item {
	var done []Item
	for _, it := range items {
		if it.Status == Done {
			done = append(done, it)
		}
	}
	slices.SortStableFunc(done, func(a, b Item) int { return changed(b).Compare(changed(a)) })
	var out []Item
	for i := len(done) - 1; i >= max(keep, 0); i-- {
		if it := done[i]; it.Lane == "" && !needed[it.ID] && it.Kind != KindRedacted {
			out = append(out, it)
		}
	}
	return out
}

// changed is the zero time, the oldest, for an item with no readable time.
func changed(it Item) time.Time {
	for _, s := range []string{it.Updated, it.Created} {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
