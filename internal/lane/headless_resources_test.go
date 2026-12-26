//go:build unix

package lane

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/sandbox"
)

func TestTurnThatKeepsStartingProcessesFailsNamingTheLimit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limits are Linux only")
	}
	r := newHeadlessRig(t)
	// Bounded, so that a limit that does not hold cannot take the host.
	r.then(`i=0; while [ $i -lt 400 ]; do sleep 20 & i=$((i+1)); done; wait`)
	r.turn.Resources = sandbox.Limits{Processes: 100}
	res := r.run(context.Background())
	if res.Passed || !strings.Contains(res.Reason, "host.lane_processes (100 ") {
		t.Fatalf("result = %+v", res)
	}
	if es := r.entries(KindFailure); len(es) != 1 || es[0].Fields["reason"] != res.Reason {
		t.Errorf("failures = %+v", es)
	}
}
