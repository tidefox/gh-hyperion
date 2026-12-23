package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

func foremanTestView(state string) view.View {
	v := testView()
	v.Foreman.Run = view.ForemanRun{State: state, Since: testNow.Add(-2 * time.Hour), Model: "sonnet", Effort: "high", MaxLanes: 3}
	if state == view.ForemanRunning {
		v.Foreman.Run.PID = 4242
	}
	return v
}

func TestEveryViewSaysWhetherTheForemanRuns(t *testing.T) {
	for state, want := range map[string]string{
		view.ForemanRunning: "foreman running 2h",
		view.ForemanStopped: "foreman stopped 2h",
		view.ForemanEnded:   "foreman ended without a stop, started 2h ago",
	} {
		m := start(t, 170, 30, foremanTestView(state))
		for _, keys := range [][]string{nil, {"b"}, {"T"}, {"f"}, {"?"}, {"ctrl+p"}} {
			if out := plain(press(m, keys...)); !strings.Contains(out, want) {
				t.Errorf("%s after %q lacks %q:\n%s", state, keys, want, out)
			}
		}
	}
	// A narrow terminal shortens it and keeps it, beside the other warnings.
	for state, want := range map[string]string{
		view.ForemanRunning: "running 2h",
		view.ForemanStopped: "stopped 2h",
		view.ForemanEnded:   "ended 2h",
	} {
		v := foremanTestView(state)
		v.Foreman.Halted = &foreman.Pause{Since: testNow}
		has(t, plain(start(t, 80, 24, v)), []string{want, "foreman halted", "1 needs you"}, nil)
	}
	never := testView()
	never.Foreman.Run.State = view.ForemanStopped
	has(t, plain(start(t, 120, 24, never)), []string{"foreman not running"}, nil)
}

func TestForemanPanelShowsTheRunAndItsLog(t *testing.T) {
	v := foremanTestView(view.ForemanRunning)
	for i := range 60 {
		v.Foreman.Run.Log = append(v.Foreman.Run.Log, fmt.Sprintf("2026-12-20T11:00:%02dZ foreman: line %02d", i, i))
	}
	v.Foreman.Run.NoClaim = &view.NoClaim{Time: testNow.Add(-5 * time.Minute), Reason: "nothing claimed: no item is Ready"}
	m := press(start(t, 100, 24, v), "f")
	has(t, plain(m), []string{"model sonnet · effort high · 3 lanes wide", "pid 4242",
		"Last claimed nothing 5m ago: nothing claimed: no item is Ready", "11:00:59  line 59", "s stop"}, []string{"line 00"})

	// Scrolled up, it stays put while the log grows; G follows again.
	m = press(m, "up")
	v.Foreman.Run.Log = append(v.Foreman.Run.Log, "2026-12-20T11:01:00Z foreman: line 60")
	m = send(m, viewMsg{v: v, changed: true})
	has(t, plain(m), []string{"line 58", "scrolled up, 2 lines below"}, []string{"line 59", "line 60"})
	has(t, plain(press(m, "g")), []string{"line 00"}, []string{"line 60"})
	has(t, plain(press(m, "G")), []string{"line 60"}, []string{"scrolled up"})

	if m = press(m, "f"); strings.Contains(plain(m), "pid 4242") {
		t.Errorf("f did not close the panel:\n%s", plain(m))
	}
}

func TestStartAndStopShowTheCommandAndRunOnY(t *testing.T) {
	for state, want := range map[string]string{
		view.ForemanRunning: "hyp foreman stop -C /work/acme-widgets",
		view.ForemanStopped: "hyp foreman start -C /work/acme-widgets",
		view.ForemanEnded:   "hyp foreman start -C /work/acme-widgets",
	} {
		var calls []string
		m := start(t, 100, 24, foremanTestView(state))
		m.dir = "/work/acme-widgets"
		m.exec = func(args []string) (string, error) {
			calls = append(calls, "hyp "+strings.Join(args, " "))
			return "foreman: done", nil
		}
		m = press(m, "f", "s")
		has(t, plain(m), []string{want, "run it? y/n"}, nil)
		if len(calls) != 0 {
			t.Fatalf("%s: ran %q before the yes", state, calls)
		}
		m = do(m, "y")
		if len(calls) != 1 || calls[0] != want {
			t.Fatalf("%s: ran %q, want %q", state, calls, want)
		}
		has(t, plain(press(m, "esc")), []string{"model sonnet"}, []string{"run it?"}) // back to the panel
	}
}

// The palette's filter "stop" is still the lane's stop.
func TestThePaletteHasTheForemansActs(t *testing.T) {
	m := press(start(t, 100, 24, testView()), "ctrl+p")
	has(t, plain(m), []string{foremanStartAct, foremanStopAct}, nil)
	if got := (palette{filter: "stop"}).matches()[0].name; got != "stop" {
		t.Errorf("stop chooses %q", got)
	}
}

func TestAFailedStartShowsItsReason(t *testing.T) {
	m := start(t, 100, 24, foremanTestView(view.ForemanStopped))
	m.exec = func([]string) (string, error) {
		return "foreman start: it did not start: no token for the App\n", errors.New("exit status 1")
	}
	m = do(press(m, "f", "s"), "y")
	has(t, plain(m), []string{"refused or failed", "no token for the App"}, nil)
	has(t, plain(press(m, "esc")), []string{"The last start failed: foreman start: it did not start: no token"}, nil)
}

func TestQuittingSaysThatTheForemanStaysRunning(t *testing.T) {
	m := start(t, 100, 24, foremanTestView(view.ForemanRunning))
	if got := quitNote(m); !strings.Contains(got, "still running (pid 4242)") || !strings.Contains(got, "hyp foreman stop -C .") {
		t.Errorf("note = %q", got)
	}
	// Quitting runs no command: the foreman is left alone.
	m.exec = func(args []string) (string, error) { t.Errorf("ran %q", args); return "", nil }
	if _, cmd := m.Update(keyMsg("q")); cmd == nil {
		t.Fatal("q did nothing")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("q did not quit")
	}
	for _, state := range []string{"", view.ForemanStopped, view.ForemanEnded} {
		if got := quitNote(start(t, 100, 24, foremanTestView(state))); got != "" {
			t.Errorf("%q: note = %q", state, got)
		}
	}
}
