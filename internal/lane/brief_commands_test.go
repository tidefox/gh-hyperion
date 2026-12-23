package lane

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func commandsInput(operator, headless bool) BriefInput {
	in := layoutInput(operator)
	in.Verify = "make vet && make test"
	in.LaneAllow = []string{"go test", " gofmt -l "}
	if headless {
		in.Lane.Runner = lanerec.RunnerHeadless
	}
	return in
}

func TestBriefOfAHeadlessLaneListsItsCommands(t *testing.T) {
	got := section(t, Brief(commandsInput(false, true)), "Commands")
	for _, want := range []string{
		"- `make vet && make test`\n",
		"- `go test`, also with more arguments\n",
		"- `gofmt -l`, also with more arguments\n",
		"Stay at the worktree root and pass paths",
		"one command per call",
		"Change files with Edit and Write",
		"Do not retry a refused command in another form",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Commands lacks %q:\n%s", want, got)
		}
	}
}

func TestBriefOfOtherLanesHasNoCommands(t *testing.T) {
	for name, in := range map[string]BriefInput{
		"pane":     commandsInput(false, false),
		"operator": commandsInput(true, false),
	} {
		got := Brief(in)
		in.LaneAllow = nil
		if got != Brief(in) || strings.Contains(got, "## Commands") {
			t.Errorf("%s: the brief changed with lane_allow:\n%s", name, got)
		}
	}
}

func TestBriefCommandsStayUnderOneKilobyte(t *testing.T) {
	in := commandsInput(false, true)
	in.Verify, in.LaneAllow = "make "+strings.Repeat("x", 2000), nil
	for i := range 100 {
		in.LaneAllow = append(in.LaneAllow, fmt.Sprintf("make check-%03d", i))
	}
	got := "\n## Commands\n" + section(t, Brief(in), "Commands")
	if len(got) >= 1024 {
		t.Errorf("Commands is %d bytes", len(got))
	}
	if !strings.Contains(got, "`make check-000`") || !strings.Contains(got, "more not listed here") {
		t.Errorf("Commands does not list what fits and count the rest:\n%s", got)
	}
	if strings.Contains(got, "xxx") {
		t.Errorf("a command too long to list is cut into the section:\n%s", got)
	}
}
