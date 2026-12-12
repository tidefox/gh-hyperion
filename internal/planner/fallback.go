package planner

import (
	"sort"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// Fallback is the plan when the planner cannot be used: the Ready queue ordered by priority,
// then age, then ID, and nothing shaped. Inbox is left alone, because shaping needs the
// fields only a proposal holds; an item nobody has shaped is not Ready.
func Fallback(in Input, reason string) Plan {
	var ready []board.Item
	for _, it := range in.Queue() {
		if it.Status == board.Ready {
			ready = append(ready, it)
		}
	}
	sort.SliceStable(ready, func(i, j int) bool { return lane.Less(ready[i], ready[j]) })
	p := Plan{Source: "fallback", Reason: reason, Order: []string{}, Shapes: []Shape{}, Holds: []Hold{}}
	for _, it := range ready {
		p.Order = append(p.Order, it.ID)
	}
	return p
}
