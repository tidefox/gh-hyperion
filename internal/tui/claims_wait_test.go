package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

func refusedView() view.View {
	v := foremanTestView(view.ForemanRunning)
	v.Foreman.Refused = &foreman.ContextRefusal{
		Kind:      foreman.ContextProvenance,
		Reason:    "agent-context file AGENTS.md at commit 2222222 is not trusted",
		CheckedAt: testNow.Add(-3 * time.Minute),
	}
	return v
}

// flat is the screen with its wrapping undone.
func flat(m Model) string { return strings.Join(strings.Fields(plain(m)), " ") }

func TestTheScreenSaysThatClaimsWait(t *testing.T) {
	m := start(t, 170, 40, refusedView())
	for _, keys := range [][]string{nil, {"b"}, {"T"}, {"f"}} {
		has(t, plain(press(m, keys...)), []string{"claims wait"}, nil)
	}
	has(t, plain(press(m, "M")), []string{"Claims wait for a trusted agent-context file"}, nil)
	// The lanes at work are said as before.
	busy := running(draftView())
	busy.Foreman.Refused = refusedView().Foreman.Refused
	has(t, plain(mapOn(t, 160, 44, busy)), []string{"Claims wait for a trusted agent-context file. 2 lanes at work"}, nil)
	has(t, flat(press(m, "f")), []string{"AGENTS.md at commit 2222222", "a code owner other than its author approved", "Checked 3m ago"}, nil)
	has(t, plain(start(t, 80, 24, refusedView())), []string{"claims wait"}, nil)

	// The notice goes with the next View, once a check has passed.
	m = send(m, viewMsg{v: foremanTestView(view.ForemanRunning), changed: true})
	has(t, plain(m), nil, []string{"claims wait", "Claims wait"})
	has(t, plain(press(m, "f")), nil, []string{"AGENTS.md", "claims wait"})
}

func TestAPauseOrAHaltIsShownBeforeTheWait(t *testing.T) {
	for _, halt := range []bool{false, true} {
		v := refusedView()
		first, foot := "foreman paused", "Paused: lunch"
		if halt {
			v.Foreman.Halted = &foreman.Pause{Since: testNow, Reason: "lunch"}
			first, foot = "foreman halted", "Halted: lunch"
		} else {
			v.Foreman.Paused = &foreman.Pause{Since: testNow, Reason: "lunch"}
		}
		out := plain(press(start(t, 170, 40, v), "M"))
		has(t, out, []string{first, "claims wait", foot}, []string{"Claims wait"})
		if strings.Index(out, first) > strings.Index(out, "claims wait") {
			t.Errorf("%q is not first:\n%s", first, out)
		}
	}
}

func TestAReadyCardSaysWhatItWaitsFor(t *testing.T) {
	ready := view.Item{ID: "PVTI_r1", Title: "docs: widget guide", Status: "Ready"}
	v := refusedView()
	has(t, start(t, 120, 30, v).cardState(ready).text.s, []string{"waits for a trusted file"}, nil)
	v.Foreman.Refused, v.Foreman.RefusedUnread = nil, "bad file"
	has(t, start(t, 120, 30, v).cardState(ready).text.s, []string{"cannot tell if claims wait"}, nil)
}

func TestAnUnreadableRefusalIsSaid(t *testing.T) {
	v := foremanTestView(view.ForemanRunning)
	v.Foreman.RefusedUnread = "foreman.context: unexpected end of JSON input"
	m := start(t, 170, 40, v)
	has(t, plain(press(m, "M")), []string{"claims wait not known", "Cannot read whether claims wait"}, nil)
	has(t, flat(press(m, "f")), []string{"unexpected end of JSON input"}, nil)
}
