package tui

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// fakeRex records the rex commands run; open says a pane with the label is already there.
type fakeRex struct {
	calls   [][]string
	open    bool
	label   string
	listErr error
}

func (f *fakeRex) run(args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	switch strings.Join(args[:min(2, len(args))], " ") {
	case "session ls":
		return []byte(`{"sessions":[{"session_id":"s1"}]}`), f.listErr
	case "block ls":
		if f.open {
			return []byte(`{"blocks":[{"block_id":"b9","label":"` + f.label + `"}]}`), nil
		}
		return []byte(`{"blocks":[{"block_id":"b1","label":"hyp:PVTI_n1"}]}`), nil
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

func TestTheFullHarnessOpensOnceAndPressesNothing(t *testing.T) {
	argv := []string{"claude", "--resume", "s-1"}
	f := &fakeRex{}
	runHarness(f.run, "b0", "hyp-conductor:p:s-1", "/w", argv)
	want := []string{"split", "-b", "b0", "--split", "right", "--label", "hyp-conductor:p:s-1", "--cwd", "/w", "--", "claude", "--resume", "s-1"}
	if got := f.ran("split"); !slices.Equal(got, want) {
		t.Errorf("split = %q, want %q", got, want)
	}

	f = &fakeRex{open: true, label: "hyp-conductor:p:s-1"}
	runHarness(f.run, "b0", "hyp-conductor:p:s-1", "/w", argv)
	if f.ran("split") != nil || !slices.Equal(f.ran("block focus"), []string{"block", "focus", "b9"}) ||
		f.ran("send") != nil || f.ran("send-key") != nil {
		t.Errorf("with a pane open: %v", f.calls)
	}

	f = &fakeRex{listErr: errors.New("no server")}
	note := runHarness(f.run, "b0", "hyp-conductor:p:s-1", "/w", argv)
	if f.ran("split") != nil || !strings.Contains(note, "no server") {
		t.Errorf("a failed listing must open nothing: %v %q", f.calls, note)
	}
}

// withOld is a UI outside Rex whose list has one conversation, s-old.
func withOld(t *testing.T, rex *fakeRex) (Model, *fakeTalker) {
	t.Helper()
	f := &fakeTalker{list: []TalkRef{{ID: "s-old", Title: "widget colours", Updated: testNow}}}
	return talking(t, 120, 30, f, nil, Options{Rex: rex.run}), f
}

func TestOutsideRexOTakesTheUIsPlaceAndReturns(t *testing.T) {
	rex := &fakeRex{}
	m, f := withOld(t, rex)
	var ran *exec.Cmd
	var closed tea.ExecCallback
	m.conductor.inPlace = func(c tea.ExecCommand, done tea.ExecCallback) tea.Cmd {
		ran, closed = c.(harnessExec).Cmd, done
		return nil
	}
	// In the box, o may be the start of a message: it opens nothing by itself.
	m = do(m, "g", "down", "enter", "o", "k")
	if ran != nil || m.talk.cur.box.String() != "ok" {
		t.Fatalf("o in the box opened the harness, or was lost: %q", m.talk.cur.box.String())
	}
	m.talk.cur.box = textBox{}
	m = do(m, "esc", "o")
	if ran == nil || !slices.Equal(ran.Args, []string{"claude", "--resume", "s-old"}) || ran.Dir != "/work/acme-widgets" {
		t.Fatalf("ran %+v", ran)
	}
	// Nothing is sent while it is open there.
	m = do(m, "enter", "hello", "enter")
	if len(f.sent) != 0 || m.talk.cur.box.String() != "hello" || !strings.Contains(plain(m), "nothing sent") {
		t.Fatalf("sent %q while the harness was open:\n%s", f.sent, plain(m))
	}
	m = send(m, closed(nil))
	has(t, plain(m), []string{"back from the full harness", "what was said there is not drawn here"}, nil)
	f.results = []TalkResult{{Session: "s-old"}}
	do(m, "enter")
	if len(f.sent) != 1 || len(rex.calls) != 0 {
		t.Errorf("after it closed: sent %q, rex %v", f.sent, rex.calls)
	}
}

func TestOWaitsForABusySession(t *testing.T) {
	for name, block := range map[string]string{"in Rex": "b0", "a plain terminal": ""} {
		rex := &fakeRex{}
		m, _ := withOld(t, rex)
		m.conductor.getenv = func(string) string { return block }
		m.conductor.inPlace = func(tea.ExecCommand, tea.ExecCallback) tea.Cmd {
			t.Errorf("%s: opened", name)
			return nil
		}
		m = do(m, "g", "down", "enter", "esc")
		m.talk.running = m.talk.cur
		m = do(m, "o")
		if len(rex.calls) != 0 || !strings.Contains(plain(m), "a turn is running") {
			t.Errorf("%s: rex %v:\n%s", name, rex.calls, plain(m))
		}
	}
}

func TestOIsHintedOnlyOnAConversationAndAIsGone(t *testing.T) {
	m, _ := withOld(t, &fakeRex{})
	hinted := func(m Model) bool {
		return slices.ContainsFunc(m.bindings(), func(b bound) bool { return b.act == actHarness })
	}
	for name, c := range map[string]struct {
		m    Model
		want bool
	}{
		"an item":            {m, false},
		"the Conductor row":  {do(m, "g"), false},
		"a new conversation": {do(m, "c", "esc"), false},
		"a conversation row": {do(m, "g", "down"), true},
		"in a conversation":  {do(m, "g", "down", "enter", "esc"), true},
		"the board":          {do(m, "g", "down", "b"), false},
	} {
		if got := hinted(c.m); got != c.want {
			t.Errorf("%s: o hinted %v", name, got)
		}
	}
	if got := do(m, "a"); got.talk.focus || got.talk.cur.box.String() != "" {
		t.Error("a still opens the conductor")
	}
}

// The risk: the UI's own reader takes keys meant for the harness, or reads no more once it is
// back. This runs a real program over the input Run makes, with a shell for the harness.
func TestTheHarnessGetsTheKeysAndTheUIGetsThemBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Run reads the console through Bubbletea there")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	dir := t.TempDir()
	m, f := withOld(t, &fakeRex{})
	f.argv, f.dir = []string{"sh", "-c", "touch started; head -n 1 > typed"}, dir
	m = do(m, "g", "down")
	in := newTermInput(r)
	var modes []bool
	in.raw = func(on bool) error { modes = append(modes, on); return nil }
	m.conductor.tty = in

	p := tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(io.Discard))
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	defer p.Kill()
	typed := func(s string) {
		if _, err := w.WriteString(s); err != nil {
			t.Fatal(err)
		}
	}
	until := func(name, want string) {
		t.Helper()
		for start := time.Now(); time.Since(start) < 5*time.Second; time.Sleep(5 * time.Millisecond) {
			if got, err := os.ReadFile(filepath.Join(dir, name)); err == nil && string(got) == want {
				return
			}
		}
		t.Fatalf("%s never held %q", name, want)
	}
	typed("o")
	until("started", "")
	typed("abcdefgh\n")
	until("typed", "abcdefgh\n")
	// Bubbletea reads again once the harness has ended; q is typed until it does.
	for start := time.Now(); time.Since(start) < 5*time.Second; {
		typed("q")
		select {
		case err := <-done:
			if err != nil || !slices.Equal(modes, []bool{false, true}) {
				t.Fatalf("err %v, raw mode set %v", err, modes)
			}
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Fatal("the UI did not read again")
}
