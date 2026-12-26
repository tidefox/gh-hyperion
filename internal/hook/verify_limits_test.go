package hook

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/sandbox"
)

func TestShellCommandRunsUnderTheLimitsOfItsContext(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limits are Linux only")
	}
	ctx := sandbox.WithLimits(context.Background(), sandbox.Limits{Processes: 100})
	// Bounded, so that a limit that does not hold cannot take the host.
	const runaway = `i=0; while [ $i -lt 400 ]; do sleep 20 & i=$((i+1)); done; wait`
	out, code, timedOut := ShellEnv(ctx, t.TempDir(), runaway, os.Environ(), time.Minute)
	if code != -1 || timedOut || !strings.Contains(sandbox.LimitIn(out), "host.lane_processes (100 ") {
		t.Fatalf("code %d, timed out %v, output %q", code, timedOut, out)
	}
}
