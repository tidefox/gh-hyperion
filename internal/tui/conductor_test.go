package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// fakeRex records the rex commands run; open says a conductor pane is already there.
type fakeRex struct {
	calls   [][]string
	open    bool
	screen  string
	listErr error
}

func (f *fakeRex) run(args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	switch strings.Join(args[:min(2, len(args))], " ") {
	case "session ls":
		return []byte(`{"sessions":[{"session_id":"s1"}]}`), f.listErr
	case "block ls":
		if f.open {
			return []byte(`{"blocks":[{"block_id":"b9","label":"hyp-conductor:` + testView().Project + `"}]}`), nil
		}
		return []byte(`{"blocks":[{"block_id":"b1","label":"hyp:PVTI_n1"}]}`), nil
	}
	if args[0] == "capture" {
		return []byte(f.screen), nil
	}
	return nil, nil
}

// ran is the first call of the rex command named, nil when there was none.
func (f *fakeRex) ran(name string) []string {
	for _, c := range f.calls {
		if c[0] == name || len(c) > 1 && c[0]+" "+c[1] == name {
			return c
		}
	}
	return nil
}

// conduct presses key on the first item and delivers the answer.
func conduct(t *testing.T, f *fakeRex, block, key string) Model {
	t.Helper()
	m := New(Options{Dir: "/w", Theme: NewTheme(PlainGlyphs()), Rex: f.run,
		Getenv: func(string) string { return block }})
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m = send(m, viewMsg{v: testView(), changed: true})
	m = press(m, "g", "down")
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	if cmd != nil {
		next, _ = next.(Model).Update(cmd())
	}
	return next.(Model)
}

func TestConductorOutsideRexRunsNothing(t *testing.T) {
	for _, key := range []string{"c", "a"} {
		f := &fakeRex{}
		m := conduct(t, f, "", key)
		if len(f.calls) != 0 || !strings.Contains(plain(m), "needs Rex") {
			t.Errorf("%s: calls %v, screen:\n%s", key, f.calls, plain(m))
		}
	}
}

func TestConductorOpensOrFocuses(t *testing.T) {
	f := &fakeRex{}
	conduct(t, f, "b0", "c")
	want := []string{"split", "-b", "b0", "--split", "right", "--label", "hyp-conductor:" + testView().Project, "--cwd", "/w", "--", "claude", "/hyp"}
	if got := f.ran("split"); !slices.Equal(got, want) {
		t.Errorf("split = %q, want %q", got, want)
	}

	f = &fakeRex{open: true}
	conduct(t, f, "b0", "c")
	if f.ran("split") != nil || !slices.Equal(f.ran("block focus"), []string{"block", "focus", "b9"}) || f.ran("send") != nil {
		t.Errorf("with a pane open: %v", f.calls)
	}

	f = &fakeRex{listErr: errors.New("no server")}
	m := conduct(t, f, "b0", "c")
	if f.ran("split") != nil || !strings.Contains(plain(m), "no server") {
		t.Errorf("a failed listing must open nothing: %v\n%s", f.calls, plain(m))
	}
}

// The risk: the line is submitted, or answers a dialog, without the operator.
func TestAskTheConductorNeverSubmits(t *testing.T) {
	f := &fakeRex{open: true, screen: "> \n? for shortcuts\n"}
	conduct(t, f, "b0", "a")
	sent := f.ran("send")
	if len(sent) != 4 || sent[2] != "b9" || !strings.HasPrefix(sent[3], "Item PVTI_n1 (") {
		t.Fatalf("send = %q", sent)
	}
	if strings.ContainsAny(sent[3], "\r\n\x1b") || f.ran("send-key") != nil {
		t.Errorf("submitted: %v", f.calls)
	}
	if got := contextLine(view.Item{ID: "PVTI_x", Title: "a\r\nb\x1b[201~\x03c"}); strings.ContainsAny(got, "\r\n\x1b\x03") {
		t.Errorf("control characters in %q", got)
	}

	for name, f := range map[string]*fakeRex{
		"permission prompt": {open: true, screen: "Do you want to proceed?\n 1. Yes\n"},
		"trust dialog":      {open: true, screen: "Do you trust the files in this folder?\n"},
		"just opened":       {},
	} {
		conduct(t, f, "b0", "a")
		if f.ran("send") != nil {
			t.Errorf("%s: typed: %v", name, f.calls)
		}
	}
}
