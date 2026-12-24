package adapter

import (
	"strings"
	"testing"
)

func TestLaneRunnerDefaultsToHeadless(t *testing.T) {
	parse := func(extra string) (*Adapter, error) {
		return Parse([]byte("[project]\nname=\"acme-widgets\"\nboard=\"acme/3\"\n[commands]\nverify=\"true\"\n"+extra), "/p/.hyperion.toml")
	}
	for _, extra := range []string{"", "[lab]\n", "[lab]\nlane_runner=\"headless\"\n"} {
		a, err := parse(extra)
		if err != nil {
			t.Fatal(err)
		}
		if a.Lab.LaneRunner != RunnerHeadless {
			t.Errorf("%q: lane_runner = %q, want %q", extra, a.Lab.LaneRunner, RunnerHeadless)
		}
	}
	if _, err := parse("[lab]\nlane_runner=\"tmux\"\n"); err == nil || !strings.Contains(err.Error(), "lab.lane_runner") {
		t.Errorf("err = %v", err)
	}
}

// A project that still asks for a pane is told what to use instead (docs/adr/0035).
func TestLaneRunnerPaneIsRefusedAndSaysWhatToUse(t *testing.T) {
	_, err := Parse([]byte("[project]\nname=\"acme-widgets\"\nboard=\"acme/3\"\n[commands]\nverify=\"true\"\n[lab]\nlane_runner=\"pane\"\n"), "/p/.hyperion.toml")
	if err == nil {
		t.Fatal("lane_runner = \"pane\" was accepted")
	}
	for _, want := range []string{"lab.lane_runner", "removed", "delete this line", "headless", "hyp claim --self"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q: %v", want, err)
		}
	}
}
