package settings

import (
	"slices"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lane"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

func TestChoicesAreTheValidatorsValues(t *testing.T) {
	for key, want := range map[string][]string{
		Effort:                 lane.Efforts,
		"pools.main.mode":      quota.Modes(),
		"pools.a.b.shadow":     {"true", "false"},
		Model:                  nil,
		Lanes:                  nil,
		"pools.main.target":    nil,
		"pools.main.something": nil,
	} {
		if got := Choices(key); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", key, got, want)
		}
	}
}
