package tui

import (
	"fmt"
	"regexp"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The card (docs/ui-design.md, "Lanes"): the last thing in the conversation of an item that
// waits on the operator, on the needs-you surface. It says why, from the latest needs_you entry
// of the item's journal, and offers what the operator can do about it. A ruling
// (docs/adr/0020-ticket-fields-and-a-ruling-state.md) is the question, its lettered choices and
// a free-text one, and after the answer what was chosen; any other kind is its reason and the
// acts that fit. An item waiting for approval shows its checks and its pull request, and
// offers no way to approve or merge it. A letter answers only while the card has the focus,
// which enter on the item or a click on the card gives it. A pick goes to the palette's
// confirm step, so the exact hyp line is shown and runs only on a yes (ADR 0027, rule 3).
//
// A question offers choices by writing them at its end, lettered from a, as
// "a) one b) two (recommended)" or "(a) one (b) two". A question without them has only the
// free-text choice.

// reportedKind is the Needs you kind of a lane's own `hyp lane report`.
const reportedKind = "blocked"

// maxChoices keeps the letters of the choices, and the free one after them, clear of q.
const maxChoices = 8

// choiceCard is the card of the conversation on screen; item is empty when it has none.
type choiceCard struct {
	item, name   string
	focus        bool   // its letters answer
	lane         bool   // the item holds a lane
	review       bool   // the item is in review
	kind, reason string // of the pending needs_you entry; both empty when there is none
	answer       string // the ruling already given, while the snapshot still shows the item
	asked        string // the question that ruling answered
	pr           *foreman.SnapshotPR
	err          error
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

// cardItem is the item with the ID when it has a card: one in Needs you, or one in review
// with a pull request.
func (m Model) cardItem(id string) (view.Item, bool) {
	for _, g := range m.v.Groups {
		for _, it := range g.Items {
			if it.ID == id {
				return it, it.Status == view.GroupNeedsYou || it.Status == view.GroupInReview && it.PR != nil
			}
		}
	}
	return view.Item{}, false
}

// readCard is the card of the pane's item, with why it waits as the journal says.
func (m Model) readCard(it view.Item) choiceCard {
	c := choiceCard{item: it.ID, name: orElse(it.Ref, it.ID), lane: it.Lane != "",
		review: it.Status == view.GroupInReview, pr: it.PR}
	if c.review {
		return c
	}
	log := m.pane.log
	entries, err := log.jr.Read(log.project, log.item)
	if err != nil {
		c.err = err
		return c
	}
	c.kind, c.reason, c.answer = pendingAsk(entries)
	for i := len(entries) - 1; c.answer != "" && i >= 0; i-- {
		if entries[i].Kind == lanerec.KindNeedsYou {
			c.asked, _ = entries[i].Fields["reason"].(string)
			break
		}
	}
	return c
}

// syncCard keeps the card that of the conversation on screen. The focus stays only while the
// conversation has it and the card asks the same thing, so that a letter never answers a
// question that arrived under it.
func (m *Model) syncCard() {
	var c choiceCard
	if m.pane.log != nil {
		if it, ok := m.cardItem(m.pane.log.item); ok {
			c = m.readCard(it)
			old := m.choice
			c.focus = old.focus && m.pane.focus && old.item == c.item && old.kind == c.kind && old.reason == c.reason
		}
	}
	m.choice = c
	n := len(m.pane.entries)
	if (c.item != "") != (n > 0 && m.pane.entries[n-1].card) {
		m.regroup()
	}
}

// openChoice enters the conversation of the selected item, if it is in Needs you, at its end
// and with the focus on the card.
func (m *Model) openChoice() bool {
	it, ok := m.Selected()
	if !ok || m.lanes == nil || it.Status != view.GroupNeedsYou {
		return false
	}
	if m.pane.log == nil || m.pane.log.item != it.ID {
		log, err := m.lanes(it.ID)
		if err != nil {
			m.err = err
			return true
		}
		m.pane = newStreamPane(log, it)
	}
	m.pane.focus, m.pane.held, m.pane.sel, m.detail = true, false, "", false
	m.choice = m.readCard(it)
	m.choice.focus = true
	m.regroup()
	return true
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

// overridable says whether `hyp lane override` lifts this wait: a lane's own report, or the
// same failure twice. The command has the last word.
func (c choiceCard) overridable() bool {
	return c.lane && (c.kind == reportedKind ||
		foreman.IsWakeable(c.kind) && strings.Contains(c.reason, "same failure twice"))
}

// cardLine is one drawn line of the card; key is what a click on it presses.
type cardLine struct{ s, key string }

// choiceBody is the card at w cells: a blank line, then its lines on the needs-you surface.
// Only the text colours made to be read on that surface are used on it.
func (m Model) choiceBody(w int) []cardLine {
	t, c := m.theme, m.choice
	on := func(s lipgloss.Style) lipgloss.Style {
		if bg := t.Colours.NeedsYouSurface; bg != "" {
			return s.Background(bg)
		}
		return s
	}
	text, muted := on(lipgloss.NewStyle()), on(t.Muted)
	w = max(8, w-1)
	room := w - 4
	out := []cardLine{{}}
	// put adds one line: s is already styled, and is filled to the card's width.
	put := func(key, s string) {
		s = ansi.Truncate(s, w, t.Glyphs.Ellipsis)
		out = append(out, cardLine{s + text.Render(strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))), key})
	}
	add := func(key, mark, s string, style lipgloss.Style) {
		for _, l := range wrapped(mark, s, room) {
			put(key, text.Render("   ")+style.Render(l))
		}
	}

	title := "Needs you"
	switch {
	case c.review:
		title = "In review: approval is on GitHub"
	case c.kind == foreman.KindRuling || c.answer != "":
		title = "Question for you"
	case c.kind == foreman.KindGate:
		title = "Waits for your approval"
	}
	cur := " "
	if c.focus {
		cur = t.Glyphs.Cursor
	}
	put("", on(t.Title).Render(cur)+on(t.NeedsYou).Render(t.Glyphs.NeedsYou+" "+title))

	// hint says how the letters come to answer, and what they then do.
	hint := func() {
		if c.focus {
			add("", "", "a letter shows the hyp command, which runs on a yes", muted)
			return
		}
		add("", "", "enter or a click gives this card the focus; then a letter answers", muted)
	}
	switch {
	case c.err != nil:
		add("", "", "cannot read the journal: "+c.err.Error(), text)
	case c.answer != "":
		if ask, _ := parseChoices(c.asked); ask != "" {
			add("", "", ask, text)
		}
		add("", t.Glyphs.Pass+" ", "answered: "+c.answer, text.Bold(true))
		add("", "", "the board moves on screen at the foreman's next tick", muted)
	case c.kind == foreman.KindRuling:
		ask, opts := parseChoices(c.reason)
		add("", "", ask, text)
		for i, o := range opts {
			key := string(rune('a' + i))
			if !o.recommended {
				add(key, key+") ", o.text, text)
				continue
			}
			// wrapped collapses runs of spaces, so the mark is set off after it.
			const mark = " (recommended)"
			for _, l := range wrapped(key+") ", o.text+mark, room) {
				before, after, found := strings.Cut(l, mark)
				s := text.Render("   " + before)
				if found {
					s += text.Render("  ") + muted.Render(strings.TrimSpace(mark)) + text.Render(after)
				}
				put(key, s)
			}
		}
		free := string(rune('a' + len(opts)))
		add(free, free+") ", "something else: type your own answer", text)
		hint()
	default:
		switch {
		case c.review:
		case c.kind == "" && c.reason == "":
			add("", "", "no record on this host of why it needs you", muted)
		default:
			add("", "", c.kind+": "+c.reason, text)
		}
		if p := c.pr; p != nil {
			m.checkLines(p, func(mark, s string) { add("", mark, s, text) })
			link := orElse(clean(p.URL), fmt.Sprintf("pull request #%d, with no link recorded", p.PR))
			add("", "", link, text)
		}
		if c.review {
			break
		}
		offers := false
		if c.overridable() {
			add("o", "o) ", "override, with a reason", text)
			offers = true
		}
		if c.lane {
			add("x", "x) ", "stop the lane", text)
			offers = true
		}
		if offers {
			hint()
		}
	}
	return out
}

// checkLines says a pull request's checks as the snapshot last saw them: the count, then each
// that is not green.
func (m Model) checkLines(p *foreman.SnapshotPR, add func(mark, s string)) {
	g, n := m.theme.Glyphs, p.Checks
	sum := fmt.Sprintf("checks: %d of %d passed", n.Passed, n.Counted)
	mark := ""
	switch {
	case n.Counted == 0:
		sum = "checks: none reported"
	case n.Passed == n.Counted:
		mark = g.Pass + " "
	}
	if !p.Seen.IsZero() {
		sum += ", seen " + formatAge(m.now().Sub(p.Seen)) + " ago"
	}
	add(mark, sum)
	for _, s := range n.Failing {
		add("  "+g.Fail+" ", s+" failed")
	}
	for _, s := range n.Pending {
		add("  "+g.Pending+" ", s)
	}
	for _, s := range n.NotStarted {
		add("  - ", s+" not started")
	}
}

// cardView is the conversation while its card has the focus: the card's letters, and else
// what the conversation does.
type cardView struct{ conversationView }

// own is the letters the card offers, which come before the conversation's keys and the
// table's.
func (v cardView) own(m Model) []binding {
	var keys []string
	for _, l := range m.choiceBody(m.mainWidth()) {
		if l.key != "" {
			keys = append(keys, l.key)
		}
	}
	out := v.conversationView.own(m)
	if len(keys) > 0 {
		out = append([]binding{{actPick, keys, "letter"}}, out...)
	}
	return out
}

func (v cardView) does(m Model, a action) string {
	switch {
	case a == actPick:
		return "choose"
	case a == actOpen && m.selected() == "": // the card is what is open
		return ""
	}
	return v.conversationView.does(m, a)
}

func (v cardView) run(m *Model, a action, key string) tea.Cmd {
	if a == actPick {
		m.pick(key)
		return nil
	}
	return v.conversationView.run(m, a, key)
}

// pick takes the card's choice or act under key, if it offers one: the palette then shows the
// command, or asks for its text first.
func (m *Model) pick(key string) {
	offered := false
	for _, l := range m.choiceBody(m.mainWidth()) {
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

// onBoardCursor says whether msg is over the board's selected card.
func (m Model) onBoardCursor(msg tea.MouseMsg) bool {
	for line := 0; line < cardLines; line++ {
		if z := m.zone.Get(cardID(m.bd.col, m.bd.row, line)); z != nil && z.InBounds(msg) {
			return true
		}
	}
	return false
}
