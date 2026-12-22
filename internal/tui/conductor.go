package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The full harness (docs/adr/0031, point 3): `o` opens the conductor's conversation in the
// harness's own interface, in a Rex pane beside the UI, where its own permission prompts
// apply. The UI presses no key in it, and sends the conversation nothing while the pane is
// there (talk.go).

// Rex runs the rex CLI with args and returns what it printed.
type Rex func(args ...string) ([]byte, error)

const (
	// conductorLabel marks such a pane, per project and conversation. It must not start with
	// "hyp:", which the foreman reads as a lane's pane.
	conductorLabel = "hyp-conductor:"
	rexTimeout     = 5 * time.Second
	titleCells     = 80
)

type conductorState struct {
	rex    Rex
	getenv func(string) string
	busy   bool   // a request is in flight: a second one could open a second pane
	note   string // what the last request did, shown until the next key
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

// openHarness opens the conversation in the full harness, or focuses its pane.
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
	case anchor == "":
		c.note = "outside Rex, run it yourself: " + strings.Join(argv, " ") + "  (in " + dir + ")"
		return nil
	case c.busy:
		return nil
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

// askedItem is the item on screen: the one whose output is being read, else the selected one.
func (m Model) askedItem() (view.Item, bool) {
	if !m.reading() {
		return m.Selected()
	}
	for _, g := range m.v.Groups {
		for _, it := range g.Items {
			if it.ID == m.pane.log.item {
				return it, true
			}
		}
	}
	return view.Item{ID: m.pane.log.item}, true
}

// contextLine is what `a` puts in the text box about an item: one line with no control
// characters.
func contextLine(it view.Item) string {
	s := "Item " + it.ID
	var about []string
	for _, a := range []string{it.Ref, it.Status} {
		if a != "" {
			about = append(about, a)
		}
	}
	if len(about) > 0 {
		s += " (" + strings.Join(about, ", ") + ")"
	}
	return clean(s+": "+ansi.Truncate(clean(it.Title), titleCells, "...")) + " "
}
