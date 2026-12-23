package tui

import (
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

// withOld is a UI whose list has one conversation, s-old.
func withOld(t *testing.T) (Model, *fakeTalker) {
	t.Helper()
	f := &fakeTalker{list: []TalkRef{{ID: "s-old", Title: "widget colours", Updated: testNow}}}
	return talking(t, 120, 30, f, nil, Options{}), f
}

func TestOTakesTheUIsPlaceAndReturns(t *testing.T) {
	m, f := withOld(t)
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
	if len(f.sent) != 1 {
		t.Errorf("after it closed: sent %q", f.sent)
	}
}

func TestOWaitsForABusySession(t *testing.T) {
	m, _ := withOld(t)
	m.conductor.inPlace = func(tea.ExecCommand, tea.ExecCallback) tea.Cmd {
		t.Error("opened")
		return nil
	}
	m = do(m, "g", "down", "enter", "esc")
	m.talk.running = m.talk.cur
	if m = do(m, "o"); !strings.Contains(plain(m), "a turn is running") {
		t.Errorf("no note:\n%s", plain(m))
	}
}

func TestOIsHintedOnlyOnAConversationAndAIsGone(t *testing.T) {
	m, _ := withOld(t)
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
	m, f := withOld(t)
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
