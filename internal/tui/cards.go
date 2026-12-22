package tui

import (
	"fmt"
	"regexp"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The card of an item in Needs you: enter on it (or a click) says why it waits, from the
// latest needs_you entry of its journal, and offers what the operator can do about it. A
// ruling (docs/adr/0020-ticket-fields-and-a-ruling-state.md) is the question, its lettered
// choices and a free-text one; any other kind is its reason and the acts that fit. A pick
// goes to the palette's confirm step, so the exact hyp line is shown and runs only on a yes
// (ADR 0027, rule 3).
//
// A question offers choices by writing them at its end, lettered from a, as
// "a) one b) two (recommended)" or "(a) one (b) two". A question without them has only the
// free-text choice.

// reportedKind is the Needs you kind of a lane's own `hyp lane report`.
const reportedKind = "blocked"

// maxChoices keeps the letters of the choices, and the free one after them, clear of q.
const maxChoices = 8

// choiceCard is the open card; item is empty when none is.
type choiceCard struct {
	item, name, title string
	lane              bool   // the item holds a lane
	kind, reason      string // of the pending needs_you entry; both empty when there is none
	answer            string // the ruling already given, while the snapshot still shows the item
	err               error
	top               int // the first line drawn
}

type choice struct {
	text        string
	recommended bool
}

var (
	choiceMark      = regexp.MustCompile(`(?:^|\s)(?:\(([a-h])\)|([a-h])\))\s+`)
	recommendedMark = regexp.MustCompile(`(?i)\s*\(recommended\)`)
)

// parseChoices splits a question into what it asks and the choices lettered in it. With
// fewer than two, in order from a, or with an empty one, it is all question.
func parseChoices(q string) (string, []choice) {
	q = clean(q)
	var marks [][]int // start and end of each marker, in letter order
	for _, m := range choiceMark.FindAllStringSubmatchIndex(q, -1) {
		from := m[2]
		if from < 0 {
			from = m[4]
		}
		if len(marks) < maxChoices && q[from] == byte('a'+len(marks)) {
			marks = append(marks, m[:2])
		}
	}
	if len(marks) < 2 {
		return q, nil
	}
	var out []choice
	for i, m := range marks {
		end := len(q)
		if i+1 < len(marks) {
			end = marks[i+1][0]
		}
		s := q[m[1]:max(m[1], end)]
		c := choice{recommended: recommendedMark.MatchString(s)}
		s = strings.Trim(recommendedMark.ReplaceAllString(s, ""), " ,;")
		if i+1 < len(marks) {
			s = strings.TrimRight(strings.TrimSuffix(s, " or"), " ,;")
		}
		if c.text = s; s == "" {
			return q, nil
		}
		out = append(out, c)
	}
	return strings.TrimSpace(q[:marks[0][0]]), out
}

// answerAct is `hyp ruling`; its text is the chosen option or what the operator typed.
var answerAct = act{name: "ruling", item: true, ask: "your ruling", needed: true, args: func(dir, item, text string) []string {
	return []string{"ruling", "-C", dir, "--answer", text, item}
}}

func actNamed(name string) act {
	for _, a := range acts {
		if a.name == name {
			return a
		}
	}
	return act{}
}

// openChoice opens the card of the selected item if it is in Needs you.
func (m *Model) openChoice() bool {
	it, ok := m.Selected()
	if !ok || m.lanes == nil || it.Status != view.GroupNeedsYou {
		return false
	}
	m.choice = choiceCard{item: it.ID, name: orElse(it.Ref, it.ID), title: it.Title, lane: it.Lane != ""}
	m.readChoice()
	return true
}

// readChoice reads from the journal why the card's item waits.
func (m *Model) readChoice() {
	c := &m.choice
	c.kind, c.reason, c.answer, c.err = "", "", "", nil
	log, err := m.lanes(c.item)
	if err != nil {
		c.err = err
		return
	}
	entries, err := log.jr.Read(log.project, log.item)
	if err != nil {
		c.err = err
		return
	}
	c.kind, c.reason, c.answer = pendingAsk(entries)
}

// pendingAsk is the kind and reason the item waits on, or the answer given since. A claim or
// an override ends a wait, as for the commands (pendingNeedsYou).
func pendingAsk(entries []journal.Entry) (kind, reason, answer string) {
	str := func(e journal.Entry, k string) string { s, _ := e.Fields[k].(string); return s }
	for i := len(entries) - 1; i >= 0; i-- {
		switch e := entries[i]; e.Kind {
		case lanerec.KindNeedsYou:
			return str(e, "failure_kind"), str(e, "reason"), ""
		case lanerec.KindRuling:
			return "", "", str(e, "answer")
		case lanerec.KindClaim, lanerec.KindOverride:
			return "", "", ""
		}
	}
	return "", "", ""
}

// refreshChoice keeps the open card current, and closes it when its item has left Needs you.
func (m *Model) refreshChoice() {
	if m.choice.item == "" {
		return
	}
	for _, g := range m.v.Groups {
		if g.Name != view.GroupNeedsYou {
			continue
		}
		for _, it := range g.Items {
			if it.ID == m.choice.item {
				m.choice.title, m.choice.lane = it.Title, it.Lane != ""
				m.readChoice()
				return
			}
		}
	}
	m.choice = choiceCard{}
}

// overridable says whether `hyp lane override` lifts this wait: a lane's own report, or the
// same failure twice. The command has the last word.
func (c choiceCard) overridable() bool {
	return c.lane && (c.kind == reportedKind ||
		foreman.IsWakeable(c.kind) && strings.Contains(c.reason, "same failure twice"))
}

// cardLine is one drawn line of the card; key is what a click on it presses.
type cardLine struct{ s, key string }

func (m Model) choiceBody() []cardLine {
	t, c := m.theme, m.choice
	var out []cardLine
	add := func(key, mark, s string, style func(...string) string) {
		for _, l := range wrapped(mark, s, max(1, m.w-2)) {
			if style != nil {
				l = style(l)
			}
			out = append(out, cardLine{" " + l, key})
		}
	}
	blank := func() { out = append(out, cardLine{}) }
	add("", "", c.name+" "+c.title, t.Group.Render)
	blank()
	switch {
	case c.err != nil:
		add("", "", "cannot read the journal: "+c.err.Error(), t.Alarm.Render)
	case c.answer != "":
		add("", "", "answered: "+c.answer, t.Good.Render)
		add("", "", "the board moves on screen at the foreman's next tick", t.Muted.Render)
		return out
	case c.kind == foreman.KindRuling:
		ask, opts := parseChoices(c.reason)
		add("", "", ask, nil)
		blank()
		for i, o := range opts {
			key := string(rune('a' + i))
			text := o.text
			if o.recommended {
				// wrapped collapses runs of spaces, so the mark is set off after it.
				lines := wrapped(key+") ", text+" (recommended)", max(1, m.w-2))
				for _, l := range lines {
					out = append(out, cardLine{" " + strings.Replace(l, " (recommended)", "  "+t.Good.Render("(recommended)"), 1), key})
				}
				continue
			}
			add(key, key+") ", text, nil)
		}
		free := string(rune('a' + len(opts)))
		add(free, free+") ", "something else"+t.Glyphs.Ellipsis, nil)
		return out
	case c.kind == "" && c.reason == "":
		add("", "", "no record on this host of why it needs you", t.Muted.Render)
	default:
		add("", "", c.kind+": "+c.reason, nil)
	}
	blank()
	if c.overridable() {
		add("o", "o) ", "override, with a reason", nil)
	}
	if c.lane {
		add("x", "x) ", "stop the lane", nil)
	}
	return out
}

func pickID(line int) string { return fmt.Sprintf("pick-%d", line) }

// choiceLines is the card in place of the main view.
func (m Model) choiceLines() []string {
	body := m.choiceBody()
	var out []string
	for i := m.choice.top; i < len(body) && len(out) < m.listHeight(); i++ {
		s := ansi.Truncate(body[i].s, m.w, m.theme.Glyphs.Ellipsis)
		if body[i].key != "" {
			s = m.zone.Mark(pickID(len(out)), s)
		}
		out = append(out, s)
	}
	return out
}

func (m *Model) scrollChoice(d int) {
	m.choice.top = max(0, min(m.choice.top+d, len(m.choiceBody())-m.listHeight()))
}

// cardView is the card as a pane.
type cardView struct{}

func (cardView) lines(m Model, _ int) []string { return m.choiceLines() }

// own is the letters the card offers, which come before the table's keys.
func (cardView) own(m Model) []binding {
	var keys []string
	for _, l := range m.choiceBody() {
		if l.key != "" {
			keys = append(keys, l.key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return []binding{{actPick, keys, "letter"}}
}

func (cardView) does(m Model, a action) string {
	switch a {
	case actPick:
		return "choose"
	case actMove:
		return "scroll"
	case actBack:
		return "back"
	case actOpen:
		if it, ok := m.Selected(); ok && m.streamable(it) {
			return "stream"
		}
	}
	return ""
}

func (cardView) run(m *Model, a action, key string) tea.Cmd {
	switch a {
	case actPick:
		m.pick(key)
	case actMove:
		if back1(key) {
			m.scrollChoice(-1)
		} else {
			m.scrollChoice(1)
		}
	case actBack:
		m.choice = choiceCard{}
	case actOpen:
		if cmd, ok := m.openStream(); ok {
			m.choice = choiceCard{}
			return cmd
		}
	}
	return nil
}

func (cardView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	m.choiceMouse(msg)
	return nil
}

// pick takes the card's choice or act under key, if it offers one: the palette then shows the
// command, or asks for its text first.
func (m *Model) pick(key string) {
	offered := false
	for _, l := range m.choiceBody() {
		offered = offered || l.key == key
	}
	if !offered || key == "" {
		return
	}
	c := m.choice
	p := palette{step: paletteAsk, item: c.item, name: c.name}
	switch {
	case c.kind != foreman.KindRuling && key == "o":
		p.act = actNamed("override")
		m.palette = p
	case c.kind != foreman.KindRuling:
		p.act = actNamed("stop")
		m.palette = p
		m.confirm()
	default:
		p.act = answerAct
		m.palette = p
		_, opts := parseChoices(c.reason)
		if i := int(key[0] - 'a'); i < len(opts) {
			m.palette.text = opts[i].text
			m.confirm()
		}
	}
}

// choiceMouse takes the mouse while the card is open: a click on a choice picks it.
func (m *Model) choiceMouse(msg tea.MouseMsg) {
	if msg.Action != tea.MouseActionPress {
		return
	}
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		m.scrollChoice(-1)
	case tea.MouseButtonWheelDown:
		m.scrollChoice(1)
	case tea.MouseButtonLeft:
		body := m.choiceBody()
		for i := 0; i < m.listHeight() && m.choice.top+i < len(body); i++ {
			key := body[m.choice.top+i].key
			if z := m.zone.Get(pickID(i)); key != "" && z != nil && z.InBounds(msg) {
				m.pick(key)
				return
			}
		}
	}
}

// onBoardCursor says whether msg is over the board's selected card.
func (m Model) onBoardCursor(msg tea.MouseMsg) bool {
	for line := 0; line < cardLines; line++ {
		if z := m.zone.Get(cardID(m.bd.col, m.bd.row, line)); z != nil && z.InBounds(msg) {
			return true
		}
	}
	return false
}
