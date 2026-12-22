package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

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
	focus        bool      // its letters answer
	lane         bool      // the item holds a lane
	review       bool      // the item is in review
	kind, reason string    // of the pending needs_you entry; both empty when there is none
	answer       string    // the ruling already given, while the snapshot still shows the item
	asked        string    // the question that ruling answered
	since        time.Time // when the item came to wait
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
	for i := len(entries) - 1; c.kind+c.reason+c.answer != "" && i >= 0; i-- {
		if entries[i].Kind == lanerec.KindNeedsYou {
			c.since = entries[i].Time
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
	if m.pane.log != nil && len(m.pane.entries) == 0 {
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

// cardLine is one drawn line of the conversation's end: of the card, or the line under it. key is
// what a click on it presses.
type cardLine struct {
	s, key string
	card   bool
}

// asking says whether a question waits for a letter now. The note's box gives way to it: what is
// written there would not answer.
func (m Model) asking() bool {
	c := m.choice
	return c.focus && m.pane.log != nil && c.item == m.pane.log.item && c.kind == foreman.KindRuling && c.answer == "" && c.err == nil
}

// splitQuestion is what a card asks, up to its first question mark, and what is said after it.
// With no question mark it is all the question.
func splitQuestion(s string) (question, more string) {
	for i, r := range s {
		if r == '?' && (i+1 == len(s) || s[i+1] == ' ') {
			return s[:i+1], strings.TrimSpace(s[i+1:])
		}
	}
	return s, ""
}

// words is a choice as the card says it: its title, and what it means.
func (c choice) words() (title, means string) {
	title, means, _ = strings.Cut(c.text, ": ")
	if !c.recommended {
		return title, means
	}
	if means != "" && !strings.ContainsAny(means[len(means)-1:], ".!?") {
		means += "."
	}
	return title, strings.TrimSpace(means + " Recommended.")
}

// offer is one thing a letter does on the card.
type offer struct{ key, title, means string }

// offers is what the card offers, in its order.
func (c choiceCard) offers() (out []offer) {
	switch {
	case c.item == "" || c.err != nil || c.answer != "":
		return nil
	case c.kind == foreman.KindRuling:
		_, opts := parseChoices(c.reason)
		for i, o := range opts {
			title, means := o.words()
			out = append(out, offer{string(rune('a' + i)), title, means})
		}
		free := "Something else"
		if len(opts) == 0 {
			free = "Answer"
		}
		return append(out, offer{string(rune('a' + len(opts))), free, "Write your own answer."})
	}
	if c.overridable() {
		out = append(out, offer{"o", "Override", "Let the lane go on, with your reason."})
	}
	if c.lane && !c.review {
		out = append(out, offer{"x", "Stop the lane", "End it, and send the item back to the board."})
	}
	return out
}

// waitTitles say why an item waits, for the kinds with more to say than their name.
var waitTitles = map[string]string{
	"":                           "This needs you",
	reportedKind:                 "The lane is blocked",
	foreman.KindGate:             "Ready for your approval",
	foreman.KindVerifyFailed:     "The full verify fails",
	foreman.KindChoked:           "The lane stopped giving signs",
	foreman.KindPermissionPrompt: "The lane waits for a permission",
	foreman.KindPushFailed:       "The push failed",
}

// choiceBody is the end of the conversation at w cells: the card, when the item has one, and what
// an idle lane waits for. Each follows an empty line. A card higher than the screen gives up the
// empty lines in it.
func (m Model) choiceBody(w int) []cardLine {
	var out []cardLine
	if m.pane.log != nil && m.choice.item == m.pane.log.item {
		out = m.choiceCard(w, false)
		if len(out)+3 > m.bodyHeight() {
			out = m.choiceCard(w, true)
		}
		out = append([]cardLine{{}}, out...)
	}
	if mark, words := m.closing(); words != "" {
		out = append(out, cardLine{})
		t := m.theme
		for i, l := range wrapText(words, w-mark.width()-1) {
			if i > 0 {
				mark = t.text(strings.Repeat(" ", mark.width()))
			}
			left := []seg{mark, t.second(" " + l)}
			out = append(out, cardLine{s: t.line(w, t.Colours.Background, left, nil)})
		}
	}
	return out
}

// choiceCard is the card's lines at w cells, tight without the empty ones.
func (m Model) choiceCard(w int, tight bool) []cardLine {
	t, g, c := m.theme, m.theme.Glyphs, m.choice
	on := t.Colours.NeedsYouSurface
	if c.review || c.answer != "" { // it asks nothing of the operator here
		on = t.Colours.Raised
	}
	room := max(1, w-4)
	var out []cardLine
	empty := false // the last line is
	put := func(key string, left, right []seg) {
		empty = left == nil
		s := t.inset(w, 2, on, left, right)
		if on == "" { // no surface shows where the card is
			s = t.line(w, on, append([]seg{t.orange(g.Rule), t.text(" ")}, left...), right)
		}
		out = append(out, cardLine{s: s, key: key, card: true})
	}
	gap := func() {
		if !tight && !empty {
			put("", nil, nil)
		}
	}
	// add says s after mark, wrapped under it.
	add := func(key string, mark []seg, s string, style func(string) seg, right []seg) {
		in, end := segsWidth(mark), 0
		if len(right) > 0 {
			end = segsWidth(right) + 2
		}
		for i, l := range wrapText(clean(s), room-in-end) {
			if i > 0 {
				mark, right = []seg{t.text(strings.Repeat(" ", in))}, nil
			}
			put(key, append(slices.Clone(mark), style(l)), right)
		}
	}
	title := func(s string) {
		mark, style := []seg{t.orange(g.NeedsYou + " ").strong()}, func(s string) seg { return t.orange(s).strong() }
		if on != t.Colours.NeedsYouSurface || c.review || c.answer != "" {
			mark, style = nil, t.bold
		}
		var age []seg
		if !c.since.IsZero() && c.answer == "" {
			age = []seg{t.second(formatAge(m.now().Sub(c.since)))}
		}
		add("", mark, s, style, age)
	}
	// say draws an offer. Its chip is lit only while the letter does it.
	say := func(o offer) {
		chip := t.chip(strings.ToUpper(o.key), c.focus)
		add(o.key, []seg{chip, t.text("  ")}, o.title, t.bold, nil)
		if o.means != "" {
			add(o.key, []seg{t.text(strings.Repeat(" ", chip.width()+2))}, o.means, t.second, nil)
		}
		gap()
	}
	foot := func(s, verb string) {
		if !c.focus {
			s = "Press enter, or click here, to " + verb + "."
		}
		add("", nil, s, t.second, nil)
	}

	gap()
	switch {
	case c.err != nil:
		title("This needs you")
		gap()
		add("", nil, "Cannot read the journal: "+c.err.Error(), t.text, nil)
	case c.answer != "":
		ask, _ := parseChoices(c.asked)
		ask, _ = splitQuestion(ask)
		title(orElse(ask, "Your answer"))
		gap()
		add("", []seg{t.green(g.Pass + " ").strong()}, "Answered: "+c.answer, t.text, nil)
		gap()
		add("", nil, "The board moves on screen at the foreman's next tick.", t.second, nil)
	case c.kind == foreman.KindRuling:
		ask, _ := parseChoices(c.reason)
		ask, more := splitQuestion(ask)
		title(orElse(ask, "The lane asks for your ruling"))
		gap()
		if more != "" {
			add("", nil, more, t.text, nil)
			gap()
		}
		for _, o := range c.offers() {
			say(o)
		}
		foot("The lane carries on as soon as you answer.", "answer")
	default:
		if c.review {
			title("In review: approval is on GitHub")
		} else {
			title(orElse(waitTitles[c.kind], "Needs you: "+strings.ReplaceAll(c.kind, "_", " ")))
		}
		gap()
		switch {
		case c.review:
		case c.reason != "":
			add("", nil, c.reason, t.text, nil)
			gap()
		case c.kind == "":
			add("", nil, "There is no record on this host of why.", t.text, nil)
			gap()
		}
		if p := c.pr; p != nil {
			m.checkLines(p, func(mark []seg, s string, right []seg) { add("", mark, s, t.text, right) })
			link := clean(p.URL)
			add("", nil, orElse(link, fmt.Sprintf("Pull request #%d, with no link recorded.", p.PR)),
				func(s string) seg { l := t.text(s); l.url = link; return l }, nil)
			gap()
		}
		offers := c.offers()
		for _, o := range offers {
			say(o)
		}
		if c.kind == foreman.KindGate && !c.review {
			add("", nil, "Approve and merge on GitHub; nothing here does.", t.second, nil)
		}
		if len(offers) > 0 {
			foot("A letter shows its command first, and a yes runs it.", "choose")
		}
	}
	gap()
	return out
}

// checkLines says a pull request's checks as the snapshot last saw them: the count, then each
// that is not green.
func (m Model) checkLines(p *foreman.SnapshotPR, add func(mark []seg, s string, right []seg)) {
	t, g, n := m.theme, m.theme.Glyphs, p.Checks
	var seen []seg
	if age := m.now().Sub(p.Seen); !p.Seen.IsZero() && age >= time.Minute {
		seen = []seg{t.second("seen " + formatAge(age) + " ago")}
	}
	switch {
	case n.Counted == 0:
		add(nil, "No checks reported", seen)
	case n.Passed == n.Counted:
		add([]seg{t.green(g.Pass + " ").strong()}, fmt.Sprintf("%d of %d checks passed", n.Passed, n.Counted), seen)
	default:
		add(nil, fmt.Sprintf("%d of %d checks passed", n.Passed, n.Counted), seen)
	}
	for _, s := range n.Failing {
		add([]seg{t.red(g.Fail + " ").strong()}, s+" failed", nil)
	}
	for _, s := range n.Pending {
		add([]seg{t.blue(g.Pending + " ").strong()}, s, nil)
	}
	for _, s := range n.NotStarted {
		add([]seg{t.dim(g.Open + " ")}, s+" not started", nil)
	}
}

// cardView is the conversation while its card has the focus: the card's letters, and else
// what the conversation does.
type cardView struct{ conversationView }

// own is the letters the card offers, which come before the conversation's keys and the
// table's.
func (v cardView) own(m Model) []binding {
	keys := m.choice.letters()
	out := v.conversationView.own(m)
	if len(keys) > 0 {
		out = append([]binding{{actPick, keys, "letter"}}, out...)
	}
	return out
}

// letters are the keys the card offers, in its order.
func (c choiceCard) letters() (keys []string) {
	for _, o := range c.offers() {
		keys = append(keys, o.key)
	}
	return keys
}

func (cardView) hinted(m Model) []named {
	out := []named{{act: actPick, key: strings.Join(m.choice.letters(), " ")}, {act: actBack}}
	if !m.asking() {
		out = append(out, named{act: actDiff})
	}
	return append(out, named{act: actNext}, named{act: actConductor}, named{act: actCommands})
}

func (v cardView) does(m Model, a action) string {
	switch {
	case a == actPick && m.asking():
		return "answer"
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
	if key == "" || !slices.Contains(m.choice.letters(), key) {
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
