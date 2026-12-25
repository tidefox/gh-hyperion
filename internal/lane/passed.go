package lane

import "github.com/tidefox/gh-hyperion/internal/board"

// PassedOver judges every Ready item as Pick judges it, and returns by item ID each one a
// claim would pass over. Pick stops at the first item it can claim; this looks at all of them,
// for a viewer that says why Ready work waits. An item that can be claimed has no entry.
//
// It asks neither MaxLanes, which holds back the claim and not any one item, nor AllowItem,
// whose checks belong to a claim under way. Only is not read.
func PassedOver(in PickInput) map[string]Skip {
	in.Items = mergeLocal(in.Items, in.Local)
	running := Running(in.Items)
	specs := runningSpecs(running)
	out := map[string]Skip{}
	for _, it := range in.Items {
		if it.Status != board.Ready {
			continue
		}
		if _, skip := judge(it, in, running, specs); skip.Reason != "" {
			out[it.ID] = skip
		}
	}
	return out
}
