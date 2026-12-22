package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	tea "charm.land/bubbletea/v2"
)

// The full harness (docs/adr/0031, point 3): `o` opens the conductor's conversation in the
// harness's own interface, where its own permission prompts apply: in Rex, in a pane beside
// the UI; in any other terminal, in place of the UI, which comes back when it closes. The UI
// presses no key in it, and sends the conversation nothing while it is open there (talk.go).

// Rex runs the rex CLI with args and returns what it printed.
type Rex func(args ...string) ([]byte, error)

const (
	// conductorLabel marks such a pane, per project and conversation. It must not start with
	// "hyp:", which the foreman reads as a lane's pane.
	conductorLabel = "hyp-conductor:"
	rexTimeout     = 5 * time.Second
)

type conductorState struct {
	rex    Rex
	getenv func(string) string
	busy   bool   // the harness is being opened: no second one, and nothing sent meanwhile
	note   string // what the last request did, shown until the next key
	// tty is the input Run reads itself, to be let go of while the harness has the terminal;
	// nil where Bubbletea reads the terminal.
	tty *termInput
	// inPlace runs the harness in place of the UI; tea.Exec when nil.
	inPlace func(tea.ExecCommand, tea.ExecCallback) tea.Cmd
}

// conductorMsg is a finished request's answer.
type conductorMsg struct{ note string }

func execRexCLI(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), rexTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "rex", args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		err = errors.New(clean(string(exit.Stderr)))
	}
	return out, err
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

// harnessInPlace gives the terminal to the harness until it ends.
func (m *Model) harnessInPlace(session, dir string, argv []string) tea.Cmd {
	c := &m.conductor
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

// openHarness opens the conversation in the full harness: in Rex in a pane beside the UI, or
// by focusing the one there is, else in place of the UI.
func (m *Model) openHarness(session string) tea.Cmd {
	c := &m.conductor
	if session == "" {
		return nil
	}
	argv, dir := m.talk.api.Harness(session)
	anchor := c.getenv("REX_BLOCK")
	switch {
	case len(argv) == 0:
		return nil
	case m.talk.running != nil && m.talk.running.session == session:
		c.note = "a turn is running: wait for it, or ctrl+x stops it"
		return nil
	case c.busy:
		return nil
	case anchor == "":
		return m.harnessInPlace(session, dir, argv)
	}
	c.busy, c.note = true, "opening the full harness"+m.theme.Glyphs.Ellipsis
	rex, label := c.rex, m.harnessLabel(session)
	return func() tea.Msg { return conductorMsg{note: runHarness(rex, anchor, label, dir, argv)} }
}

// runHarness does one request and says what happened.
func runHarness(rex Rex, anchor, label, dir string, argv []string) string {
	block, err := findBlock(rex, label)
	if err != nil {
		// Not knowing whether one is open, opening another could make a second.
		return "cannot list Rex panes: " + err.Error()
	}
	if block != "" {
		if _, err := rex("block", "focus", block); err != nil {
			return "cannot focus the full harness: " + err.Error()
		}
		return "full harness focused"
	}
	args := append([]string{"split", "-b", anchor, "--split", "right", "--label", label, "--cwd", dir, "--"}, argv...)
	if _, err := rex(args...); err != nil {
		return "cannot open the full harness: " + err.Error()
	}
	return "full harness opened: close it before you send more here"
}

// findBlock is the id of the block labelled label in any session, "" when there is none.
func findBlock(rex Rex, label string) (string, error) {
	raw, err := rex("session", "ls", "--json")
	if err != nil {
		return "", err
	}
	var sv struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &sv); err != nil {
		return "", fmt.Errorf("rex session ls: %w", err)
	}
	for _, s := range sv.Sessions {
		raw, err := rex("block", "ls", "-s", s.SessionID, "--json")
		if err != nil {
			return "", err
		}
		var bv struct {
			Blocks []struct {
				BlockID string `json:"block_id"`
				Label   string `json:"label"`
			} `json:"blocks"`
		}
		if err := json.Unmarshal(raw, &bv); err != nil {
			return "", fmt.Errorf("rex block ls: %w", err)
		}
		for _, b := range bv.Blocks {
			if b.Label == label {
				return b.BlockID, nil
			}
		}
	}
	return "", nil
}
