package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The conductor (docs/adr/0030-conductor-beside-ui.md) is the operator's own Claude Code, in a
// Rex pane beside the UI. `c` opens or focuses it; `a` also types the selected item into its
// input. The UI never presses a key in it: what is typed is the operator's to submit.

// Rex runs the rex CLI with args and returns what it printed.
type Rex func(args ...string) ([]byte, error)

const (
	// conductorLabel marks the pane, per project. It must not start with "hyp:", which the
	// foreman reads as a lane's pane.
	conductorLabel = "hyp-conductor:"
	rexTimeout     = 5 * time.Second
	titleCells     = 80
)

// dialogWords are what Claude Code shows in dialogs that foreman.LooksLikePrompt does not
// look for. A typed digit can answer a dialog, so nothing is typed into one.
var dialogWords = []string{"do you trust", "trust this folder", "enter to confirm", "enter to select"}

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

// openConductor opens or focuses the conductor; with ask it also types the selected item
// into it.
func (m *Model) openConductor(ask bool) tea.Cmd {
	c := &m.conductor
	anchor := c.getenv("REX_BLOCK")
	switch {
	case anchor == "":
		c.note = "the conductor needs Rex: run hyp ui in a Rex pane"
		return nil
	case c.busy:
		return nil
	case !m.haveV:
		c.note = "still reading the state directory"
		return nil
	}
	line := ""
	if ask {
		it, ok := m.askedItem()
		if !ok {
			c.note = "ask the conductor acts on an item: select one first"
			return nil
		}
		line = contextLine(it)
	}
	dir, err := filepath.Abs(m.dir)
	if err != nil {
		c.note = "cannot find the project directory: " + err.Error()
		return nil
	}
	c.busy, c.note = true, "looking for the conductor"+m.theme.Glyphs.Ellipsis
	rex, label := c.rex, conductorLabel+m.v.Project
	return func() tea.Msg { return conductorMsg{note: runConductor(rex, anchor, label, dir, line)} }
}

// runConductor does one request and says what happened. An empty line types nothing.
func runConductor(rex Rex, anchor, label, dir, line string) string {
	block, err := findBlock(rex, label)
	if err != nil {
		// Not knowing whether one is open, opening another could make a second.
		return "cannot list Rex panes: " + err.Error()
	}
	if block == "" {
		if _, err := rex("split", "-b", anchor, "--split", "right", "--label", label, "--cwd", dir, "--", "claude", "/hyp"); err != nil {
			return "cannot open the conductor: " + err.Error()
		}
		if line != "" {
			// Claude is still starting: text typed now could be lost or answer its trust dialog.
			return "conductor opened; nothing typed yet: press a again once it is ready"
		}
		return "conductor opened"
	}
	if _, err := rex("block", "focus", block); err != nil {
		return "cannot focus the conductor: " + err.Error()
	}
	if line == "" {
		return "conductor focused"
	}
	screen, err := rex("capture", "-b", block, "--trim")
	if err != nil {
		return "nothing typed: cannot read the conductor's screen: " + err.Error()
	}
	if atDialog(string(screen)) {
		return "nothing typed: the conductor is at a dialog; answer it first"
	}
	if _, err := rex("send", "-b", block, line); err != nil {
		return "cannot type into the conductor: " + err.Error()
	}
	return "typed into the conductor, not submitted"
}

func atDialog(screen string) bool {
	if foreman.LooksLikePrompt(screen) {
		return true
	}
	lines := strings.Split(strings.TrimRight(screen, "\n \t"), "\n")
	tail := strings.ToLower(strings.Join(lines[max(0, len(lines)-12):], "\n"))
	for _, w := range dialogWords {
		if strings.Contains(tail, w) {
			return true
		}
	}
	return false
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

// askedItem is the item on screen: the one whose output is shown, else the selected one.
func (m Model) askedItem() (view.Item, bool) {
	if m.pane.log == nil {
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

// contextLine is what is typed about an item: one line with no control characters, so that
// nothing in a title can submit it.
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
