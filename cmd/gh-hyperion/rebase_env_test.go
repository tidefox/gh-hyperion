package main

import "testing"

// The verify hyp rebase runs gets no HYPERION_ variable from the lane, as the Stop hook's
// verify does not: it passes only when none of them is set.
func TestRebaseVerifyRunsWithoutTheLanesHyperionVariables(t *testing.T) {
	e := newRebaseEnv(t, `test -z "$HYPERION_HARNESS$HYPERION_MODEL$HYPERION_MAX_LANES"`)
	t.Setenv("HYPERION_HARNESS", "claude-code")
	t.Setenv("HYPERION_MODEL", "some-model")
	t.Setenv("HYPERION_MAX_LANES", "4")
	e.mainMoves("main.txt", "main\n")
	res, code, errs := e.rebase()
	if code != 0 || res.Outcome != rebaseDone {
		t.Fatalf("code %d, result %+v, err %q", code, res, errs)
	}
}
