package lane_test

import (
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

func TestTier(t *testing.T) {
	cases := []struct {
		name  string
		class string
		size  string
		owned bool
		want  string
	}{
		{"architecture XS is L", lane.ClassArchitecture, "XS", false, board.TierL},
		{"architecture, owned, is L", lane.ClassArchitecture, "S", true, board.TierL},
		{"routine L is L", lane.ClassRoutine, "L", false, board.TierL},
		{"routine XL is L", lane.ClassRoutine, "XL", false, board.TierL},
		{"routine M is M", lane.ClassRoutine, "M", false, board.TierM},
		{"routine XS is S", lane.ClassRoutine, "XS", false, board.TierS},
		{"routine S is S", lane.ClassRoutine, "S", false, board.TierS},
		{"owned path lifts S to M", lane.ClassRoutine, "S", true, board.TierM},
		{"owned path lifts XS to M", lane.ClassRoutine, "XS", true, board.TierM},
		{"owned path does not lower L", lane.ClassRoutine, "L", true, board.TierL},
		{"no size counts as M, never S", lane.ClassRoutine, "", false, board.TierM},
		{"unknown size counts as M, never S", lane.ClassRoutine, "huge", false, board.TierM},
		{"size is read without case or padding", lane.ClassRoutine, " xl ", false, board.TierL},
		{"no class is treated as routine", "", "S", false, board.TierS},
		{"class is read without case", "Architecture", "XS", false, board.TierL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := lane.Tier(tc.class, tc.size, tc.owned); got != tc.want {
				t.Errorf("Tier(%q, %q, %v) = %q, want %q", tc.class, tc.size, tc.owned, got, tc.want)
			}
		})
	}
}
