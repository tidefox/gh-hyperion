package lane

import (
	"strings"
	"testing"
)

func TestBriefAsksForThePullRequestSummary(t *testing.T) {
	for _, operator := range []bool{false, true} {
		brief := Brief(layoutInput(operator))
		s := section(t, brief, "Pull request summary")
		for _, want := range []string{"`.hyperion/pr-summary.md`", "## What changed", "## Look at this", "## Checked", "## Not checked", "## Follow-ups"} {
			if !strings.Contains(brief, want) {
				t.Errorf("operator=%v: the brief lacks %q", operator, want)
			}
		}
		if strings.Contains(s, "--body-file") != operator {
			t.Errorf("operator=%v: %q", operator, s)
		}
	}
	if end := section(t, Brief(layoutInput(false)), "End of turn"); !strings.Contains(end, "pull request summary") {
		t.Errorf("the end of turn does not ask for the summary: %q", end)
	}
}
