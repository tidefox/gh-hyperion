package tui

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/view"
)

type countingSource struct{ reloads int }

func (s *countingSource) Reload() (view.View, bool, error) {
	s.reloads++
	return testView(), true, nil
}

// The clock ticks before a slow first load is back: it must not start a second one beside it.
func TestATickDuringTheFirstLoadStartsNoSecondOne(t *testing.T) {
	src := &countingSource{}
	m := New(Options{Source: src, Interval: time.Millisecond})
	t.Cleanup(m.Close)
	_, cmd := m.Update(tickMsg(time.Now()))
	runAll(cmd)
	if src.reloads != 0 {
		t.Errorf("a tick started %d loads while the first was still going", src.reloads)
	}
	next, _ := m.Update(viewMsg{v: testView(), changed: true})
	_, cmd = next.(Model).Update(tickMsg(time.Now()))
	runAll(cmd)
	if src.reloads != 1 {
		t.Errorf("a tick after the first load started %d loads, not 1", src.reloads)
	}
}

func runAll(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	if b, ok := cmd().(tea.BatchMsg); ok {
		for _, c := range b {
			runAll(c)
		}
	}
}
