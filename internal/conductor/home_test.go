package conductor

import (
	"slices"
	"testing"
)

func TestTheConversationIsDeniedBothLocations(t *testing.T) {
	paths, _ := secretPaths([]string{"HOME=/home/dana", "HYPERION_HOME=/srv/hyp", "XDG_CONFIG_HOME=/cfg", "XDG_STATE_HOME=/var/st"})
	deny := denyRules(paths)
	for _, want := range []string{"Read(//srv/hyp/**)", "Read(//cfg/hyperion/**)", "Read(//var/st/hyperion/**)"} {
		if !slices.Contains(deny, want) {
			t.Errorf("no deny rule %s: %v", want, deny)
		}
	}
}
