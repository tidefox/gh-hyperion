package adapter

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/sandbox"
)

func TestOverlaySetsLaneLimits(t *testing.T) {
	load := func(text string) (*Adapter, error) {
		t.Helper()
		a, _, err := sandboxOverlay(t, func(string) string { return text })
		return a, err
	}
	a, err := load("[host]\nlane_processes = 500\nlane_memory_mb = 2048\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := a.Host.Limits(); got != (sandbox.Limits{Processes: 500, MemoryMB: 2048}) {
		t.Errorf("limits = %+v", got)
	}
	if got := (Host{}).Limits(); got.Processes != sandbox.DefaultProcesses || got.MemoryMB <= 0 {
		t.Errorf("defaults = %+v", got)
	}
	for _, key := range []string{"lane_processes", "lane_memory_mb"} {
		if _, err := load("[host]\n" + key + " = 0\n"); err == nil || !strings.Contains(err.Error(), "host."+key) {
			t.Errorf("%s = 0: %v", key, err)
		}
	}
}
