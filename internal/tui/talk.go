package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The conductor's conversations (docs/ui-design.md, "Conductor"; docs/adr/0031): discuss,
// propose, yes, follow. The harness runs behind Talker and can only read and propose. A
// proposal is drawn as a card with its exact command, and the UI runs that command only on a yes
// to that card (yes.go). A card is checked again at the yes, and a message sent after it retires
// it.

// Talker is the conductor as the UI reaches it; cmd/gh-hyperion adapts internal/conductor,
// whose imports this package must not take on (ADR 0027, rule 2).
type Talker interface {
	// Conversations lists the project's conversations, the latest first.
	Conversations() ([]TalkRef, error)
	// Turn sends one message to a conversation, "" starting one, and returns when the turn
	// ended. on is called with each event as it arrives.
	Turn(session, message string, on func(driver.StreamEvent)) (TalkResult, error)
	// Stop ends the running turn.
	Stop()
	// Recheck checks a proposal again; same is false when it is no longer what was shown,
	// and now is then what to show instead.
	Recheck(p TalkProposal) (now TalkProposal, same bool, err error)
	// Harness is the command that opens a conversation in the harness's own interface, and
	// the directory to run it in.
	Harness(session string) (argv []string, dir string)
}

// TalkRef is a conversation as the list names it.
type TalkRef struct {
	ID, Title string
	Updated   time.Time
}

// TalkProposal is a change set that `hyp board apply` has checked.
type TalkProposal struct {
	ID, Path string
	Set      []byte // the change set's JSON
	Diff     string // what the command would write
	// Command applies it: the hyp binary and its arguments. CommandLine is it as shown.
	Command     []string
	CommandLine string
}

// TalkResult is what a turn did, as far as it got.
type TalkResult struct {
	Session                      string
	Model                        string // the one that answered; "" when not known
	CostUSD                      float64
	ContextTokens, ContextWindow int
	Proposals                    []TalkProposal
	Refused                      []string // change sets that did not pass the check
}

const (
	// talksShown is how many conversations are listed before "N more".
	talksShown = 5
	pulseEvery = 200 * time.Millisecond
	// cardBlock begins the id of the block that stands for a card in a conversation, and
	// saidBlock is the id of one that holds a message of the operator's.
	cardBlock = "card:"
	saidBlock = "said"
	// talkHead is the pane's lines above the conversation: an empty one, its head and a rule.
	talkHead = 3
	// proposalFence is the fenced block a proposal arrives in; the card says it better.
	proposalFence = "hyperion-changes"
)

// The kinds of the list's conductor rows.
type talkRow int

const (
	rowLane      talkRow = iota // not one of them
	rowConductor                // the Conductor row: a new conversation
	rowTalk                     // one conversation
	rowMore                     // the ones not listed
)

// talk is one conversation as this run of the UI has it.
type talk struct {
	session string // "" until the harness has one
	title   string
	model   string    // the one that answers, as the harness names it
	old     bool      // reopened: what was said before is not here
	sent    time.Time // when the running turn was
	editing *proposal // the box is for what to change in it
	blocks  []LaneBlock
	cards   []*proposal
	usage   *driver.StreamEvent
	box     textBox
	pane    streamPane // the place in the conversation

	cost            float64
	context, window int
}

// talkState is the conductor's part of the Model. There is a conductor when api is not nil:
// with [lab] conversation off there is none, and no row, key or text box.
type talkState struct {
	api    Talker
	list   []TalkRef
	all    bool // every conversation is listed
	cur    *talk
	draft  *talk // the new conversation of the Conductor row
	byID   map[string]*talk
	focus  bool      // the keys are the conversation's
	typing bool      // and go to the text box
	card   *proposal // or to this card, and to no other
	arm    armed

	running *talk
	live    *liveEvents
	err     error
}

// armed is a letter pressed in the empty box that may be an answer or the start of a message:
// enter makes it the answer, any other key makes it text (docs/ui-design.md, "Conductor"). card
// is the card it would answer, nil for o. One a click on the bottom line armed was never typed, so
// it does not become text.
type armed struct {
	key     string
	card    *proposal
	clicked bool
}

// liveEvents takes a running turn's events until the UI draws them.
type liveEvents struct {
	mu     sync.Mutex
	events []driver.StreamEvent
}

func (l *liveEvents) add(e driver.StreamEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

func (l *liveEvents) take() []driver.StreamEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.events
	l.events = nil
	return out
}

func newTalkState(api Talker) talkState {
	draft := &talk{}
	return talkState{api: api, cur: draft, draft: draft, byID: map[string]*talk{}}
}

// talkMsg is an answer to one of the conductor's commands.
type talkMsg interface{ take(m *Model) tea.Cmd }

type (
	talkListMsg struct {
		list []TalkRef
		err  error
	}
	talkPulseMsg struct{}
	talkDoneMsg  struct {
		t       *talk
		message string
		res     TalkResult
		err     error
	}
	talkCheckedMsg struct {
		t    *talk
		c    *proposal
		now  TalkProposal
		same bool
		err  error
	}
	talkAppliedMsg struct {
		c   *proposal
		out string
		err error
	}
)

func (m Model) listTalks() tea.Cmd {
	api := m.talk.api
	if api == nil {
		return nil
	}
	return func() tea.Msg {
		list, err := api.Conversations()
		return talkListMsg{list: list, err: err}
	}
}

func (msg talkListMsg) take(m *Model) tea.Cmd {
	m.talk.err = msg.err
	if msg.err == nil {
		m.talk.list = msg.list
		m.relist("")
	}
	return nil
}

// relist rebuilds the rows, keeping the cursor on its row, or putting it on the one named.
func (m *Model) relist(key string) {
	if key == "" {
		key = m.cursorKey()
	}
	m.buildRows()
	m.cursor = min(m.cursor, max(0, len(m.rows)-1))
	for i := range m.rows {
		if m.keyOf(m.rows[i]) == key {
			m.cursor = i
			break
		}
	}
	m.reveal()
}

// talkRows are the Conductor row and the conversations under it, the first of the list.
func (m Model) talkRows() []row {
	if m.talk.api == nil {
		return nil
	}
	out := []row{{group: -1, item: -1, talk: rowConductor}}
	for i := range m.talk.list {
		if i == talksShown && !m.talk.all {
			return append(out, row{group: -1, item: -1, talk: rowMore})
		}
		out = append(out, row{group: -1, item: -1, talk: rowTalk, conv: i})
	}
	return out
}

// cursorRow is the row under the cursor.
func (m Model) cursorRow() (row, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return row{}, false
	}
	return m.rows[m.cursor], true
}

func (m Model) talkRowKey(r row) string {
	switch r.talk {
	case rowTalk:
		if r.conv < len(m.talk.list) {
			return "t:" + m.talk.list[r.conv].ID
		}
	case rowMore:
		return "t:more"
	}
	return "t:"
}

// conversation is the one with the session, made when this run has not had it.
func (m *Model) conversation(ref TalkRef) *talk {
	t := m.talk.byID[ref.ID]
	if t == nil {
		t = &talk{session: ref.ID, title: ref.Title, old: true}
		t.note("earlier turns are kept by the harness, not here: o shows them in full")
		m.talk.byID[ref.ID] = t
	}
	return t
}

// followTalk shows the conversation of the row under the cursor, unless the operator is in
// one.
func (m *Model) followTalk() {
	r, ok := m.cursorRow()
	if m.talk.api == nil || m.talk.focus || m.entered() || !ok {
		return
	}
	switch {
	case r.talk == rowConductor:
		m.talk.cur = m.talk.draft
	case r.talk == rowTalk && r.conv < len(m.talk.list):
		m.talk.cur = m.conversation(m.talk.list[r.conv])
	}
}

// onTalk says whether the conversation on screen is the conductor's.
func (m Model) onTalk() bool { return m.talkChosen() && !m.swapped() }

// talkChosen says whether the conductor's is the conversation chosen, on screen or under the
// telemetry. It is not once a lane's was entered, whatever row the cursor is left on.
func (m Model) talkChosen() bool {
	if m.talk.api == nil || m.board || m.trends.open || m.entered() {
		return false
	}
	r, ok := m.cursorRow()
	return m.talk.focus || m.sideBySide() && ok && (r.talk == rowConductor || r.talk == rowTalk)
}

// typing says whether keys are text for the box.
func (m Model) typing() bool {
	return m.talk.focus && m.talk.typing && !m.swapped() && m.overlay() == nil
}

// enterTalk gives the conversation the keys, at its text box.
func (m *Model) enterTalk(t *talk) {
	m.board, m.detail, m.peek, m.trends.open = false, false, "", false
	m.pane, m.choice = streamPane{}, choiceCard{}
	m.talk.cur, m.talk.focus, m.talk.typing, m.talk.card, m.talk.arm = t, true, true, nil, armed{}
	key := "t:"
	if t.session != "" {
		key += t.session
	}
	m.relist(key)
}

func (m *Model) leaveTalk() {
	m.talk.focus, m.talk.typing, m.talk.card, m.talk.arm = false, false, nil, armed{}
}

// openTalkRow is enter, or a second click, on one of the conductor's rows.
func (m *Model) openTalkRow(r row) {
	switch {
	case r.talk == rowMore:
		m.talk.all = true
		m.relist("")
	case r.talk == rowTalk && r.conv < len(m.talk.list):
		m.enterTalk(m.conversation(m.talk.list[r.conv]))
	case r.talk == rowConductor:
		m.enterTalk(m.talk.draft)
	}
}

// openConductor is `c`: the conversation last on screen.
func (m *Model) openConductor() tea.Cmd {
	m.enterTalk(m.talk.cur)
	return nil
}

// note adds a line of the UI's own to a conversation, and failed one that says what went wrong.
func (t *talk) note(s string) {
	t.blocks = append(t.blocks, LaneBlock{Kind: BlockEvent, Text: s})
}

func (t *talk) failed(s string) {
	t.blocks = append(t.blocks, LaneBlock{Kind: BlockEvent, Text: s, Status: ToolError})
}

// add takes one event of a turn, as a lane's stream does (stream.go), so that both are drawn
// with the same blocks.
func (t *talk) add(e driver.StreamEvent, now time.Time) {
	call := func() int {
		return slices.IndexFunc(t.blocks, func(b LaneBlock) bool {
			return b.Kind == BlockTool && e.ToolID != "" && b.id == e.ToolID
		})
	}
	switch e.Kind {
	case driver.StreamSession:
		t.model = orElse(e.Model, t.model)
	case driver.StreamText:
		if s := strings.TrimSpace(withoutProposals(cleanOutput(e.Text))); s != "" {
			t.blocks = append(t.blocks, LaneBlock{Kind: BlockText, Text: s})
		}
	case driver.StreamToolCall:
		b := toolBlock(e, ToolRunning)
		b.Started = now
		t.blocks = append(t.blocks, b)
	case driver.StreamToolResult:
		if i := call(); i >= 0 {
			t.blocks[i].answered(e.Text, e.IsError, now)
		}
	case driver.StreamPermissionDenied:
		if i := call(); i >= 0 {
			t.blocks[i].Status = ToolDenied
		} else {
			t.blocks = append(t.blocks, toolBlock(e, ToolDenied))
		}
	case driver.StreamUsage:
		u := e
		t.usage = &u
		if e.CostUSD > 0 {
			t.cost = e.CostUSD
		}
	case driver.StreamTurnEnd:
		t.unanswered()
		t.blocks = append(t.blocks, card(e.Reason, t.usage))
		t.usage = nil
	}
}

func (t *talk) unanswered() {
	for i := range t.blocks {
		if t.blocks[i].Kind == BlockTool && t.blocks[i].Status == ToolRunning {
			t.blocks[i].Status = ToolNoResult
		}
	}
}

// withoutProposals is text without its change-set fences: a card says what is in them.
func withoutProposals(text string) string {
	var out []string
	in := ""
	for _, line := range strings.Split(text, "\n") {
		s := strings.TrimSpace(line)
		switch {
		case in != "":
			if strings.HasPrefix(s, in) && strings.Trim(s, "`") == "" {
				in = ""
			}
		case strings.HasPrefix(s, "```") && strings.TrimSpace(strings.TrimLeft(s, "`")) == proposalFence:
			in = s[:len(s)-len(strings.TrimLeft(s, "`"))]
		default:
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// send sends the box's text. It retires every card still open: what is said after a card asks
// for another.
func (m *Model) send() tea.Cmd {
	t := m.talk.cur
	message := strings.TrimSpace(t.box.String())
	if m.talk.running != nil {
		m.conductor.note = "a turn is running: wait for it, or ctrl+x stops it"
		return nil
	}
	// A pane being opened may not be there yet for the check below to find.
	if m.conductor.busy {
		m.conductor.note = "nothing sent: the full harness is opening"
		return nil
	}
	t.retire()
	t.box = textBox{}
	t.pane.held, t.pane.sel = false, ""
	t.sent, t.editing = m.now(), nil
	t.blocks = append(t.blocks, LaneBlock{Kind: BlockEvent, id: saidBlock, Text: message})
	if t.title == "" {
		t.title, _, _ = strings.Cut(message, "\n")
	}
	m.talk.running, m.talk.live = t, &liveEvents{}
	api, live, session := m.talk.api, m.talk.live, t.session
	rex, inRex := m.conductor.rex, m.conductor.getenv("REX_BLOCK") != ""
	label := m.harnessLabel(session)
	turn := func() tea.Msg {
		done := talkDoneMsg{t: t, message: message}
		// The UI sends nothing to a session the full harness holds (ADR 0031, point 3).
		if inRex && session != "" {
			switch block, err := findBlock(rex, label); {
			case err != nil:
				done.err = fmt.Errorf("nothing sent: cannot list Rex panes: %w", err)
				return done
			case block != "":
				done.err = fmt.Errorf("nothing sent: the conversation is open in the full harness; close it first")
				return done
			}
		}
		done.res, done.err = api.Turn(session, message, live.add)
		return done
	}
	return tea.Batch(turn, pulse())
}

func pulse() tea.Cmd {
	return tea.Tick(pulseEvery, func(time.Time) tea.Msg { return talkPulseMsg{} })
}

func (t *talk) retire() {
	for _, c := range t.cards {
		if c.state == cardOpen || c.state == cardChecking {
			c.state = cardReplaced
		}
	}
}

func (m *Model) drain() {
	if t := m.talk.running; t != nil {
		for _, e := range m.talk.live.take() {
			t.add(e, m.now())
		}
	}
}

func (talkPulseMsg) take(m *Model) tea.Cmd {
	if m.talk.running == nil {
		return nil
	}
	m.drain()
	return pulse()
}

func (msg talkDoneMsg) take(m *Model) tea.Cmd {
	m.drain()
	m.talk.running, m.talk.live = nil, nil
	t, res := msg.t, msg.res
	t.unanswered()
	if res.CostUSD > 0 {
		t.cost = res.CostUSD
	}
	if res.ContextTokens > 0 {
		t.context, t.window = res.ContextTokens, res.ContextWindow
	}
	t.model = orElse(res.Model, t.model)
	// A turn that failed before the harness answered started no session to resume.
	if res.Session != "" && (msg.err == nil || len(res.Proposals) > 0 || t.answered()) {
		t.session = res.Session
		m.talk.byID[t.session] = t
		if t == m.talk.draft {
			m.talk.draft = &talk{}
		}
	}
	if msg.err != nil {
		why := clean(msg.err.Error())
		if !strings.HasPrefix(why, "nothing sent") {
			why = "the turn did not end: " + why
		}
		t.failed(why)
		// What never reached a session, or started none, goes back to the box.
		if (t.session == "" || res.Session == "") && t.box.String() == "" {
			t.box.insert(msg.message)
		}
	}
	for _, why := range res.Refused {
		t.failed("no card: " + clean(why))
	}
	for _, p := range res.Proposals {
		m.addCard(t, p)
	}
	if t == m.talk.cur && t.session != "" {
		if r, ok := m.cursorRow(); ok && r.talk == rowConductor && m.talk.focus {
			// The draft has become a conversation: the cursor goes with it.
			m.talk.list = append([]TalkRef{{ID: t.session, Title: t.title, Updated: m.now()}},
				slices.DeleteFunc(slices.Clone(m.talk.list), func(o TalkRef) bool { return o.ID == t.session })...)
			m.relist("t:" + t.session)
		}
	}
	return m.listTalks()
}

// answered says whether the harness has said anything in the conversation.
func (t *talk) answered() bool {
	return slices.ContainsFunc(t.blocks, func(b LaneBlock) bool { return b.Kind != BlockEvent })
}

func (m *Model) addCard(t *talk, p TalkProposal) {
	t.blocks = append(t.blocks, LaneBlock{Kind: BlockEvent, id: cardBlock + strconv.Itoa(len(t.cards))})
	c := &proposal{p: p, slices: m.slicesOf(p.Set)}
	m.tellRest(c)
	t.cards = append(t.cards, c)
}

// open is the card a yes would answer, nil when there is none.
func (t *talk) open() *proposal {
	for i := len(t.cards) - 1; i >= 0; i-- {
		if t.cards[i].state == cardOpen {
			return t.cards[i]
		}
	}
	return nil
}

// cardKeys is what the card answers to while it has the keys: its letters while it waits for a
// yes, and after it the digits of its slices whose lane opens.
func (m Model) cardKeys(c *proposal) (keys []string) {
	if c == nil {
		return nil
	}
	if c.state == cardOpen {
		return []string{"y", "e", "n", "Y", "E", "N"}
	}
	for i, s := range c.slices[:min(9, len(c.slices))] {
		if it, ok := m.became(c, s); ok && m.streamable(it) {
			keys = append(keys, strconv.Itoa(i+1))
		}
	}
	return keys
}

// nextCard is the card enter gives the keys to: the latest that waits for a yes, else the latest
// one, for its links. It is nil when there is none, or that card has them.
func (m Model) nextCard() *proposal {
	c := m.talk.cur.open()
	if c == nil {
		c = m.talk.cur.last()
	}
	if c == m.talk.card || len(m.cardKeys(c)) == 0 {
		return nil
	}
	return c
}

// answering is the card that waits for a yes and would get it now: the one with the keys, or
// from the empty box the latest.
func (m Model) answering() *proposal {
	t := m.talk.cur
	switch {
	case m.talk.card != nil && m.talk.card.state == cardOpen:
		return m.talk.card
	case m.talk.typing && t.editing == nil && t.box.String() == "":
		return t.open()
	}
	return nil
}

// last is the latest card.
func (t *talk) last() *proposal {
	if len(t.cards) == 0 {
		return nil
	}
	return t.cards[len(t.cards)-1]
}

// linked is the card whose slices are links: the one with the keys, else the latest.
func (m Model) linked() *proposal {
	if m.talk.card != nil {
		return m.talk.card
	}
	return m.talk.cur.last()
}

func (m Model) talkMark() string {
	if m.theme.Glyphs.Name == "plain" {
		return "@"
	}
	return "\u25c8" // ◈
}

// drawn is a block of the conductor's own, drawn as text is.
func drawn(f func(w int) []string) LaneBlock { return LaneBlock{Kind: BlockText, drawn: f} }

// said is a message of the operator's: on the raised surface, or after a mark where there is
// none. An empty line sets it apart from what is above.
func (m Model) said(message string, w int) []string {
	t := m.theme
	on, lead := t.Colours.Raised, "  "
	if on == "" {
		lead = "> "
	}
	out := []string{t.fill(w, t.Colours.Background), t.fill(w, on)}
	for i, l := range wrapText(cleanOutput(message), w-4) {
		if i > 0 {
			lead = "  "
		}
		out = append(out, t.line(w, on, []seg{t.text(lead + l)}, nil))
	}
	return append(out, t.fill(w, on))
}

// event is a line of the UI's own in the conversation.
func (m Model) event(b LaneBlock, w int) []string {
	t := m.theme
	lead, words := seg{}, t.dim(b.Text)
	if b.Status == ToolError {
		lead, words = t.red(m.crossMark()+" "), t.second(b.Text)
	}
	out := []string{t.fill(w, t.Colours.Background)}
	for i, l := range wrapText(cleanOutput(b.Text), min(w, proseCells)-lead.width()) {
		if words.s = l; i > 0 {
			lead.s = strings.Repeat(" ", lead.width())
		}
		out = append(out, t.line(w, t.Colours.Background, []seg{lead, words}, nil))
	}
	return out
}

// working is the running turn: the time so far, and what stops it.
func (m Model) working(c *talk, w int) []string {
	t := m.theme
	on := t.Colours.Background
	left := []seg{t.blue(m.workingMark() + " "), t.bold("Working")}
	if d := m.now().Sub(c.sent); !c.sent.IsZero() && d >= time.Second {
		left = append(left, t.blue(fmt.Sprintf("  %d:%02d", int(d/time.Minute), int(d/time.Second)%60)))
	}
	return []string{t.fill(w, on), t.line(w, on, left, []seg{t.dim("ctrl+x stops it")})}
}

// invite is a conversation with nothing said yet.
func (m Model) invite(w int) []string {
	t := m.theme
	on := t.Colours.Background
	out := []string{t.fill(w, on)}
	add := func(s seg) {
		for _, l := range wrapText(s.s, min(w, proseCells)) {
			s.s = l
			out = append(out, t.line(w, on, []seg{s}, nil))
		}
	}
	add(t.bold("What should we work on?"))
	add(t.second("Say it in your own words. I read the board and the code, ask what is not clear, and propose small slices. " +
		"Nothing is written until you say yes."))
	out = append(out, t.fill(w, on))
	add(t.second(m.canAsk()))
	return out
}

// canAsk names two things the conductor answers without a proposal.
func (m Model) canAsk() string {
	first := `"what should I do next?"`
	for _, g := range m.v.Groups {
		if g.Name == view.GroupWorking && len(g.Items) > 0 && strings.Contains(g.Items[0].Ref, "#") {
			first = `"why is ` + numOf(g.Items[0].Ref) + ` slow?"`
		}
	}
	return "I can also answer things like " + first + ` or "hold everything".`
}

// talkModel is the Model with the current conversation as its stream pane, sized to the room
// above the box, so that it is drawn, scrolled and opened exactly as a lane's is.
func (m Model) talkModel(w int) (Model, []string) {
	t := m.talk.cur
	box := m.boxLines(w)
	blocks := slices.Clone(t.blocks)
	for i, b := range blocks {
		if b.Kind != BlockEvent {
			continue
		}
		if n, ok := strings.CutPrefix(b.id, cardBlock); ok {
			at, _ := strconv.Atoi(n)
			blocks[i] = drawn(func(w int) []string {
				c := t.cards[at]
				lines, must := m.cardLines(c, c == m.linked(), w)
				markAsk(cardAsk(c), lines[len(lines)-must:])
				return lines
			})
		} else if b.id == saidBlock {
			blocks[i] = drawn(func(w int) []string { return m.said(b.Text, w) })
		} else {
			blocks[i] = drawn(func(w int) []string { return m.event(b, w) })
		}
	}
	if len(blocks) == 0 {
		blocks = []LaneBlock{drawn(m.invite)}
	}
	if m.talk.running == t {
		blocks = append(blocks, drawn(func(w int) []string { return m.working(t, w) }))
	}
	if t.pane.cache == nil {
		t.pane.cache, t.pane.toggled = &lineCache{}, map[string]bool{}
	}
	p := t.pane
	p.out = LaneOutput{Headless: true, Blocks: blocks}
	p.entries, p.read = group(p.out, m.level), true
	p.focus = m.talk.focus && !m.talk.typing
	m.pane, m.board = p, false
	// The pane counts the head of a lane's conversation; this one's own takes its place.
	m.h -= len(box) + talkHead - m.headRows()
	return m, box
}

// inTalk runs f on the conversation as a stream pane and keeps where it left it.
func (m *Model) inTalk(f func(tm *Model)) {
	tm, _ := m.talkModel(m.mainWidth())
	f(&tm)
	p := &m.talk.cur.pane
	p.held, p.top, p.sel = tm.pane.held, tm.pane.top, tm.pane.sel
}

// boxLines is the text box. An armed letter is shown as typed: it is text unless enter follows.
func (m Model) boxLines(w int) []string {
	b, hint, end := &m.talk.cur.box, "Ask the conductor", m.sendHint()
	on := m.talk.focus && m.talk.typing
	switch {
	case on && m.talk.arm.key != "" && !m.talk.arm.clicked:
		b = &textBox{}
		b.insert(m.talk.arm.key)
	case m.talk.cur.editing != nil:
		hint = "Say what to change"
	}
	if !on && end != "" {
		end = "enter to write"
	}
	out := m.theme.composer(b, w, on, hint, end)
	for i := range out {
		out[i] = m.zone.Mark("talk-box-"+strconv.Itoa(i), out[i])
	}
	return out
}

// sendHint is what a text box says at its end; a narrow terminal has no room for it.
func (m Model) sendHint() string {
	if m.w < twoFrom {
		return ""
	}
	return "enter to send"
}

// spent is what the conversation has cost and holds, "" for what is not known.
func (t *talk) spent() (cost, context string) {
	if t.cost > 0 {
		cost = fmt.Sprintf("$%.2f", t.cost)
	}
	if t.context > 0 {
		context = formatTokens(t.context)
		if t.window > 0 {
			context += " of " + formatTokens(t.window)
		}
	}
	return cost, context
}

type talkView struct{}

// talkTop is the head of the conversation: what it is, the model that answers and, where the
// side panel is not there to say it, the cost.
func (m Model) talkTop(w int) string {
	t, c := m.theme, m.talk.cur
	var left, right []seg
	if !m.sideBySide() {
		left = append(left, t.second(m.oneCell("\u2039", "<")+" Lanes   "))
	}
	left = append(left, t.bold("Conductor"))
	what := "your own Claude Code session"
	if c.old && c.title != "" {
		what = clean(c.title)
	}
	if err := m.talk.err; err != nil {
		left = append(left, t.red("  "+m.crossMark()+" "+clean(err.Error())))
	} else {
		left = append(left, t.second("  "+what))
	}
	add := func(s seg) {
		if s.s == "" {
			return
		}
		if len(right) > 0 {
			right = append(right, seg{s: "   "})
		}
		right = append(right, s)
	}
	if c.pane.held {
		add(t.bold("scrolled up"))
	}
	if cost, _ := c.spent(); !m.teleBeside() {
		add(t.second(cost))
	}
	add(t.second(shortModel(clean(c.model))))
	return t.line(w, t.Colours.Background, left, right)
}

func (talkView) lines(m Model, w int) []string {
	t, on := m.theme, m.theme.Colours.Background
	tm, box := m.talkModel(w)
	out := []string{t.fill(w, on), m.talkTop(w), t.line(w, on, []seg{t.border(strings.Repeat(t.dash(), w))}, nil)}
	for _, r := range tm.visible(w) {
		out = append(out, r.text)
	}
	room := max(0, m.listHeight()-len(box))
	// Under an open card, what else can be said, where there is room for it.
	if m.talk.cur.open() != nil && m.talk.running != m.talk.cur {
		also := wrapText(m.canAsk(), min(w, proseCells))
		for _, gap := range []int{3, 1} {
			if len(out)+gap+len(also) < room {
				for range gap {
					out = append(out, t.fill(w, on))
				}
				for _, l := range also {
					out = append(out, t.line(w, on, []seg{t.second(l)}, nil))
				}
				break
			}
		}
	}
	return append(t.panel(out, w, room, on), box...)
}

// hinted is the bottom line while the keys are the conversation's and not the box's.
func (talkView) hinted(m Model) []named {
	var out []named
	if keys := m.cardKeys(m.talk.card); m.answering() != nil {
		out = []named{{actPick, "y", "accept"}, {actPick, "e", "edit"}, {actPick, "n", "drop"}}
	} else if len(keys) > 0 {
		out = []named{{actPick, strings.Join(keys, " "), "open its lane"}}
	}
	for _, a := range []action{actOpen, actStop, actBack, actHarness, actMove, actDetail, actTelemetry, actCommands} {
		out = append(out, named{act: a})
	}
	return out
}

func (talkView) own(m Model) []binding {
	out := []binding{
		{actDetail, []string{"v"}, "v"},
		{actBottom, []string{"end", "G"}, "G"},
		{actHarness, []string{"o"}, "o"},
		{actBack, []string{"esc"}, "esc"},
		{actBack, []string{"left", "h"}, ""},
		{actStop, []string{"ctrl+x"}, "ctrl+x"},
	}
	if keys := m.cardKeys(m.talk.card); len(keys) > 0 {
		label := strings.Join(keys, " ")
		if m.answering() != nil {
			label = "y/e/n"
		}
		out = append([]binding{{actPick, keys, label}}, out...)
	}
	return out
}

func (talkView) does(m Model, a action) string {
	switch a {
	case actMove:
		return "scroll"
	case actPage:
		return "page"
	case actTop:
		return "start"
	case actBottom:
		return "follow"
	case actBack:
		return "back"
	case actDetail:
		return "detail"
	case actOpen:
		switch tm, _ := m.talkModel(m.mainWidth()); {
		case tm.selected() != "":
			return "open"
		case m.nextCard() != nil:
			return "card"
		}
		return "write"
	case actStop:
		if m.talk.running != nil {
			return "stop"
		}
	case actHarness:
		if m.talk.cur.session != "" {
			return "open in full Claude Code"
		}
	case actPick:
		if m.answering() != nil {
			return "answer"
		}
		return "open its lane"
	}
	return ""
}

func (talkView) run(m *Model, a action, key string) tea.Cmd {
	d := -1
	if back1(key) {
		d = 1
	}
	switch a {
	case actMove:
		m.inTalk(func(tm *Model) { tm.moveStream(d) })
	case actPage:
		m.inTalk(func(tm *Model) { tm.scrollStream(d * (tm.listHeight() - 1)) })
	case actTop:
		m.inTalk(func(tm *Model) { tm.scrollStart() })
	case actBottom:
		m.talk.cur.pane.held, m.talk.cur.pane.sel = false, ""
	case actDetail:
		m.level = (m.level + 1) % detailLevels
	case actBack:
		if len(m.cardKeys(m.talk.card)) > 0 {
			m.talk.card = nil
			return nil
		}
		m.leaveTalk()
		m.reveal()
	case actOpen:
		sel := ""
		m.inTalk(func(tm *Model) {
			if sel = tm.selected(); sel != "" {
				tm.toggle(sel)
			}
		})
		switch {
		case sel != "":
		case m.nextCard() != nil:
			m.focusCard(m.nextCard())
		default:
			m.enterBox()
		}
	case actHarness:
		return m.openHarness(m.talk.cur.session)
	case actStop:
		m.talk.api.Stop()
	case actPick:
		return m.answer(key)
	}
	return nil
}

// enterBox gives the text box the keys.
func (m *Model) enterBox() { m.talk.typing, m.talk.card = true, nil }

// focusCard gives the card the keys, with its command on screen: at the end of the conversation
// where it is there, else scrolled to.
func (m *Model) focusCard(c *proposal) {
	t := m.talk.cur
	m.talk.typing, m.talk.card, m.talk.arm, t.editing = false, c, armed{}, nil
	t.pane.sel = ""
	if m.shown(cardAsk(c)) {
		return
	}
	if t.pane.held = false; m.shown(cardAsk(c)) {
		return
	}
	block := slices.IndexFunc(t.blocks, func(b LaneBlock) bool { return b.id == cardBlock+strconv.Itoa(slices.Index(t.cards, c)) })
	m.inTalk(func(tm *Model) {
		w := tm.mainWidth()
		i := tm.pane.at(block)
		l := len(tm.entryLines(i, w)) - tm.bodyHeight()
		for l < 0 && i > 0 {
			i--
			l += len(tm.entryLines(i, w))
		}
		tm.hold(i, max(0, l))
	})
}

// arms is the answer key would be in the box, which is one only while the box is empty and what
// it answers is on screen.
func (m Model) arms(key string) (armed, bool) {
	t := m.talk.cur
	switch key {
	case "y", "e", "n", "Y", "E", "N":
		if c := m.answering(); c != nil && m.shown(cardAsk(c)) {
			return armed{key: key, card: c}, true
		}
	case "o":
		if t.box.String() == "" && t.editing == nil && t.session != "" && m.talk.running != t {
			return armed{key: key}, true
		}
	}
	return armed{}, false
}

// typeOn makes an armed letter the text it would else have been, and drops one that was clicked.
func (m *Model) typeOn() {
	if m.talk.arm.key != "" && !m.talk.arm.clicked {
		m.talk.cur.box.insert(m.talk.arm.key)
	}
	m.talk.arm = armed{}
}

// fire does what the armed letter answers, if the card it was pressed for still waits.
func (m *Model) fire(a armed) tea.Cmd {
	switch {
	case a.card == nil:
		return m.openHarness(m.talk.cur.session)
	case a.card != m.answering():
		m.conductor.note = "nothing run: that card no longer waits"
		return nil
	}
	return m.reply(a.card, a.key)
}

// answer is a letter or a digit on the card.
func (m *Model) answer(key string) tea.Cmd {
	if n, err := strconv.Atoi(key); err == nil {
		return m.follows(n - 1)
	}
	if c := m.talk.card; c != nil && c.state == cardOpen {
		return m.reply(c, key)
	}
	return nil
}

// reply is the operator's y, e or n to a card.
func (m *Model) reply(c *proposal, key string) tea.Cmd {
	switch strings.ToLower(key) {
	case "y":
		return m.yes(c)
	case "e":
		m.enterBox()
		m.talk.cur.editing = c
	case "n":
		c.state = cardDropped
		m.enterBox()
	}
	return nil
}

// yes checks the card again and, when it is still what was shown, runs its command.
func (m *Model) yes(c *proposal) tea.Cmd {
	if !m.takeYes(cardAsk(c)) {
		return nil
	}
	c.state = cardChecking
	api, p, t := m.talk.api, c.p, m.talk.cur
	return func() tea.Msg {
		now, same, err := api.Recheck(p)
		return talkCheckedMsg{t: t, c: c, now: now, same: same, err: err}
	}
}

func (msg talkCheckedMsg) take(m *Model) tea.Cmd {
	c := msg.c
	if c.state != cardChecking {
		return nil // retired while it was checked
	}
	switch {
	case msg.err != nil:
		c.state, c.out = cardFailed, "nothing written: "+clean(msg.err.Error())
		return nil
	case !msg.same:
		c.state = cardReplaced
		if m.talk.card == c {
			m.talk.card = nil
		}
		msg.t.note("the board changed since that card: nothing was written; read the new one")
		m.addCard(msg.t, msg.now)
		return nil
	case len(c.p.Command) < 2:
		c.state, c.out = cardFailed, "nothing written: the card has no command"
		return nil
	}
	c.state = cardApplying
	c.known = map[string]bool{}
	for _, g := range m.v.Groups {
		for _, it := range g.Items {
			c.known[it.ID] = true
		}
	}
	// Command[0] is this binary, which Exec runs.
	run, args := m.exec, c.p.Command[1:]
	return func() tea.Msg {
		out, err := run(args)
		return talkAppliedMsg{c: c, out: out, err: err}
	}
}

func (msg talkAppliedMsg) take(m *Model) tea.Cmd {
	msg.c.state = cardApplied
	if msg.err != nil {
		var lines []string
		for _, l := range strings.Split(msg.out, "\n") {
			if l = clean(l); l != "" {
				lines = append(lines, l)
			}
		}
		msg.c.state = cardFailed
		msg.c.out = strings.Join(append(lines, clean(msg.err.Error())), "\n")
	}
	if m.loading {
		m.stale = true
		return nil
	}
	cmd := m.reload()
	m.loading = cmd != nil
	return cmd
}

// follows opens the lane of the i-th slice of the card that has links.
func (m *Model) follows(i int) tea.Cmd {
	c := m.linked()
	if c == nil || i < 0 || i >= len(c.slices) {
		return nil
	}
	it, ok := m.became(c, c.slices[i])
	if !ok || !m.streamable(it) {
		return nil
	}
	for _, g := range listGroups(m.v) {
		if slices.ContainsFunc(g.Items, func(o view.Item) bool { return o.ID == it.ID }) {
			delete(m.collapsed, g.Name)
		}
	}
	m.leaveTalk()
	m.relist("i:" + it.ID)
	if cmd, ok := m.openStream(); ok {
		return cmd
	}
	return nil
}

// harnessLabel marks the Rex pane of a conversation in the full harness. It must not start
// with "hyp:", which the foreman reads as a lane's pane.
func (m Model) harnessLabel(session string) string {
	return conductorLabel + m.v.Project + ":" + session
}

// talkKey takes a key while the text box has the keys.
func (m Model) talkKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	t := m.talk.cur
	key := msg.String()
	if arm := m.talk.arm; arm.key != "" {
		switch key {
		case "enter":
			m.talk.arm = armed{}
			cmd := m.fire(arm)
			return m, cmd
		case "esc":
			m.talk.arm = armed{}
			return m, nil
		}
		m.typeOn()
	} else if arm, ok := m.arms(key); ok {
		m.talk.arm = arm
		return m, nil
	}
	switch key {
	case "ctrl+c":
		m.talk.api.Stop()
		return m, tea.Quit
	case "ctrl+p":
		m.openPalette()
	case "ctrl+x":
		m.talk.api.Stop()
	case "esc":
		m.talk.typing, t.editing = false, nil
	case "enter":
		switch {
		case strings.TrimSpace(t.box.String()) != "":
			cmd := m.send()
			return m, cmd
		case m.nextCard() != nil:
			m.focusCard(m.nextCard())
		}
	case "pgup", "pgdown":
		d := 1
		if key == "pgdown" {
			d = -1
		}
		m.inTalk(func(tm *Model) { tm.scrollStream(d * (tm.listHeight() - 1)) })
	default:
		if !t.box.key(msg) && (key == "up" || key == "down") {
			d := 1
			if key == "down" {
				d = -1
			}
			m.inTalk(func(tm *Model) { tm.scrollStream(d) })
		}
	}
	return m, nil
}

// talkHints is the footer while the box has the keys.
func (m Model) talkHints() [][2]string {
	t := m.talk.cur
	if a := m.talk.arm; a.key != "" {
		does := map[string]string{"y": "runs it", "e": "says what to change", "n": "drops the card", "o": "opens full Claude Code"}
		return [][2]string{{"enter", does[strings.ToLower(a.key)]}, {"any other key", "types on"}, {"esc", "takes it back"}}
	}
	out := [][2]string{{"enter", "send"}}
	if strings.TrimSpace(t.box.String()) != "" {
		out = append(out, [2]string{"ctrl+j", "new line"})
	} else if t.open() == nil && m.nextCard() != nil {
		out[0][1] = "card"
	}
	if m.talk.running != nil {
		out = append(out, [2]string{"ctrl+x", "stop"})
	}
	letters := func(hs ...[2]string) {
		if _, ok := m.arms(hs[0][0]); ok {
			out = append(out, hs...)
		}
	}
	letters([2]string{"y", "accept"}, [2]string{"e", "edit"}, [2]string{"n", "drop"})
	harness, back := [2]string{"o", "open in full Claude Code"}, [2]string{"esc", "back"}
	if m.w < twoFrom { // where not all fit, the way back is among those that do
		out = append(out, back, [2]string{"ctrl+p", "commands"})
		letters(harness)
		return out
	}
	letters(harness)
	return append(out, back, [2]string{"ctrl+p", "all commands"})
}

func (talkView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	switch msg.Mouse().Button {
	case tea.MouseWheelUp:
		m.inTalk(func(tm *Model) { tm.scrollStream(1) })
	case tea.MouseWheelDown:
		m.inTalk(func(tm *Model) { tm.scrollStream(-1) })
	case tea.MouseLeft:
		return m.talkClick(msg)
	}
	return nil
}

// talkClick does what the key for the thing clicked does.
func (m *Model) talkClick(msg tea.MouseMsg) tea.Cmd {
	if !m.talk.focus {
		m.enterTalk(m.talk.cur)
		m.talk.typing = false
	}
	m.talk.arm = armed{}
	for i := range 9 {
		if m.over(msg, "talk-link-"+strconv.Itoa(i)) {
			return m.follows(i)
		}
	}
	for i := range boxRows + 2 {
		if m.over(msg, "talk-box-"+strconv.Itoa(i)) {
			m.enterBox()
			return nil
		}
	}
	card, onCard := m.proposalAt(msg.Mouse().Y)
	switch {
	case !onCard:
	case card == m.talk.card && card.state == cardOpen:
		for _, k := range []string{"y", "e", "n"} {
			if m.over(msg, "talk-"+k) {
				return m.answer(k)
			}
		}
		return nil
	case len(m.cardKeys(card)) > 0:
		m.focusCard(card) // a second click answers
		return nil
	}
	m.talk.typing, m.talk.card = false, nil
	m.inTalk(func(tm *Model) {
		rows := tm.visible(tm.mainWidth())
		if i := msg.Mouse().Y - bodyTop - talkHead; i >= 0 && i < len(rows) && rows[i].key != "" {
			tm.toggle(rows[i].key)
		}
	})
	return nil
}

// proposalAt is the card drawn at line y of the screen.
func (m Model) proposalAt(y int) (*proposal, bool) {
	w := m.mainWidth()
	tm, _ := m.talkModel(w)
	rows := tm.visible(w)
	i := y - bodyTop - talkHead
	if i < 0 || i >= len(rows) {
		return nil, false
	}
	from := tm.pane.entries[rows[i].entry].from
	if from < 0 || from >= len(m.talk.cur.blocks) {
		return nil, false
	}
	n, ok := strings.CutPrefix(m.talk.cur.blocks[from].id, cardBlock)
	at, err := strconv.Atoi(n)
	if !ok || err != nil {
		return nil, false
	}
	return m.talk.cur.cards[at], true
}

// talkSide is the side panel beside a conversation: what it can see, what it has used, and what
// it may do, which its launch settings hold it to (internal/conductor).
type talkSide struct{ telemetryView }

func (talkSide) lines(m Model, w int) []string {
	t, on := m.theme, m.theme.Colours.Panel
	var out []string
	add := func(left, right []seg) { out = append(out, t.line(w, on, left, right)) }
	head := func(s string) { add(nil, nil); add([]seg{t.bold(s)}, nil) }
	fact := func(k, v string) {
		if v != "" {
			add([]seg{t.second(k)}, []seg{t.text(v)})
		}
	}

	head("What it can see")
	if s := m.v.Snapshot; m.haveV && s.Present {
		open := 0
		for _, g := range m.v.Groups {
			open += len(g.Items)
		}
		board := fmt.Sprintf("%d open", open)
		if _, old := m.snapshotNote(); old {
			board += ", " + formatAge(m.now().Sub(s.Taken)) + " old"
		}
		fact("Board", board)
	}
	if m.haveV {
		lanes := strconv.Itoa(len(m.v.Lanes))
		if m.slots > 0 {
			lanes += fmt.Sprintf(" of %d", m.slots)
		}
		fact("Lanes", lanes)
	}
	selected := "nothing"
	if it, ok := m.Selected(); ok {
		selected = orElse(numOf(it.Ref), clean(it.Title))
	}
	fact("Selected", selected)

	if cost, context := m.talk.cur.spent(); cost != "" || context != "" {
		head("This conversation")
		fact("Cost", cost)
		fact("Context", context)
	}
	for _, l := range []struct {
		name  string
		mark  seg
		items []string
	}{
		{"It may", t.green(m.tickMark()), []string{"Read the board and lanes", "Propose board changes"}},
		{"Only after your yes", t.orange(t.Glyphs.NeedsYou), []string{"Write to the board", "Pass a note to a lane", "Hold or stop a lane"}},
		{"Never", t.red(m.crossMark()), []string{"Approve or merge", "Pass a human gate"}},
	} {
		head(l.name)
		for _, s := range l.items {
			add([]seg{l.mark, t.second(" " + s)}, nil)
		}
	}
	return out
}

// talkListRow is one of the conductor's rows of the list, at w cells: the Conductor's two
// lines, or one of its conversations.
func (m Model) talkListRow(i, w int) []string {
	t, r := m.theme, m.rows[i]
	sel := m.marked(i)
	switch r.talk {
	case rowConductor:
		state := t.second("Ask, plan, or hand over work")
		waiting, changes := 0, 0
		for _, c := range m.talk.byID {
			if p := c.open(); p != nil {
				waiting, changes = waiting+1, changes+len(p.slices)
			}
		}
		switch {
		case changes > 0:
			state = t.orange(plural(changes, "change waits", "changes wait") + " for your yes")
		case waiting > 0:
			state = t.orange("A card waits for your yes")
		case m.talk.running != nil:
			state = t.second("Working on your message")
		}
		return []string{
			m.listLine(w, sel, []seg{t.blue(m.talkMark()).strong(), t.text(" "), t.bold("Conductor")}, []seg{t.dim("c")}),
			m.listLine(w, sel, []seg{t.text("  "), state}, nil),
		}
	case rowMore:
		return []string{m.listLine(w, sel, []seg{t.dim(fmt.Sprintf("    %d more", len(m.talk.list)-talksShown))}, nil)}
	}
	ref := m.talk.list[r.conv]
	mark := t.text(" ")
	if c := m.talk.byID[ref.ID]; c != nil {
		switch {
		case m.talk.running == c:
			mark = t.blue(m.workingMark())
		case c.open() != nil:
			mark = t.orange(t.Glyphs.NeedsYou)
		}
	}
	return []string{m.listLine(w, sel, []seg{t.text("  "), mark, t.text(" "), t.second(clean(ref.Title))},
		[]seg{t.dim(formatAge(m.now().Sub(ref.Updated)))})}
}
