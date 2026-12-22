package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The conductor's conversations (docs/ui-design.md, "Conductor"; docs/adr/0031): discuss,
// propose, yes, follow. The harness runs behind Talker and can only read and propose. A
// proposal is drawn as a card with its exact command, and the UI runs that command only on y
// to that card while the card has the focus and its command is on screen. A card is checked
// again at the yes, and a message sent after it retires it.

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
	// cardBlock begins the id of the block that stands for a card in a conversation.
	cardBlock = "card:"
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

// cardState is where a proposal's card stands.
type cardState int

const (
	cardOpen cardState = iota // waits for a yes
	cardChecking
	cardApplying
	cardApplied
	cardFailed
	cardDropped
	cardReplaced
)

type slice struct {
	ref                   string // the item's reference in the set; "" for one the set adds
	key                   string // the name the set's other changes use for it
	title, size, doneWhen string
	files, after          []string
}

type proposal struct {
	p      TalkProposal
	slices []slice
	state  cardState
	out    string          // the command's answer, or why nothing ran
	known  map[string]bool // the items there were when it was applied
}

// talk is one conversation as this run of the UI has it.
type talk struct {
	session string // "" until the harness has one
	title   string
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
	focus  bool // the keys are the conversation's
	typing bool // and go to the text box
	card   bool // or answer the card

	running *talk
	live    *liveEvents
	err     error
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
		t = &talk{session: ref.ID, title: ref.Title}
		t.note("earlier turns are kept by the harness, not here: o shows them in full")
		m.talk.byID[ref.ID] = t
	}
	return t
}

// followTalk shows the conversation of the row under the cursor, unless the operator is in
// one.
func (m *Model) followTalk() {
	r, ok := m.cursorRow()
	if m.talk.api == nil || m.talk.focus || !ok {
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
func (m Model) onTalk() bool {
	if m.talk.api == nil || m.swapped() || m.board {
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
	m.talk.cur, m.talk.focus, m.talk.typing, m.talk.card = t, true, true, false
	key := "t:"
	if t.session != "" {
		key += t.session
	}
	m.relist(key)
}

func (m *Model) leaveTalk() { m.talk.focus, m.talk.typing, m.talk.card = false, false, false }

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

// note adds a line of the UI's own to a conversation.
func (t *talk) note(s string) {
	t.blocks = append(t.blocks, LaneBlock{Kind: BlockEvent, Text: s})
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
			b := &t.blocks[i]
			b.Ended = now
			b.Output, b.Earlier = outputTail(e.Text)
			if b.Status != ToolDenied {
				b.Status = ToolOK
				if e.IsError {
					b.Status = ToolError
				}
			}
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

// withoutProposals is text with each change-set fence named instead of shown.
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
			out = append(out, "(a change set: see its card)")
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
	var said []string
	for _, l := range strings.Split(message, "\n") {
		if len(said) == 0 {
			said = append(said, "you: "+l)
			continue
		}
		said = append(said, "     "+l)
	}
	t.blocks = append(t.blocks, LaneBlock{Kind: BlockEvent, Text: "\n" + strings.Join(said, "\n")})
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
	// A turn that failed before the harness answered started no session to resume.
	if res.Session != "" && (msg.err == nil || len(res.Proposals) > 0 || t.answered()) {
		t.session = res.Session
		m.talk.byID[t.session] = t
		if t == m.talk.draft {
			m.talk.draft = &talk{}
		}
	}
	if msg.err != nil {
		t.note("the turn did not end: " + clean(msg.err.Error()))
		// What never reached a session, or started none, goes back to the box.
		if (t.session == "" || res.Session == "") && t.box.String() == "" {
			t.box.insert(msg.message)
		}
	}
	for _, why := range res.Refused {
		t.note("no card: " + clean(why))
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
	t.cards = append(t.cards, &proposal{p: p, slices: m.slicesOf(p.Set)})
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

// focusable says whether there is a card to give the keys to: one that waits for a yes, or
// the latest one applied, for its links.
func (t *talk) focusable() bool {
	return t.open() != nil || t.last() != nil && t.last().state == cardApplied
}

// last is the latest card, whose links the digits open.
func (t *talk) last() *proposal {
	if len(t.cards) == 0 {
		return nil
	}
	return t.cards[len(t.cards)-1]
}

// slicesOf reads a change set into the slices a card shows, in the order they can be worked.
// The set passed `hyp board apply`; what cannot be read here is still in the card's diff.
func (m Model) slicesOf(set []byte) []slice {
	type part struct {
		Key, Title, Body, Size string
	}
	var s struct {
		Changes []struct {
			Op, Item, Key, By string
			Title, Body, Size *string
			Parts             []part
		}
	}
	if json.Unmarshal(set, &s) != nil {
		return nil
	}
	var out []slice
	fill := func(sl *slice, title, body, size *string) {
		if title != nil {
			sl.title = *title
		}
		if size != nil {
			sl.size = *size
		}
		if body != nil {
			if spec, _, err := lane.ParseSpec(*body); err == nil {
				sl.files, sl.doneWhen = spec.Paths, spec.DoneWhen
			}
		}
	}
	// named is the slice a change means: by its key, or by the item's reference.
	named := func(ref string) int {
		if i := slices.IndexFunc(out, func(sl slice) bool { return ref != "" && (sl.key == ref || sl.ref == ref) }); i >= 0 {
			return i
		}
		sl := slice{ref: ref, key: ref, title: ref}
		if it, ok := m.itemNamed(ref); ok {
			sl.title, sl.size = it.Title, it.Size
			if c := it.Contract; c != nil {
				sl.files, sl.doneWhen = c.Paths, c.DoneWhen
			}
		}
		out = append(out, sl)
		return len(out) - 1
	}
	added := func(p part) {
		sl := slice{key: p.Key}
		fill(&sl, &p.Title, &p.Body, &p.Size)
		out = append(out, sl)
	}
	var blocks [][2]string
	for _, c := range s.Changes {
		switch c.Op {
		case "add":
			p := part{Key: c.Key}
			if c.Title != nil {
				p.Title = *c.Title
			}
			if c.Body != nil {
				p.Body = *c.Body
			}
			if c.Size != nil {
				p.Size = *c.Size
			}
			added(p)
		case "split":
			for _, p := range c.Parts {
				added(p)
			}
		case "edit":
			i := named(c.Item)
			fill(&out[i], c.Title, c.Body, c.Size)
		case "promote":
			named(c.Item)
		case "block":
			blocks = append(blocks, [2]string{c.Item, c.By})
		}
	}
	for _, b := range blocks {
		i := named(b[0])
		out[i].after = append(out[i].after, b[1])
	}
	return ordered(out)
}

// ordered puts each slice after the ones it waits on, else as it came, and names what it
// waits on by number.
func ordered(in []slice) []slice {
	at := func(list []slice, ref string) int {
		return slices.IndexFunc(list, func(s slice) bool { return ref != "" && (s.key == ref || s.ref == ref) })
	}
	var out []slice
	done := make([]bool, len(in))
	for len(out) < len(in) {
		next := slices.IndexFunc(in, func(s slice) bool {
			i := at(in, s.key)
			if i >= 0 && done[i] {
				return false
			}
			return !slices.ContainsFunc(s.after, func(ref string) bool { j := at(in, ref); return j >= 0 && !done[j] })
		})
		if next < 0 || done[next] { // no order holds: keep what is left as it came
			next = slices.Index(done, false)
		}
		done[next] = true
		out = append(out, in[next])
	}
	for i := range out {
		var after []string
		for _, ref := range out[i].after {
			if j := at(out, ref); j >= 0 {
				ref = strconv.Itoa(j + 1)
			}
			after = append(after, ref)
		}
		out[i].after = after
	}
	return out
}

// itemNamed is the item on the board that a change set names by ID, #N or owner/name#N.
func (m Model) itemNamed(ref string) (view.Item, bool) {
	for _, g := range m.v.Groups {
		for _, it := range g.Items {
			if ref != "" && (it.ID == ref || it.Ref == ref || strings.HasPrefix(ref, "#") && strings.HasSuffix(it.Ref, ref)) {
				return it, true
			}
		}
	}
	return view.Item{}, false
}

// became is the item a slice of an applied card is now. A new one is known by its title among
// the items that were not there at the yes, so it is found once the foreman's next tick
// shows it.
func (m Model) became(c *proposal, s slice) (view.Item, bool) {
	if c.state != cardApplied {
		return view.Item{}, false
	}
	if s.ref != "" {
		return m.itemNamed(s.ref)
	}
	for _, g := range m.v.Groups {
		for _, it := range g.Items {
			if it.Title == s.title && !c.known[it.ID] {
				return it, true
			}
		}
	}
	return view.Item{}, false
}

func (m Model) talkMark() string {
	if m.theme.Glyphs.Name == "plain" {
		return "@"
	}
	return "\u25c8" // ◈
}

// cardText is a card at w cells, and how many of its last lines must be on screen for a yes
// to count: the command and the keys.
func (m Model) cardText(c *proposal, latest bool, w int) (out []string, must int) {
	t := m.theme
	room := max(8, w-3)
	add := func(mark, s string) { out = append(out, wrapped(mark, s, room)...) }
	n := fmt.Sprintf("%d slices", len(c.slices))
	if len(c.slices) == 1 {
		n = "1 slice"
	}
	head := t.NeedsYou.Render(t.Glyphs.NeedsYou + " Proposal: " + n)
	if c.state != cardOpen {
		head = t.Group.Render("Proposal: " + n)
	}
	out = append(out, "", head)
	for i, s := range c.slices {
		num := fmt.Sprintf("%d. ", i+1)
		title := s.title
		if s.size != "" {
			title += "  (size " + s.size + ")"
		}
		add(num, title)
		add("   files: ", orElse(strings.Join(s.files, ", "), "not said"))
		add("   done when: ", orElse(s.doneWhen, "not said"))
		if len(s.after) > 0 {
			add("   after: ", strings.Join(s.after, ", "))
		}
		if it, ok := m.became(c, s); ok {
			where := it.Status
			if it.Lane != "" {
				where = "lane " + it.Lane + ", " + it.Status
			}
			link := clean("-> " + orElse(it.Ref, it.ID) + " " + where)
			if latest && m.streamable(it) && i < 9 {
				link += fmt.Sprintf("  (%d opens)", i+1)
			}
			link = t.Title.Render(ansi.Truncate(link, room-3, t.Glyphs.Ellipsis))
			if latest {
				link = m.zone.Mark("talk-link-"+strconv.Itoa(i), link)
			}
			out = append(out, "   "+link)
		}
	}
	out = append(out, "", t.Muted.Render("it would write:"))
	// The diff's indent is kept; the titles in it are other people's text.
	for _, l := range strings.Split(strings.TrimRight(c.p.Diff, "\n"), "\n") {
		l = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, ansi.Strip(l))
		out = append(out, strings.Split(ansi.Wrap("  "+l, room, ""), "\n")...)
	}
	out = append(out, "")
	command := strings.Split(ansi.Wrap(c.p.CommandLine, room, ""), "\n")
	out = append(out, command...)
	var foot string
	switch c.state {
	case cardOpen:
		if m.talk.card && c == m.talk.cur.open() {
			foot = m.zone.Mark("talk-y", t.Key.Render("y")+" run it") + "   " +
				m.zone.Mark("talk-e", t.Key.Render("e")+" edit") + "   " +
				m.zone.Mark("talk-n", t.Key.Render("n")+" drop")
		} else {
			foot = m.zone.Mark("talk-card", t.Muted.Render("enter on an empty box, or a click, then y, e or n"))
		}
	case cardChecking:
		foot = t.Muted.Render("checking the board again" + t.Glyphs.Ellipsis)
	case cardApplying:
		foot = t.Muted.Render("running" + t.Glyphs.Ellipsis)
	case cardApplied:
		foot = t.Good.Render(t.Glyphs.Pass + " applied")
	case cardFailed:
		foot = t.Alarm.Render(t.Glyphs.Fail + " refused or failed")
	case cardDropped:
		foot = t.Muted.Render("dropped: nothing was written")
	case cardReplaced:
		foot = t.Muted.Render("replaced: nothing was written")
	}
	out = append(out, ansi.Truncate(foot, room, t.Glyphs.Ellipsis))
	must = len(command) + 1
	if c.out != "" {
		before := len(out)
		for _, l := range strings.Split(strings.TrimRight(c.out, "\n"), "\n") {
			add("  ", l)
		}
		must += len(out) - before
	}
	return out, must
}

// talkModel is the Model with the current conversation as its stream pane, sized to the room
// above the box, so that it is drawn, scrolled and opened exactly as a lane's is.
func (m Model) talkModel(w int) (Model, []string) {
	t := m.talk.cur
	box := m.boxLines(w)
	blocks := slices.Clone(t.blocks)
	for i, b := range blocks {
		if n, ok := strings.CutPrefix(b.id, cardBlock); ok && b.Kind == BlockEvent {
			at, _ := strconv.Atoi(n)
			lines, _ := m.cardText(t.cards[at], at == len(t.cards)-1, w)
			blocks[i].Text = strings.Join(lines, "\n")
		}
	}
	if len(blocks) == 0 {
		blocks = []LaneBlock{{Kind: BlockEvent, Text: "Say what you want. It reads the board and the code, asks, and proposes."}}
	}
	if m.talk.running == t {
		blocks = append(blocks, LaneBlock{Kind: BlockEvent, Text: m.theme.Muted.Render(m.workingMark() + " working, ctrl+x stops it")})
	}
	p := t.pane
	p.out = LaneOutput{Headless: true, Blocks: blocks}
	p.entries, p.read, p.cache = group(p.out, m.level), true, &lineCache{}
	p.focus = m.talk.focus && !m.talk.typing
	if p.toggled == nil {
		p.toggled = map[string]bool{}
		t.pane.toggled = p.toggled
	}
	m.pane, m.board = p, false
	m.h -= len(box)
	return m, box
}

// inTalk runs f on the conversation as a stream pane and keeps where it left it.
func (m *Model) inTalk(f func(tm *Model)) {
	tm, _ := m.talkModel(m.mainWidth())
	f(&tm)
	p := &m.talk.cur.pane
	p.held, p.top, p.sel = tm.pane.held, tm.pane.top, tm.pane.sel
}

// boxLines is the text box.
func (m Model) boxLines(w int) []string {
	out := m.theme.composer(&m.talk.cur.box, w, m.talk.focus && m.talk.typing, "Ask the conductor", m.sendHint())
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
		cost = fmt.Sprintf("$%.2f estimate", t.cost)
	}
	if t.context > 0 {
		context = formatTokens(t.context)
		if t.window > 0 {
			context += fmt.Sprintf(" of %s (%d%%)", formatTokens(t.window), t.context*100/t.window)
		}
	}
	return cost, context
}

type talkView struct{}

func (talkView) lines(m Model, w int) []string {
	t, c := m.theme, m.talk.cur
	tm, box := m.talkModel(w)
	title := t.Title.Render(m.talkMark()+" Conductor") + "  " + t.Group.Render(clean(orElse(c.title, "new conversation")))
	if m.talk.focus && !m.talk.typing {
		title = t.Title.Render(t.Glyphs.Cursor) + title
	}
	cost, _ := c.spent()
	switch {
	case c.pane.held:
		title += t.Warn.Render("  scrolled up")
	case cost != "":
		title += t.Muted.Render("  " + cost)
	}
	if m.talk.err != nil {
		title = t.Alarm.Render("conductor: " + clean(m.talk.err.Error()))
	}
	out := []string{title}
	for _, r := range tm.visible(w) {
		out = append(out, r.text)
	}
	for len(out) < m.listHeight()-len(box) {
		out = append(out, "")
	}
	return append(out[:max(0, min(len(out), m.listHeight()-len(box)))], box...)
}

func (talkView) own(m Model) []binding {
	out := []binding{
		{actDetail, []string{"v"}, "v"},
		{actBottom, []string{"end", "G"}, "G"},
		{actHarness, []string{"o"}, "o"},
		{actBack, []string{"esc"}, "esc"},
		{actBack, []string{"left", "h"}, ""},
	}
	if m.talk.card {
		keys := []string{"y", "e", "n", "Y", "E", "N", "1", "2", "3", "4", "5", "6", "7", "8", "9"}
		out = append([]binding{{actPick, keys, "y/e/n"}}, out...)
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
		case !m.talk.card && m.talk.cur.focusable():
			return "card"
		}
		return "type"
	case actHarness:
		if m.talk.cur.session != "" {
			return "full harness"
		}
	case actPick:
		return "answer"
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
		if m.talk.card {
			m.talk.card = false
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
		case !m.talk.card && m.talk.cur.focusable():
			m.focusCard()
		default:
			m.talk.typing, m.talk.card = true, false
		}
	case actHarness:
		return m.openHarness(m.talk.cur.session)
	case actPick:
		return m.answer(key)
	}
	return nil
}

// focusCard gives the open card the keys, at the end of the conversation.
func (m *Model) focusCard() {
	m.talk.typing, m.talk.card = false, true
	m.talk.cur.pane.held, m.talk.cur.pane.sel = false, ""
}

// answer is a letter or a digit on the card.
func (m *Model) answer(key string) tea.Cmd {
	if n, err := strconv.Atoi(key); err == nil {
		return m.follows(n - 1)
	}
	c := m.talk.cur.open()
	if c == nil || !m.talk.card {
		return nil
	}
	switch strings.ToLower(key) {
	case "y":
		return m.yes(c)
	case "e":
		m.talk.typing, m.talk.card = true, false
		m.conductor.note = "say what to change: a new card follows"
	case "n":
		c.state, m.talk.card, m.talk.typing = cardDropped, false, true
	}
	return nil
}

// onScreen says whether the end of the card, with its command, is in view.
func (m Model) onScreen(c *proposal) bool {
	if m.swapped() || m.board || m.overlay() != nil {
		return false
	}
	w := m.mainWidth()
	tm, _ := m.talkModel(w)
	at := slices.Index(m.talk.cur.cards, c)
	block := slices.IndexFunc(m.talk.cur.blocks, func(b LaneBlock) bool { return b.id == cardBlock+strconv.Itoa(at) })
	if at < 0 || block < 0 {
		return false
	}
	_, must := m.cardText(c, at == len(m.talk.cur.cards)-1, w)
	rows := 0
	for i, l := tm.first(w); i < len(tm.pane.entries) && rows < tm.bodyHeight(); i, l = i+1, 0 {
		n := len(tm.entryLines(i, w)) - l
		if tm.pane.entries[i].from == block {
			return n >= must && rows+n <= tm.bodyHeight()
		}
		rows += n
	}
	return false
}

// yes checks the card again and, when it is still what was shown, runs its command.
func (m *Model) yes(c *proposal) tea.Cmd {
	if !m.onScreen(c) {
		m.conductor.note = "nothing run: bring the card's command on screen first (G, or a larger terminal)"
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
		m.talk.card = false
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

// follows opens the lane of the i-th slice of the latest card.
func (m *Model) follows(i int) tea.Cmd {
	c := m.talk.cur.last()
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
	switch key := msg.String(); key {
	case "ctrl+c":
		m.talk.api.Stop()
		return m, tea.Quit
	case "ctrl+p":
		m.openPalette()
	case "ctrl+x":
		m.talk.api.Stop()
	case "esc":
		m.talk.typing = false
	case "enter":
		switch {
		case strings.TrimSpace(t.box.String()) != "":
			cmd := m.send()
			return m, cmd
		case t.focusable():
			m.focusCard()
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
	out := [][2]string{{"enter", "send"}, {"ctrl+j", "new line"}, {"esc", "leave the box"}}
	if strings.TrimSpace(m.talk.cur.box.String()) == "" && m.talk.cur.focusable() {
		out[0] = [2]string{"enter", "card"}
	}
	if m.talk.running != nil {
		out = append(out, [2]string{"ctrl+x", "stop"})
	}
	return append(out, [2]string{"ctrl+p", "acts"})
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
	switch {
	case m.talk.card && m.over(msg, "talk-y"):
		return m.answer("y")
	case m.talk.card && m.over(msg, "talk-e"):
		return m.answer("e")
	case m.talk.card && m.over(msg, "talk-n"):
		return m.answer("n")
	case m.over(msg, "talk-card") && m.talk.cur.open() != nil:
		m.focusCard()
		return nil
	}
	for i := range 9 {
		if m.over(msg, "talk-link-"+strconv.Itoa(i)) {
			return m.follows(i)
		}
	}
	for i := 1; i <= boxRows; i++ {
		if m.over(msg, "talk-box-"+strconv.Itoa(i)) {
			m.talk.typing, m.talk.card = true, false
			return nil
		}
	}
	m.talk.typing, m.talk.card = false, false
	m.inTalk(func(tm *Model) {
		rows := tm.visible(tm.mainWidth())
		if i := msg.Mouse().Y - bodyTop - 1; i >= 0 && i < len(rows) && rows[i].key != "" {
			tm.toggle(rows[i].key)
		}
	})
	return nil
}

// talkSide is the telemetry column beside a conversation: what was measured of it.
type talkSide struct{ telemetryView }

func (talkSide) lines(m Model, w int) []string {
	t, c := m.theme, m.talk.cur
	out := []string{"", " " + t.Group.Render("conversation")}
	cost, context := c.spent()
	if cost != "" {
		out = append(out, " "+t.Muted.Render("cost ")+cost)
	}
	if context != "" {
		out = append(out, " "+t.Muted.Render("context ")+context)
	}
	for i := range out {
		out[i] = ansi.Truncate(out[i], w, t.Glyphs.Ellipsis)
	}
	return out
}

// talkListRow is one of the conductor's rows of the list, at w cells: the Conductor's two
// lines, or one of its conversations.
func (m Model) talkListRow(i, w int) []string {
	t, r := m.theme, m.rows[i]
	sel := i == m.cursor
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
