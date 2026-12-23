package lane

import (
	"strings"

	"github.com/tidefox/gh-hyperion/internal/board"
)

// NeededItems returns the IDs of the items that open work still looks up on the board, so
// they are not archived however old they are: each item an open item depends on, and each
// part, at any depth, of an open split parent. An item is open while it is not Done or still
// holds a lane. Parts are read from both ends of the link ("Split into:" on the parent and
// "Split from:" on the part). An open item whose hyperion block cannot be read keeps every
// item its body mentions, since its depends_on is unknown.
func NeededItems(items []board.Item) map[string]bool {
	parts := map[string][]string{}
	for _, it := range items {
		parts[it.ID] = append(parts[it.ID], splitParts(it.Body)...)
		for _, parent := range splitFrom(it.Body) {
			parts[parent] = append(parts[parent], it.ID)
		}
	}
	needed := map[string]bool{}
	var queue []string // open items, then the parts under them
	for _, it := range items {
		if it.Status == board.Done && it.Lane == "" {
			continue
		}
		queue = append(queue, it.ID)
		spec, _, err := ParseSpec(it.Body)
		if err != nil {
			for _, other := range items {
				if strings.Contains(it.Body, other.ID) {
					needed[other.ID] = true
				}
			}
			continue
		}
		for _, dep := range spec.DependsOn {
			needed[dep] = true
		}
	}
	seen := map[string]bool{}
	for ; len(queue) > 0; queue = queue[1:] {
		for _, p := range parts[queue[0]] {
			if !seen[p] {
				seen[p], needed[p] = true, true
				queue = append(queue, p)
			}
		}
	}
	return needed
}

// splitFrom returns the IDs a body names on a "Split from:" line, outside code fences.
func splitFrom(body string) []string {
	var parents []string
	fence := ""
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if f := fenceOpen.FindString(trimmed); f != "" {
			fence = f
			continue
		}
		if rest, ok := strings.CutPrefix(trimmed, "Split from: "); ok {
			if m := splitEntry.FindStringSubmatch(rest); m != nil {
				parents = append(parents, m[1])
			}
		}
	}
	return parents
}
