package adapter

import (
	"strings"
	"testing"
)

func TestLaneRunnerDefaultsToHeadless(t *testing.T) {
	parse := func(extra string) (*Adapter, error) {
		return Parse([]byte("[project]\nname=\"acme-widgets\"\nboard=\"acme/3\"\n[commands]\nverify=\"true\"\n"+extra), "/p/.hyperion.toml")
	}
	for extra, want := range map[string]string{
		"":                                  RunnerHeadless,
		"[lab]\n":                           RunnerHeadless,
		"[lab]\nlane_runner=\"headless\"\n": RunnerHeadless,
		"[lab]\nlane_runner=\"pane\"\n":     RunnerPane,
	} {
		a, err := parse(extra)
		if err != nil {
			t.Fatal(err)
		}
		if a.Lab.LaneRunner != want {
			t.Errorf("%q: lane_runner = %q, want %q", extra, a.Lab.LaneRunner, want)
		}
	}
	if _, err := parse("[lab]\nlane_runner=\"tmux\"\n"); err == nil || !strings.Contains(err.Error(), "lab.lane_runner") {
		t.Errorf("err = %v", err)
	}
}
