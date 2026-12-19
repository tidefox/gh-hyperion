package lane

import (
	"strings"

	"github.com/tidefox/gh-hyperion/internal/agentctx"
	"github.com/tidefox/gh-hyperion/internal/board"
)

// Tier derives the review tier of a lane from the item's class and Size and whether any path
// it touches has a CODEOWNERS owner (docs/adr/0023-prove-a-lane-by-tier.md). The highest rule
// wins:
//
//   - L: class architecture, or size L or XL.
//   - M: size M, or any owned path.
//   - S: size XS or S, with no owned path.
//
// An item with no size, or one this function does not know, counts as M: a missing size is
// never read as small. The tier is derived here and never set by hand.
func Tier(class, size string, owned bool) string {
	if strings.EqualFold(strings.TrimSpace(class), ClassArchitecture) {
		return board.TierL
	}
	switch strings.ToUpper(strings.TrimSpace(size)) {
	case "L", "XL":
		return board.TierL
	case "XS", "S":
		if owned {
			return board.TierM
		}
		return board.TierS
	}
	return board.TierM
}

// TierForPaths is Tier for a list of repository-relative paths checked against co, the
// CODEOWNERS at the base. repoFiles is optional and has the meaning it has for PathCodeOwned.
func TierForPaths(class, size string, paths []string, co *agentctx.Codeowners, repoFiles []string) string {
	owned := false
	for _, p := range paths {
		if PathCodeOwned(co, p, repoFiles) {
			owned = true
			break
		}
	}
	return Tier(class, size, owned)
}
