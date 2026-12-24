package lane

import (
	"strings"
	"testing"
)

func checksBrief(harness string, operator bool) string {
	in := layoutInput(operator)
	in.Lane.Harness = harness
	return Brief(in)
}

func wantAll(t *testing.T, name, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %q:\n%s", name, w, text)
		}
	}
}

func TestBriefWithStopHookLeavesTheFullVerifyToTheHook(t *testing.T) {
	got := checksBrief("claude", false)
	wantAll(t, "rules", section(t, got, "Rules of this lane"),
		"run the tests for what you changed", "When your turn ends, a hook will run `make verify`, the full verify")
	for _, not := range []string{"run the full verify once", "verify command passes", "runs it again"} {
		if strings.Contains(got, not) {
			t.Errorf("brief asks the lane to run the full verify too, %q:\n%s", not, got)
		}
	}
}

func TestBriefWithoutStopHookAsksForOneFullVerify(t *testing.T) {
	got := checksBrief("agy", false)
	wantAll(t, "rules", section(t, got, "Rules of this lane"),
		"run the tests for what you changed", "Before you end your turn, run the full verify, `make verify`, once.")
	// "A commit-msg hook" and the hook that refuses waiting are not about verify.
	for _, line := range strings.Split(got, "\n") {
		l := strings.ToLower(line)
		if strings.Contains(l, "hook") && strings.Contains(l, "verify") || strings.Contains(l, "tries") || strings.Contains(l, "try to stop") {
			t.Errorf("a harness with no Stop hook is told of one: %q", line)
		}
	}
}

func TestBriefOperatorRunAsksForOneFullVerifyBeforePush(t *testing.T) {
	for _, harness := range []string{"claude", "agy"} {
		got := checksBrief(harness, true)
		wantAll(t, harness, section(t, got, "Rules of this lane"), "Before `hyp push`, run the full verify, `make verify`, once")
		if strings.Contains(got, "when your turn ends") {
			t.Errorf("%s: an operator-run lane is promised a hook:\n%s", harness, got)
		}
	}
}

func TestBriefEveryLaneGetsTheCheckAndScopeRules(t *testing.T) {
	for _, harness := range []string{"claude", "agy"} {
		for _, operator := range []bool{false, true} {
			wantAll(t, harness, section(t, checksBrief(harness, operator), "Rules of this lane"),
				"Do not rerun a check that passed when nothing has changed since",
				"hard to reproduce", "risky change",
				"Do what the item asks", "List other work worth doing under Follow-ups in the pull request summary and leave it alone")
		}
	}
}
