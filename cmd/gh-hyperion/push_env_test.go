package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// commands.pre_pr runs without the lane's HYPERION_ variables, so a project's own checks
// behave as they do in CI; the rest of the environment is still there.
func TestPushRunsPrePRWithoutTheLanesHyperionVariables(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), "env.txt")
	laneDir, _, _ := prePRLane(t, "env > "+envFile)
	t.Setenv("HYPERION_HARNESS", "claude-code")
	t.Setenv("HYPERION_MODEL", "some-model")
	t.Setenv("HYPERION_MAX_LANES", "4")
	t.Setenv("PRE_PR_KEEP", "yes")
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, &out, &errb)
	}
	env, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := hyperionLines(string(env)); len(got) != 0 {
		t.Errorf("the check saw lane variables: %v", got)
	}
	if !strings.Contains(string(env), "PRE_PR_KEEP=yes") {
		t.Error("the check lost the rest of the environment")
	}
}

// hyperionLines are the HYPERION_ lines of an `env` listing, so a failure shows those and
// not the whole environment.
func hyperionLines(env string) []string {
	var out []string
	for _, l := range strings.Split(env, "\n") {
		if strings.HasPrefix(l, "HYPERION_") {
			out = append(out, l)
		}
	}
	return out
}
