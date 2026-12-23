package tui

import (
	"fmt"
	"strings"
	"time"
)

// The one place where a yes is taken (ADR 0027, rule 3; ADR 0031, point 4). A command that
// writes is first an ask: the palette's, the note box's or a card's. Each view marks the lines a
// yes needs read (markAsk), and every key or click that means yes goes through takeYes, which
// takes it only when
//   - that ask is the one that has the keys (waiting),
//   - its marked lines are on the screen as it is drawn now (shown), and
//   - both have been so for a moment, so that a double press, a held key or a word being typed
//     never answers what has just come up.

// yesAfter is how long an ask has the keys and is on screen before a yes to it counts. Run sets
// it; a Model made by a test waits for nothing unless told to.
const yesAfter = 400 * time.Millisecond

// The asks there is one of. A card's is cardAsk.
const (
	actAsk  = "act"
	noteAsk = "note"
)

func cardAsk(c *proposal) string { return fmt.Sprintf("card %p", c) }

// heldAsk is the ask that has the keys and is on screen, and since when.
type heldAsk struct {
	id    string
	since time.Time
}

// waiting is the ask a yes given now would be to, "" for none.
func (m Model) waiting() string {
	switch {
	case m.palette.step == paletteConfirm:
		return actAsk
	case m.noting():
		if d := m.note.drafts[m.note.on]; d != nil && d.step == noteConfirm {
			return noteAsk
		}
	case m.focused() == pane(talkView{}):
		if c := m.answering(); c != nil {
			return cardAsk(c)
		}
	}
	return ""
}

// syncAsked notes when another ask came up.
func (m *Model) syncAsked() {
	if m.settle == 0 {
		return // nothing is timed
	}
	id := m.waiting()
	if id != "" && !m.shown(id) {
		id = ""
	}
	if id != m.asked.id {
		m.asked = heldAsk{id: id, since: m.now()}
	}
}

// takeYes says whether a yes to the ask counts. When it does not, the bottom line says why.
func (m *Model) takeYes(id string) bool {
	switch now := m.now(); {
	case id != m.waiting():
		m.conductor.note = "nothing run: that no longer waits for a yes"
	case !m.shown(id):
		m.conductor.note = "nothing run: bring the whole command on screen first (scroll, or a larger terminal)"
	case now.Sub(m.asked.since) < m.settle:
		m.asked.since = now // a held key never gets through
		m.conductor.note = "nothing run: that has just come up. Read it, then answer again"
	default:
		return true
	}
	return false
}

// shown says whether all the ask needs read is on screen.
func (m Model) shown(id string) bool {
	body := strings.Join(m.body(), "\n")
	return strings.Contains(body, askMark(id, "from")) && strings.Contains(body, askMark(id, "to"))
}

// markAsk marks lines, drawn one under the other, as what must be on screen for a yes to the
// ask. Like the cursor's (input.go) the marks take no cells, a line left out takes its mark with
// it, and dropAsks takes them off the drawn screen.
func markAsk(id string, lines []string) {
	if n := len(lines); n > 0 {
		lines[n-1] = askMark(id, "to") + lines[n-1]
		lines[0] = askMark(id, "from") + lines[0]
	}
}

const (
	askOpen  = "\x1b_hyp-ask;"
	askClose = "\x1b\\"
)

func askMark(id, end string) string { return askOpen + id + ";" + end + askClose }

func dropAsks(screen string) string {
	var out strings.Builder
	for {
		before, rest, found := strings.Cut(screen, askOpen)
		out.WriteString(before)
		if !found {
			return out.String()
		}
		_, screen, _ = strings.Cut(rest, askClose)
	}
}
