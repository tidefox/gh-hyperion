package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/usage"
)

// The risk: the providers' list drawing a reset or absent reading as a figure.
func TestPaceListsProvidersAndNeverGuesses(t *testing.T) {
	now := testNow
	m := paceOn(t, &fakeHyp{}, testPools(), &now)
	m.providers = func() ([]usage.ProviderRow, error) {
		return []usage.ProviderRow{
			{Provider: "Claude Code", Harness: "claude", MaxAge: time.Hour, Windows: []usage.ProviderWindow{
				{Name: "five_hour", Window: usage.Window{Used: 0.9, ResetsAt: testNow.Add(-time.Hour), SeenAt: testNow.Add(-2 * time.Hour)}},
				{Name: "seven_day", Missing: true},
			}},
			{Provider: "Codex", Harness: "codex", Reason: "hyp has no quota source for Codex"},
		}, nil
	}
	m = run(m, m.readPace())
	out := plain(send(m, keyMsg("pgdown")))
	for _, want := range []string{"Claude Code", "unknown: reset since read", "unknown: no reading of this window", "hyp has no quota source for Codex"} {
		if !strings.Contains(out, want) {
			t.Errorf("panel lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "90% used") || strings.Contains(out, " 0% used") {
		t.Errorf("an unknown use is drawn:\n%s", out)
	}
}
