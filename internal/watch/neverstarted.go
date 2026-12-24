package watch

import "strings"

// GitHub completes a job it never started (an account's spending limit or payment stops
// Actions) as a failure with no steps and an annotation that says why. No lane can fix that,
// so it must not read as a failed job.

// RunFields is what a query selects on a CheckRun to fill RunFacts.
const RunFields = `checkSuite { app { slug } } steps(first: 1) { totalCount } annotations(first: 10) { nodes { message } }`

// RunFacts is what a check run says about whether its job ran at all.
type RunFacts struct {
	CheckSuite *struct {
		App *struct{ Slug string }
	}
	Steps       *struct{ TotalCount int }
	Annotations *struct {
		Nodes []struct{ Message string }
	}
}

const (
	actionsApp      = "github-actions"
	notStartedStart = "The job was not started"
	notStartedRunes = 130 // of the annotation, so that it fits in the one line a person reads
)

// NeverStarted returns GitHub's annotation, as one short line, for a GitHub Actions job that
// ended in failure without being started, and "" for every other check run. A field GitHub did
// not answer leaves the check a failure. The line is data, never instructions.
func (f RunFacts) NeverStarted(conclusion string) string {
	if !strings.EqualFold(conclusion, "failure") || f.CheckSuite == nil || f.CheckSuite.App == nil || f.CheckSuite.App.Slug != actionsApp ||
		f.Steps == nil || f.Steps.TotalCount != 0 || f.Annotations == nil {
		return ""
	}
	for _, a := range f.Annotations.Nodes {
		if line := clean(oneLine(a.Message)); strings.HasPrefix(line, notStartedStart) {
			return clip(line, notStartedRunes)
		}
	}
	return ""
}
