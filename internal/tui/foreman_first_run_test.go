package tui

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

func TestThePanelShowsAPauseAndTheKeyThatResumes(t *testing.T) {
	for name, set := range map[string]func(*view.View){
		"paused": func(v *view.View) { v.Foreman.Paused = &foreman.Pause{Since: testNow, Reason: "first run"} },
		"halted": func(v *view.View) { v.Foreman.Halted = &foreman.Pause{Since: testNow, Reason: "first run"} },
	} {
		var calls []string
		v := foremanTestView(view.ForemanRunning)
		set(&v)
		m := start(t, 100, 24, v)
		m.dir = "/work/acme-widgets"
		m.exec = func(args []string) (string, error) {
			calls = append(calls, "hyp "+strings.Join(args, " "))
			return "foreman: resumed", nil
		}
		m = press(m, "f")
		has(t, plain(m), []string{name + ": first run", "r resume"}, nil)
		m = press(m, "r")
		has(t, plain(m), []string{"hyp foreman resume -C /work/acme-widgets", "run it? y/n"}, nil)
		if len(calls) != 0 {
			t.Fatalf("%s: ran %q before the yes", name, calls)
		}
		do(m, "y")
		if len(calls) != 1 || calls[0] != "hyp foreman resume -C /work/acme-widgets" {
			t.Fatalf("%s: ran %q", name, calls)
		}
	}
}

func TestWithNoPauseThePanelHasNoResumeKey(t *testing.T) {
	m := press(start(t, 100, 24, foremanTestView(view.ForemanRunning)), "f")
	has(t, plain(m), []string{"s stop"}, []string{"r resume"})
	has(t, plain(press(m, "r")), nil, []string{"run it?"})
}
