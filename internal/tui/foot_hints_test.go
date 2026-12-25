package tui

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/view"
)

func TestNoHintOfTheBottomLineLacksItsKey(t *testing.T) {
	views := map[string][]string{
		"list":         nil,
		"board":        {"b"},
		"map":          {"M"},
		"pacing":       {"p"},
		"foreman":      {"f"},
		"keys":         {"?"},
		"overview":     {"T"},
		"settings":     {","},
		"telemetry":    {"t"},
		"commands":     {"ctrl+p"},
		"conversation": {"down", "enter"},
	}
	for _, w := range []int{80, 160} {
		for name, keys := range views {
			m := press(start(t, w, 24, foremanTestView(view.ForemanRunning)), keys...)
			for _, h := range m.hints() {
				if h.key == "" {
					t.Errorf("%d columns, %s: the hint %q has no key:\n%s", w, name, h.what, plain(m))
				}
			}
		}
	}
}

func TestTheForemanPanelHintsEscAndClosesOnBothKeys(t *testing.T) {
	m := press(start(t, 100, 24, foremanTestView(view.ForemanRunning)), "f")
	if out := plain(m); !strings.Contains(out, "esc back") {
		t.Errorf("the bottom line lacks %q:\n%s", "esc back", out)
	}
	for _, k := range []string{"f", "esc"} {
		if out := plain(press(m, k)); strings.Contains(out, "pid 4242") {
			t.Errorf("%s did not close the panel:\n%s", k, out)
		}
	}
}
