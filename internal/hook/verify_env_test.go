package hook

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The verify the Stop hook runs gets no HYPERION_ variable from the lane it runs in: a
// project whose own tests exercise its Hyperion integration must see what CI sees.
func TestShellRunnerHidesTheLanesHyperionVariables(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	t.Setenv("HYPERION_HARNESS", "claude-code")
	t.Setenv("HYPERION_MODEL", "some-model")
	t.Setenv("HYPERION_MAX_LANES", "4")
	t.Setenv("HYP_TEST_KEEP", "yes")
	out, code, _ := ShellRunner(context.Background(), t.TempDir(), "env", time.Minute)
	if code != 0 {
		t.Fatalf("code %d: %s", code, out)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "HYPERION_") {
			t.Errorf("verify saw a lane variable: %s", l)
		}
	}
	if !strings.Contains(out, "HYP_TEST_KEEP=yes") || !strings.Contains(out, "PATH=") {
		t.Error("verify lost the rest of the environment")
	}
}
