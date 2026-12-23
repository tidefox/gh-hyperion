package tui

import (
	"errors"
	"io"
	"os/exec"

	tea "charm.land/bubbletea/v2"
)

// The full harness (docs/adr/0031, point 3, as docs/adr/0034 changes it): `o` opens the
// conductor's conversation in the harness's own interface, where its own permission prompts
// apply, in place of the UI, which comes back when it ends. Nothing is sent meanwhile.

type conductorState struct {
	busy bool   // the harness has the UI's place: no second one, and nothing sent
	note string // what the last request did, shown until the next key
	// tty is the input Run reads itself, to be let go of while the harness has the terminal;
	// nil where Bubbletea reads the terminal.
	tty *termInput
	// inPlace runs the harness in place of the UI; tea.Exec when nil.
	inPlace func(tea.ExecCommand, tea.ExecCallback) tea.Cmd
}

// harnessExec is the harness run in place of the UI. Bubbletea leaves the screen before Run
// and takes it back after.
type harnessExec struct {
	*exec.Cmd
	tty *termInput
}

func (h harnessExec) Run() (err error) {
	if h.tty != nil {
		defer func() { err = errors.Join(err, h.tty.takeBack()) }()
		if err := h.tty.letGo(); err != nil {
			return err
		}
	}
	return h.Cmd.Run()
}

// The Set methods leave alone what is set already, as Bubbletea's own do.
func (h harnessExec) SetStdin(r io.Reader) {
	if h.Stdin == nil {
		h.Stdin = r
	}
}

func (h harnessExec) SetStdout(w io.Writer) {
	if c, ok := w.(crlfOutput); ok {
		w = c.File // a process writes to the terminal itself, not through a pipe
	}
	if h.Stdout == nil {
		h.Stdout = w
	}
}

func (h harnessExec) SetStderr(w io.Writer) {
	if h.Stderr == nil {
		h.Stderr = w
	}
}

// harnessClosedMsg says the harness that had the UI's place has ended.
type harnessClosedMsg struct {
	session string
	err     error
}

func (msg harnessClosedMsg) take(m *Model) tea.Cmd {
	m.conductor.busy, m.conductor.note = false, "back from the full harness"
	if msg.err != nil {
		m.conductor.note = "the full harness: " + clean(msg.err.Error())
	}
	if t := m.talk.byID[msg.session]; t != nil {
		t.note("opened in the full harness: what was said there is not drawn here")
	}
	return m.listTalks()
}

// openHarness gives the terminal to the harness, on the conversation, until it ends.
func (m *Model) openHarness(session string) tea.Cmd {
	c := &m.conductor
	if session == "" {
		return nil
	}
	argv, dir := m.talk.api.Harness(session)
	switch {
	case len(argv) == 0:
		return nil
	case m.talk.running != nil && m.talk.running.session == session:
		c.note = "a turn is running: wait for it, or ctrl+x stops it"
		return nil
	case c.busy:
		return nil
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	if c.tty != nil {
		// The terminal itself, not the input Bubbletea was given.
		cmd.Stdin = c.tty.src
	}
	run := c.inPlace
	if run == nil {
		run = tea.Exec
	}
	c.busy = true
	return run(harnessExec{Cmd: cmd, tty: c.tty}, func(err error) tea.Msg {
		return harnessClosedMsg{session: session, err: err}
	})
}
