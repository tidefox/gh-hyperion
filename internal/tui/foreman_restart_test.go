package tui

import (
	"errors"
	"fmt"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/view"
)

type fakeRestarter struct {
	err    error
	starts int
}

func (f *fakeRestarter) Restart() error { f.starts++; return f.err }
func (f *fakeRestarter) Why() string    { return "panic: acme widget" }

// saw gives the model a View whose foreman is in state, of the run n, and carries out the
// restart that comes of it.
func saw(m Model, state string, n int) Model {
	v := foremanTestView(state)
	v.Foreman.Run.Since = testNow.Add(time.Duration(n-100) * time.Minute)
	next, cmd := m.Update(viewMsg{v: v, changed: true})
	return restartDeliver(next.(Model), cmd)
}

func restartDeliver(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			m = restartDeliver(m, c)
		}
	case restartMsg:
		m = send(m, msg)
	}
	return m
}

func restarting(t *testing.T, f *fakeRestarter) Model {
	t.Helper()
	m := New(Options{Theme: NewTheme(PlainGlyphs()), Now: func() time.Time { return testNow }, Restart: f})
	t.Cleanup(m.Close)
	return send(m, tea.WindowSizeMsg{Width: 120, Height: 30})
}

func TestAForemanThatEndsIsRestartedThreeTimesThenTheReasonShows(t *testing.T) {
	f := &fakeRestarter{}
	m := saw(restarting(t, f), view.ForemanRunning, 0)
	for run := range 3 {
		m = saw(m, view.ForemanEnded, run)
		m = saw(m, view.ForemanEnded, run) // the same end, read again
		if f.starts != run+1 {
			t.Fatalf("after end %d: %d starts", run+1, f.starts)
		}
		m = saw(m, view.ForemanRunning, run+1)
	}
	has(t, plain(press(m, "f")), nil, []string{"panic: acme widget"})
	m = saw(m, view.ForemanEnded, 3)
	m = saw(m, view.ForemanEnded, 3)
	if f.starts != 3 {
		t.Errorf("starts %d", f.starts)
	}
	has(t, plain(press(m, "f")), []string{"ended again after 3 restarts", "panic: acme widget"}, nil)
}

// A run that began and ended between two reads is restarted too.
func TestAForemanStartedAndEndedSinceTheUIOpenedIsRestarted(t *testing.T) {
	f := &fakeRestarter{}
	m := saw(restarting(t, f), view.ForemanStopped, 0)
	saw(m, view.ForemanEnded, 1)
	if f.starts != 1 {
		t.Errorf("starts %d", f.starts)
	}
}

func TestAStoppedForemanOrOneThatHadEndedIsNotRestarted(t *testing.T) {
	for name, states := range map[string][]string{
		"stopped":                 {view.ForemanRunning, view.ForemanStopped},
		"ended before it opened":  {view.ForemanEnded, view.ForemanEnded},
		"ended, then not knowing": {"", view.ForemanEnded},
	} {
		f := &fakeRestarter{}
		m := restarting(t, f)
		for _, s := range states {
			m = saw(m, s, 0)
		}
		if f.starts != 0 {
			t.Errorf("%s: starts %d", name, f.starts)
		}
	}
}

func TestARestartThatIsRefusedIsNotTriedAgain(t *testing.T) {
	f := &fakeRestarter{err: fmt.Errorf("%w: its end time had passed", ErrNotRestarted)}
	m := saw(restarting(t, f), view.ForemanRunning, 0)
	m = saw(saw(m, view.ForemanEnded, 0), view.ForemanEnded, 0)
	if f.starts != 1 {
		t.Errorf("starts %d", f.starts)
	}
	has(t, plain(press(m, "f")), []string{"not restarted: its end time had passed"}, nil)
}

func TestARestartThatCannotStartIsTriedThreeTimes(t *testing.T) {
	f := &fakeRestarter{err: errors.New("it did not start: no harness")}
	m := saw(restarting(t, f), view.ForemanRunning, 0)
	for range 5 {
		m = saw(m, view.ForemanEnded, 0)
	}
	if f.starts != 3 {
		t.Errorf("starts %d", f.starts)
	}
	has(t, plain(press(m, "f")), []string{"3 restarts", "no harness"}, nil)
}

func TestWithNoRestarterNothingIsRestarted(t *testing.T) {
	m := saw(start(t, 100, 24, foremanTestView(view.ForemanRunning)), view.ForemanEnded, 0)
	has(t, plain(press(m, "f")), []string{"ended without a stop"}, []string{"restart"})
}
