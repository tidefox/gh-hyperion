package tui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The lane list (docs/ui-design.md, "Lanes"): the left column of the Lanes view. Its groups
// are Needs you, Working (the items in progress and in review) and Up next (the Ready ones); an
// empty one is not drawn. A lane is two lines: its state, title and age, then what it does now
// and the lines it has changed. The Inbox is on the board.

const (
	// groupUpNext is the list's name for the Ready items.
	groupUpNext = "Up next"
	// peekLines is the most lines a peek adds under a row.
	peekLines = 8
	// diffEvery is how often a lane's changed lines are counted again.
	diffEvery = 10 * time.Second
)

// listState is the list's part of the Model.
type listState struct {
	collapsed map[string]bool // group name -> folded
	groups    []view.Group    // what the list draws, made from the View's
	rows      []row
	cursor    int
	top       int  // the first row drawn
	placed    bool // the cursor was put on its opening item

	facts  map[string]laneFacts // by item
	reader *rowReader           // used by one pollRows command at a time
	busy   bool                 // such a command is running

	peek    string // the item peeked at, "" when none
	seen    seenStore
	opened  string // the item the operator has open
	seenErr error  // why what was seen could not be kept

	talkOpen bool   // the cursor or the keys are the conductor's (syncTalkRows)
	talkHeld string // the cursor's row while a conversation has the keys
}

// row is one entry of the list: a group header (item < 0), one of its items, or one of the
// conductor's rows above them (talk.go), which have no group.
type row struct {
	group, item int
	talk        talkRow
	conv        int // of a rowTalk, the conversation's index
}

// laneFacts is what the state directory and a lane's worktree say of an item, beyond the View.
type laneFacts struct {
	latest         string     // what it does now, else the last thing it said
	tail           []string   // the end of its output, for a peek
	steps          []laneStep // what it did, for the map (mapsteps.go)
	inTurn, parked bool
	news           time.Time // when it last finished or asked
	diff           *diffStat // nil when not counted
	doing          LaneBlock // its latest running call, else its last block (boardcard.go)
	// Where the lane is on its path, and whether that step failed (path.go).
	step              pathStep
	failed, pathKnown bool
	// The commit it pushed last, and when (mapci.go).
	head   string
	pushed time.Time
	// Of an item that waits on the operator, as its journal says: the pending needs_you entry's
	// kind, reason and time, or the answer given since.
	kind, asks, answer string
	since              time.Time
}

type diffStat struct{ added, removed int }

type laneListView struct{}

func (laneListView) lines(m Model, w int) []string { return m.list(w) }

func (laneListView) own(Model) []binding { return nil }

func (laneListView) does(m Model, a action) string {
	if r, ok := m.cursorRow(); ok && r.talk != rowLane {
		switch {
		case a == actOpen && r.talk == rowMore:
			return "more"
		case a == actOpen:
			return "conversation"
		case a == actHarness && r.talk == rowTalk:
			return "full harness"
		case a == actSide || a == actPeek || a == actDetail:
			return ""
		}
	}
	switch a {
	case actMove:
		return "select"
	case actSide:
		return "fold"
	case actPeek:
		if _, ok := m.Selected(); ok && !m.swapped() {
			return "peek"
		}
	case actBack:
		if m.peeking() && !m.swapped() {
			return "close"
		}
	case actPage:
		return "page"
	case actTop:
		return "first"
	case actBottom:
		return "last"
	case actDetail:
		if m.pane.log != nil && m.sideBySide() && !m.swapped() {
			return "detail"
		}
	case actOpen:
		if it, ok := m.Selected(); ok {
			return m.opens(it)
		}
		if g, ok := m.SelectedGroup(); ok && len(g.Items) > 0 {
			return "fold"
		}
	}
	return ""
}

// hinted is the bottom line of the list. The keys it leaves out are in ?, and c is on the
// Conductor's row.
func (laneListView) hinted(m Model) []named {
	open := named{act: actOpen}
	if _, ok := m.Selected(); ok {
		open.what = "open"
	}
	out := []named{{act: actMove, what: "lane"}, open, {act: actBack}, {act: actHarness},
		{act: actPeek, what: "peek"}, {act: actDetail}, {act: actDiff}, {act: actNext}, {act: actCommands}}
	if m.w < threeFrom { // where the telemetry is not on screen, say how to get it
		out = append(out, named{act: actTelemetry})
	}
	return out
}

// opens is what enter on the item does, "" when nothing.
func (m Model) opens(it view.Item) string {
	switch {
	case m.lanes != nil && it.Status == view.GroupNeedsYou:
		return "card"
	case m.streamable(it):
		return "stream"
	}
	return ""
}

func (laneListView) run(m *Model, a action, key string) tea.Cmd {
	d := 1
	if back1(key) {
		d = -1
	}
	switch a {
	case actPeek:
		if it, ok := m.Selected(); ok && m.peek != it.ID {
			m.peek = it.ID
		} else {
			m.peek = ""
		}
		m.reveal()
	case actBack:
		m.peek = ""
		m.reveal()
	case actMove:
		m.move(d)
	case actSide:
		m.fold(d < 0)
	case actDetail:
		m.level = (m.level + 1) % detailLevels
		m.regroup()
	case actPage:
		m.move(d * max(1, m.listHeight()/2))
	case actTop:
		m.moveTo(0)
	case actBottom:
		m.moveTo(len(m.rows) - 1)
	case actOpen:
		return m.openSelected()
	case actHarness:
		if r, ok := m.cursorRow(); ok && r.talk == rowTalk {
			return m.openHarness(m.talk.list[r.conv].ID)
		}
	}
	return nil
}

// openSelected opens the card of the selected item, else its lane's conversation, else folds
// the selected group.
func (m *Model) openSelected() tea.Cmd {
	if r, ok := m.cursorRow(); ok && r.talk != rowLane {
		m.openTalkRow(r)
		return nil
	}
	if m.openChoice() {
		return nil
	}
	if cmd, ok := m.openStream(); ok {
		return cmd
	}
	m.toggleAtCursor()
	return nil
}

// mouse moves the selection with the wheel, but not from under a conversation that has been
// entered: a click on a row leaves that, and a turn of the wheel is too easily made.
func (laneListView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	held := m.entered() || m.talk.focus
	switch b := msg.Mouse().Button; {
	case b == tea.MouseWheelUp && !held:
		m.move(-1)
	case b == tea.MouseWheelDown && !held:
		m.move(1)
	case b == tea.MouseLeft:
		for i := range m.rows {
			if !m.over(msg, rowID(i)) && !m.over(msg, rowID(i)+"-b") {
				continue
			}
			again := m.cursor == i
			m.cursor, m.pane.focus = i, false
			m.leaveTalk()
			m.reveal()
			if m.rows[i].item < 0 && m.rows[i].talk == rowLane {
				m.toggleAtCursor()
			} else if again { // a click on the selected item opens it, as enter does
				return m.openSelected()
			}
			return nil
		}
	}
	return nil
}

// rowID is the mouse zone of a row's first line; its second line's has "-b" added.
func rowID(i int) string { return fmt.Sprintf("row-%d", i) }

func (m Model) over(msg tea.MouseMsg, id string) bool {
	z := m.zone.Get(id)
	return z != nil && z.InBounds(msg)
}

func (m Model) cursorKey() string {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return ""
	}
	return m.keyOf(m.rows[m.cursor])
}

func (m Model) keyOf(r row) string {
	if r.talk != rowLane {
		return m.talkRowKey(r)
	}
	g := m.groups[r.group]
	if r.item < 0 {
		return "g:" + g.Name
	}
	return "i:" + g.Items[r.item].ID
}

// listGroups is the list's groups, without the empty ones.
func listGroups(v view.View) []view.Group {
	items := func(names ...string) (out []view.Item) {
		for _, n := range names {
			g, _ := v.Group(n)
			out = append(out, g.Items...)
		}
		return out
	}
	var out []view.Group
	for _, g := range []view.Group{
		{Name: view.GroupNeedsYou, Items: items(view.GroupNeedsYou)},
		{Name: view.GroupWorking, Items: items(view.GroupWorking, view.GroupInReview)},
		{Name: groupUpNext, Items: items(view.GroupReady)},
	} {
		if len(g.Items) > 0 {
			out = append(out, g)
		}
	}
	return out
}

// needingFirst moves the lanes whose pull request is to review from Working to Needs you, after
// those the View has there.
func (m Model) needingFirst(groups []view.Group) []view.Group {
	at := slices.IndexFunc(groups, func(g view.Group) bool { return g.Name == view.GroupWorking })
	if at < 0 {
		return groups
	}
	var review, rest []view.Item
	for _, it := range groups[at].Items {
		if m.needOf(it) == needReview {
			review = append(review, it)
		} else {
			rest = append(rest, it)
		}
	}
	if len(review) == 0 {
		return groups
	}
	var out []view.Group
	if at == 0 {
		out = append(out, view.Group{Name: view.GroupNeedsYou})
	}
	for _, g := range groups {
		if g.Name == view.GroupWorking {
			g.Items = rest
		}
		out = append(out, g)
	}
	out[0].Items = append(slices.Clone(out[0].Items), review...)
	return slices.DeleteFunc(out, func(g view.Group) bool { return len(g.Items) == 0 })
}

// buildRows lists the list's groups, each followed by its items unless the group is folded.
func (m *Model) buildRows() {
	m.groups = m.needingFirst(listGroups(m.v))
	m.rows = m.talkRows()
	if !m.listsTalks() {
		m.rows = m.rows[:min(1, len(m.rows))]
	}
	for gi, g := range m.groups {
		m.rows = append(m.rows, row{group: gi, item: -1})
		if m.collapsed[g.Name] {
			continue
		}
		for ii := range g.Items {
			m.rows = append(m.rows, row{group: gi, item: ii})
		}
	}
}

// regroupRows builds the rows again after the lanes' facts were read, with the cursor on the same one.
func (m *Model) regroupRows() {
	key := m.cursorKey()
	m.buildRows()
	if at := slices.IndexFunc(m.rows, func(r row) bool { return m.keyOf(r) == key }); at >= 0 {
		m.cursor = at
	}
	m.cursor = max(0, min(m.cursor, len(m.rows)-1))
}

// listsTalks says whether the conversations are listed under the Conductor row: while the
// cursor or the keys are the conductor's. While one has the keys it needs no row of its own,
// so they are listed only if there is another to go back to.
func (m Model) listsTalks() bool {
	other := func(r TalkRef) bool { return m.talk.cur == nil || r.ID != m.talk.cur.session }
	return m.talkOpen && (!m.talk.focus || slices.ContainsFunc(m.talk.list, other))
}

// syncTalkRows lists or folds away the conversations as the cursor and the keys come and go,
// and keeps the cursor on the row of the one on screen.
func (m *Model) syncTalkRows() {
	if m.talk.api == nil {
		return
	}
	key := m.cursorKey()
	r, ok := m.cursorRow()
	m.talkOpen = m.talk.focus || ok && r.talk != rowLane && !m.entered()
	own := "t:" + m.talk.cur.session
	// Leaving a conversation by esc leaves the cursor where it was: its row is listed now.
	if m.talk.focus || m.talkHeld != "" && key == m.talkHeld {
		key = own
	}
	m.buildRows()
	at := slices.IndexFunc(m.rows, func(r row) bool { return m.keyOf(r) == key })
	switch {
	case at >= 0:
		m.cursor = at
	case strings.HasPrefix(key, "t:"): // a conversation with no row is the Conductor's
		m.cursor = 0
	default:
		m.cursor = max(0, min(m.cursor, len(m.rows)-1))
	}
	m.talkHeld = ""
	if m.talk.focus {
		m.talkHeld = m.cursorKey()
	}
	m.reveal()
}

// place puts the cursor where the UI opens: on the first item that needs the operator, else
// the first working lane, else the first item. It does so once, when there is one.
func (m *Model) place() {
	if m.placed {
		return
	}
	best, rank := 0, 0
	for i, r := range m.rows {
		if r.item < 0 {
			continue
		}
		g := m.groups[r.group]
		n := 1
		switch {
		case g.Name == view.GroupNeedsYou:
			n = 3
		case g.Name == view.GroupWorking && g.Items[r.item].Lane != "":
			n = 2
		}
		if n > rank {
			best, rank = i, n
		}
	}
	if rank > 0 {
		m.cursor, m.placed = best, true
	}
}

// listSelect puts the cursor on the item that needs the operator, unfolding its group.
func (m *Model) listSelect(id string) {
	delete(m.collapsed, view.GroupNeedsYou)
	m.buildRows()
	for i := range m.rows {
		if m.keyOf(m.rows[i]) == "i:"+id {
			m.cursor = i
			return
		}
	}
}

func (m *Model) move(d int) { m.moveTo(m.cursor + d) }

// moveTo moves the cursor, which closes a peek.
func (m *Model) moveTo(i int) {
	m.peek = ""
	if len(m.rows) == 0 {
		m.cursor = 0
		return
	}
	m.cursor = max(0, min(i, len(m.rows)-1))
	m.reveal()
}

// toggleAtCursor folds or unfolds the group under the cursor; on an item it does nothing but
// keep the item selected.
func (m *Model) toggleAtCursor() {
	if m.cursor >= len(m.rows) {
		return
	}
	r := m.rows[m.cursor]
	if r.item >= 0 || r.group < 0 {
		return
	}
	m.setCollapsed(m.groups[r.group], !m.collapsed[m.groups[r.group].Name])
}

// fold folds (or unfolds) the group the cursor is in; from an item, folding moves the cursor to
// the group's header.
func (m *Model) fold(f bool) {
	if m.cursor >= len(m.rows) || m.rows[m.cursor].group < 0 {
		return
	}
	g := m.groups[m.rows[m.cursor].group]
	if f && m.rows[m.cursor].item >= 0 {
		for i := m.cursor; i >= 0; i-- {
			if m.rows[i].item < 0 {
				m.cursor = i
				break
			}
		}
	}
	m.setCollapsed(g, f)
}

func (m *Model) setCollapsed(g view.Group, f bool) {
	key := m.cursorKey()
	if f {
		m.collapsed[g.Name] = true
	} else {
		delete(m.collapsed, g.Name)
	}
	m.buildRows()
	for i := range m.rows {
		if m.keyOf(m.rows[i]) == key {
			m.cursor = i
			break
		}
	}
	m.reveal()
}

// revealList scrolls the list so that the whole of the cursor's row is on screen, and no
// room is left under the last row while there are rows above.
func (m *Model) revealList() {
	h := m.listHeight() - 1 // the empty line above the list
	// Each row's lines, and whether the last is empty; each row is drawn once for it.
	lines, under := make([]int, len(m.rows)), make([]bool, len(m.rows))
	for i := range m.rows {
		drawn := m.rowLines(i, m.listWidth())
		lines[i], under[i] = len(drawn), drawn[len(drawn)-1].mark < 0
	}
	span := func(from, to int) (n int) {
		for i := from; i <= to && i < len(m.rows); i++ {
			n += lines[i]
			// The empty line under the last one needs no room.
			if under[i] && (i == to || i == len(m.rows)-1) {
				n--
			}
		}
		return n
	}
	m.top = max(0, min(m.top, m.cursor, len(m.rows)-1))
	for m.top < m.cursor && span(m.top, m.cursor) > h {
		m.top++
	}
	for m.top > 0 && span(m.top-1, len(m.rows)-1) <= h {
		m.top--
	}
}

// listWidth is the cells a row is drawn in.
func (m Model) listWidth() int {
	if m.sideBySide() {
		return listCols - 2
	}
	return max(1, m.w-2)
}

// peeking says whether the row under the cursor is peeked at.
func (m Model) peeking() bool {
	it, ok := m.Selected()
	return ok && !m.board && !m.onMap() && m.peek == it.ID
}

// listed is one line of the list; mark is 0 and 1 for a row's first two lines, which take a
// click, 2 for any more, and -1 for an empty line between rows.
type listed struct {
	s    string
	mark int
}

// list draws the visible rows under one empty line, the first two lines of each marked as
// mouse zones.
func (m Model) list(w int) []string {
	t := m.theme
	on := t.Colours.Panel
	out := []string{t.fill(w, on)}
	h := m.listHeight()
	for i := m.top; i < len(m.rows) && len(out) < h; i++ {
		for _, l := range m.rowLines(i, w) {
			switch l.mark {
			case 0:
				l.s = m.zone.Mark(rowID(i), l.s)
			case 1:
				l.s = m.zone.Mark(rowID(i)+"-b", l.s)
			}
			if len(out) < h {
				out = append(out, l.s)
			}
		}
	}
	note := func(s seg) {
		if len(out) < h {
			out = append(out, t.inset(w, 1, on, []seg{s}, nil))
		}
	}
	if m.haveV && len(m.groups) == 0 {
		note(t.dim("no lanes, and nothing up next"))
	}
	for _, p := range m.v.Problems {
		note(t.dim(t.Glyphs.Alarm + " " + clean(p)))
	}
	if m.seenErr != nil {
		note(t.dim(t.Glyphs.Alarm + " cannot keep what was seen: " + clean(m.seenErr.Error())))
	}
	return out
}

// listLine is a line of a row at w cells, with one cell free at either end. A selected one is
// on the selected surface, or where there is none has the cursor's mark in the first cell.
func (m Model) listLine(w int, sel bool, left, right []seg) string {
	t := m.theme
	on, first := t.Colours.Panel, t.text(" ")
	if sel {
		if on = t.Colours.Selected; on == "" {
			first = t.bold(t.Glyphs.Cursor)
		}
	}
	return t.line(w-1, on, append([]seg{first}, left...), right) + t.fill(1, on)
}

// marked says whether the row is drawn as the selected one. A conversation that was entered is
// what is selected, also once its item has left the list.
func (m Model) marked(i int) bool {
	return i == m.cursor && (!m.entered() || m.keyOf(m.rows[i]) == "i:"+m.pane.log.item)
}

// rowLines is the lines of the row at i, each w cells. An item and the last of the conductor's
// rows have an empty line under them; a header has one above it only after another header.
func (m Model) rowLines(i, w int) []listed {
	t, r := m.theme, m.rows[i]
	empty := listed{t.fill(w, t.Colours.Panel), -1}
	var out []listed
	add := func(lines ...string) {
		for _, l := range lines {
			out = append(out, listed{l, min(len(out), 2)})
		}
	}
	if r.talk != rowLane {
		add(m.talkListRow(i, w)...)
		if i+1 == len(m.rows) || m.rows[i+1].talk == rowLane {
			out = append(out, empty)
		}
		return out
	}
	g := m.groups[r.group]
	sel := m.marked(i)
	if r.item < 0 {
		name := t.head(g.Name)
		if g.Name == view.GroupNeedsYou {
			name = t.orange(g.Name).strong()
		}
		left := []seg{name}
		if m.collapsed[g.Name] {
			left = []seg{t.dim(t.Glyphs.Collapsed + " "), name}
		}
		count := []seg{t.dim(strconv.Itoa(len(g.Items)))}
		if blocked, review := m.needs(g.Items); g.Name == view.GroupNeedsYou {
			count = t.needCounts(blocked, review, w-segsWidth(left)-3)
		}
		add(m.listLine(w, sel, left, count))
		if i > 0 && m.rows[i-1].item < 0 && m.rows[i-1].talk == rowLane {
			out = append([]listed{empty}, out...)
		}
		return out
	}

	it := g.Items[r.item]
	f := m.facts[it.ID]
	ready := g.Name == groupUpNext
	mark := t.dim(t.Glyphs.Open)
	if !ready {
		mark = m.stateMark(it)
	}
	var age []seg
	switch since := waitedSince(it, f); {
	case f.news.After(m.seen.at[it.ID]):
		age = []seg{t.green("new")}
	case !since.IsZero() && !ready:
		age = []seg{t.dim(formatAge(m.now().Sub(since)))}
	}
	add(m.listLine(w, sel, []seg{mark.strong(), t.text(" "), t.bold(clean(it.Title))}, age))

	now := m.doing(it, ready)
	var changed []seg
	if d := f.diff; d != nil && !ready {
		changed = t.changed(d.added, d.removed)
	}
	add(m.listLine(w, sel, []seg{t.text("  "), now}, changed))
	if sel && m.peek == it.ID {
		for _, l := range m.peekBody(it, w) {
			add(t.line(w, t.Colours.Panel, l, nil))
		}
	}
	return append(out, empty)
}

// waitedSince is when what the item's age counts began: the question or the wait, else the
// claim. It is never when the item joined the board.
func waitedSince(it view.Item, f laneFacts) time.Time {
	if it.Status == view.GroupNeedsYou && !f.since.IsZero() {
		return f.since
	}
	if it.Telemetry != nil {
		return it.Telemetry.Claimed
	}
	return time.Time{}
}

// doing is a row's second line: why the item waits, or what its lane does now.
func (m Model) doing(it view.Item, ready bool) seg {
	t, f := m.theme, m.facts[it.ID]
	if ready {
		if it.Held != "" {
			why := clean(it.Held)
			return t.second(strings.ToUpper(why[:min(1, len(why))]) + why[min(1, len(why)):])
		}
		if len(it.WaitsOn) > 0 {
			return t.second("Waits on " + clean(strings.Join(it.WaitsOn, ", ")))
		}
		return t.second("Ready for a free lane")
	}
	switch need := m.needOf(it); {
	case need != needNone && f.answer != "":
		return t.orange("answered: " + f.answer)
	case need != needNone:
		s := t.needWord(need)
		s.s = m.needLine(it)
		return s
	case f.latest == verifyingNow:
		return t.placed(localCheck, t.local(f.latest))
	}
	if c := m.ciOf(it); c.alone(m, it) {
		return c.says(m, 1000, 1) // the line cuts it
	}
	return t.second(f.latest)
}

// lineCounts is the lines added and removed, with a true minus sign where the glyphs have one.
func (t Theme) lineCounts(added, removed int) string {
	minus := "\u2212"
	if t.Glyphs.Name == "plain" {
		minus = "-"
	}
	return fmt.Sprintf("+%d %s%d", added, minus, removed)
}

// peekBody is what a peek shows under an item's row: why it waits, else the end of its output.
func (m Model) peekBody(it view.Item, w int) [][]seg {
	t, f := m.theme, m.facts[it.ID]
	room := max(1, w-4)
	var text []string
	switch {
	case f.asks != "":
		text = wrapped("", f.asks, room)
		text = text[:min(len(text), peekLines)]
	case len(f.tail) > 0:
		for _, s := range f.tail {
			text = append(text, wrapped("", s, room)...)
		}
		text = text[max(0, len(text)-peekLines):]
	case it.Contract != nil && it.Contract.DoneWhen != "":
		text = wrapped("", "done when "+it.Contract.DoneWhen, room)
		text = text[:min(len(text), peekLines)]
	default:
		text = []string{"nothing to show yet"}
	}
	out := make([][]seg, len(text))
	for i := range text {
		out[i] = []seg{t.text("   "), t.border(t.Glyphs.Rule), t.second(text[i])}
	}
	return out
}

// stateMark is a lane's state as one cell, in its colour.
func (m Model) stateMark(it view.Item) seg {
	t := m.theme
	pick := func(mark, ascii string) string {
		if t.Glyphs.Name == "plain" {
			return ascii
		}
		return mark
	}
	need := m.needOf(it)
	switch p := it.PR; {
	case need != needNone:
		return t.needMark(need)
	case p != nil && len(p.Checks.Failing) > 0:
		return t.red(pick(t.Glyphs.Fail, "x"))
	case p != nil && p.Checks.Counted > 0 && p.Checks.Passed == p.Checks.Counted:
		return t.green(pick(t.Glyphs.Pass, "+"))
	}
	if c := m.ciOf(it); c.alone(m, it) {
		return c.mark(m)
	}
	return t.ran(m.checkedAt(it), m.workingMark())
}

func (m Model) workingMark() string {
	if m.theme.Glyphs.Name == "plain" {
		return "*"
	}
	return m.theme.Glyphs.Pending // ●
}

// markOpened records what the operator has open: a conversation they entered. It
// is recorded when it is opened, when it has news while open, and when it is left.
func (m *Model) markOpened() {
	open := ""
	if m.reading() {
		open = m.pane.log.item
	}
	last := m.opened
	m.opened = open
	mark := func(item string) { m.seenErr = m.seen.mark(item, m.now()) }
	if last != "" && last != open {
		mark(last)
	}
	if open != "" && (open != last || m.facts[open].news.After(m.seen.at[open])) {
		mark(open)
	}
}

// rowReader reads the lanes' facts, keeping each stream's place and each diff's count.
type rowReader struct {
	logs  map[string]*LaneLog
	diffs map[string]countedDiff
}

type countedDiff struct {
	at   time.Time
	stat *diffStat
}

type rowsMsg map[string]laneFacts

type rowJob struct {
	it               view.Item
	item, worktree   string
	needsYou, parked bool
	verify           string // the project's verify command
	theme            Theme
	verifying        bool // the View saw it running, as the Stop hook's run of it
}

// pollRows reads the facts of the lanes on the list, unless a read is still running.
func (m *Model) pollRows() tea.Cmd {
	if m.lanes == nil || m.busy {
		return nil
	}
	var jobs []rowJob
	for _, g := range m.groups {
		if g.Name == groupUpNext {
			continue
		}
		for _, it := range g.Items {
			j := rowJob{it: it, item: it.ID, needsYou: it.Status == view.GroupNeedsYou, verify: m.verify, theme: m.theme,
				verifying: it.Telemetry != nil && it.Telemetry.Verifying()}
			if i := slices.IndexFunc(m.v.Lanes, func(l view.Lane) bool { return l.Item == it.ID }); i >= 0 {
				j.worktree, j.parked = m.v.Lanes[i].Worktree, m.v.Lanes[i].Parked != nil
			}
			jobs = append(jobs, j)
		}
	}
	if len(jobs) == 0 {
		return nil
	}
	if m.reader == nil {
		m.reader = &rowReader{logs: map[string]*LaneLog{}, diffs: map[string]countedDiff{}}
	}
	m.busy = true
	r, open, now, base := m.reader, m.lanes, m.now, m.v.BaseCI.Branch
	return func() tea.Msg {
		out := rowsMsg{}
		for _, j := range jobs {
			out[j.item] = r.read(j, open, now(), base)
		}
		return out
	}
}

func (r *rowReader) read(j rowJob, open func(string) (*LaneLog, error), now time.Time, base string) laneFacts {
	var f laneFacts
	if j.worktree != "" {
		d, ok := r.diffs[j.item]
		if !ok || now.Sub(d.at) >= diffEvery {
			d = countedDiff{at: now, stat: countDiff(j.worktree, base)}
			r.diffs[j.item] = d
		}
		f.diff = d.stat
	}
	unread := func(err error) laneFacts {
		f.latest = "cannot read the lane: " + oneLineText(err.Error())
		return f
	}
	log := r.logs[j.item]
	if log == nil {
		var err error
		if log, err = open(j.item); err != nil {
			return unread(err)
		}
		r.logs[j.item] = log
	}
	entries, err := log.jr.Read(log.project, log.item)
	if err != nil {
		return unread(err)
	}
	for _, e := range entries {
		switch e.Kind {
		case lanerec.KindNeedsYou, lanerec.KindReport, lanerec.KindReview:
			f.news = e.Time
		}
	}
	out, err := log.Poll()
	if err != nil {
		return unread(err)
	}
	if n := len(out.Blocks); n > 0 && out.Headless {
		f.doing = out.Blocks[n-1]
		for i := n - 1; i >= 0; i-- {
			if out.Blocks[i].Status == ToolRunning {
				f.doing = out.Blocks[i]
				break
			}
		}
	}
	for _, b := range out.Blocks[max(0, len(out.Blocks)-peekLines):] {
		for _, l := range blockLines(b) {
			if l = oneLineText(l); l != "" {
				f.tail = append(f.tail, l)
			}
		}
	}
	f.latest = doingNow(out.Blocks, j)
	f.step, f.failed, f.pathKnown = pathNow(out, j.it, f.latest == verifyingNow)
	f.head, f.pushed = pushedLast(entries)
	if f.latest == "" && len(f.tail) > 0 { // nothing said yet, or a lane with no stream
		f.latest = f.tail[len(f.tail)-1]
	}
	if j.parked {
		f.latest = "parked at a usage limit"
	}
	f.steps = newStepReader(j.theme, orElse(j.worktree, out.Worktree), j.verify).steps(out.Blocks)
	f.inTurn, f.parked = out.inTurn(), j.parked
	if j.needsYou {
		kind, reason, answer := pendingAsk(entries)
		f.kind, f.asks, f.answer = kind, oneLineText(reason), oneLineText(answer)
		for i := len(entries) - 1; (kind != "" || reason != "") && i >= 0; i-- {
			if entries[i].Kind == lanerec.KindNeedsYou {
				f.since = entries[i].Time
				break
			}
		}
	}
	return f
}

const verifyingNow = "Running the local verify"

// doingNow is what the lane does now: the verify, else the latest call still running, else the
// last thing it said.
func doingNow(blocks []LaneBlock, j rowJob) string {
	if j.verifying {
		return verifyingNow
	}
	var running *LaneBlock
	said := ""
	for i := len(blocks) - 1; i >= 0; i-- {
		switch b := &blocks[i]; {
		case b.Kind == BlockTool && b.Status == ToolRunning:
			if b.Tool == "Bash" && view.RunsVerify(b.Text, j.verify) {
				return verifyingNow
			}
			if running == nil {
				running = b
			}
		case b.Kind == BlockText && said == "":
			said = proseLine(b.Text)
		}
	}
	if running == nil {
		return said
	}
	rel := running.Text
	if j.worktree != "" {
		if rel == j.worktree {
			rel = "the worktree"
		}
		rel = strings.TrimPrefix(rel, j.worktree+"/")
	}
	switch toolClass(running.Tool) {
	case classRead:
		return "Reading " + rel
	case classSearch:
		if rel != running.Text { // a path; else it is what is searched for
			return "Reading " + rel
		}
		return "Searching for " + rel
	case classEdit:
		return "Editing " + rel
	}
	switch {
	case running.Tool == "Bash" && view.TestCommand(running.Text):
		return "Running " + running.Text
	case running.desc != "":
		return running.desc
	case running.Tool == "Bash":
		return "Running " + running.Text
	}
	return "Running " + running.Tool
}

// blockLines is a block as the list says it: a journal entry without its date, a turn's card
// as its title.
func blockLines(b LaneBlock) []string {
	switch b.Kind {
	case BlockTool:
		return []string{b.Tool + " " + b.Text}
	case BlockCard:
		return b.Card[:1]
	case BlockTurn:
		return []string{"turn: " + b.Text}
	case BlockEvent:
		if _, what, ok := strings.Cut(b.Text, "Z "); ok {
			return []string{what}
		}
	}
	return strings.Split(b.Text, "\n")
}

// countDiff counts the lines the lane's commits change against the base branch; nil when git
// cannot say. It is the lane's own diff, read only (laneGit). Lines not yet committed are not
// counted.
func countDiff(worktree, base string) *diffStat {
	if base == "" {
		base = "HEAD" // origin/HEAD: the default branch
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _, err := laneGit(ctx, worktree, wholeBytes, diffArgs("--numstat", "refs/remotes/origin/"+base+"...HEAD", "--")...)
	if err != nil {
		return nil
	}
	d := &diffStat{}
	for _, l := range strings.Split(string(out), "\n") {
		if p := strings.Fields(l); len(p) >= 3 { // a binary file's "-" counts as none
			a, _ := strconv.Atoi(p[0])
			r, _ := strconv.Atoi(p[1])
			d.added, d.removed = d.added+a, d.removed+r
		}
	}
	return d
}
