package tui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The lane list (docs/ui-design.md, "Lanes"): the left column of the Lanes view. Its groups
// are Needs you, Working (the items in progress and in review) and Up next (the Ready ones); an
// empty one is not drawn. A lane is two lines: its state, title and age, then its latest line
// and the lines it has changed. The Inbox is on the board.

const (
	// shortRefBelow is the width under which a row names its item as `#12`, leaving the
	// title room.
	shortRefBelow = 60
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
	latest string    // its latest line
	tail   []string  // the end of its output, for a peek
	asks   string    // why it waits on the operator
	news   time.Time // when it last finished or asked
	diff   *diffStat // nil when not counted
	doing  LaneBlock // its latest running call, else its last block (boardcard.go)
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
		case a == actSide || a == actPeek:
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

func (laneListView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	switch msg.Mouse().Button {
	case tea.MouseWheelUp:
		m.move(-1)
	case tea.MouseWheelDown:
		m.move(1)
	case tea.MouseLeft:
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

// buildRows lists the list's groups, each followed by its items unless the group is folded.
func (m *Model) buildRows() {
	m.groups = listGroups(m.v)
	m.rows = m.talkRows()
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
	h := m.listHeight()
	span := func(from, to int) (n int) {
		for i := from; i <= to && i < len(m.rows); i++ {
			n += m.rowHeight(i)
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

// rowHeight is the lines the row takes.
func (m Model) rowHeight(i int) int {
	r := m.rows[i]
	if r.item < 0 {
		return 1
	}
	g := m.groups[r.group]
	n := 2
	if g.Name == groupUpNext {
		n = 1
	}
	if it := g.Items[r.item]; m.peek == it.ID && i == m.cursor {
		n += len(m.peekBody(it, listCols))
	}
	return n
}

// peeking says whether the row under the cursor is peeked at.
func (m Model) peeking() bool {
	it, ok := m.Selected()
	return ok && !m.board && m.peek == it.ID
}

// list draws the visible rows, the first two lines of each marked as mouse zones.
func (m Model) list(w int) []string {
	t := m.theme
	var out []string
	h := m.listHeight()
	for i := m.top; i < len(m.rows) && len(out) < h; i++ {
		for n, l := range m.row(i, w) {
			switch n {
			case 0:
				l = m.zone.Mark(rowID(i), l)
			case 1:
				l = m.zone.Mark(rowID(i)+"-b", l)
			}
			if len(out) < h {
				out = append(out, l)
			}
		}
	}
	note := func(s string) {
		if len(out) < h {
			out = append(out, t.Muted.Render(ansi.Truncate(" "+s, w, t.Glyphs.Ellipsis)))
		}
	}
	if m.haveV && len(m.groups) == 0 {
		note("no lanes, and nothing up next")
	}
	for _, p := range m.v.Problems {
		note(t.Glyphs.Alarm + " " + p)
	}
	if m.seenErr != nil {
		note(t.Glyphs.Alarm + " cannot keep what was seen: " + m.seenErr.Error())
	}
	return out
}

// row is the lines of the row at i, each w cells.
func (m Model) row(i, w int) []string {
	t, r := m.theme, m.rows[i]
	if r.talk != rowLane {
		return []string{m.talkListRow(i, w)}
	}
	g := m.groups[r.group]
	sel := i == m.cursor
	cur := " "
	if sel {
		cur = t.Glyphs.Cursor
	}
	if r.item < 0 {
		chev := t.Glyphs.Expanded
		if m.collapsed[g.Name] {
			chev = t.Glyphs.Collapsed
		}
		mark, style := "", t.Group
		switch g.Name {
		case view.GroupNeedsYou:
			mark, style = t.Glyphs.NeedsYou+" ", t.NeedsYou
		case view.GroupWorking:
			mark = m.workingMark() + " "
		}
		head := cur + chev + " " + mark + g.Name + "  "
		count := strconv.Itoa(len(g.Items))
		if sel {
			return []string{t.Selected.Render(padTo(head+count, w, t.Glyphs.Ellipsis))}
		}
		return []string{padTo(style.Render(head)+t.Muted.Render(count), w, t.Glyphs.Ellipsis)}
	}

	it := g.Items[r.item]
	f := m.facts[it.ID]
	name := orElse(it.Ref, it.ID)
	if w < shortRefBelow {
		name = shortRef(it)
	}
	mark, markStyle := " ", t.Muted
	if g.Name != groupUpNext {
		mark, markStyle = m.stateMark(it)
	}
	var meta []string
	if f.news.After(m.seen.at[it.ID]) {
		meta = append(meta, "new")
	}
	if it.AgeSeconds != nil {
		meta = append(meta, formatAge(time.Duration(*it.AgeSeconds)*time.Second))
	}

	// split cuts the words to the room the right-hand part leaves of w less the lead.
	split := func(lead int, words, right string) (string, string) {
		room := w - lead
		if right != "" {
			room -= ansi.StringWidth(right) + 1
		}
		if room < 8 { // no room for both: the words matter more
			right, room = "", w-lead
		}
		room = max(0, room)
		words = padTo(ansi.Truncate(words, room, t.Glyphs.Ellipsis), room, "")
		if right != "" {
			right = " " + right
		}
		return words, right
	}
	selected := func(s string) string { return t.Selected.Render(padTo(s, w, t.Glyphs.Ellipsis)) }

	lead := ansi.StringWidth(cur+mark) + 1
	title, age := split(lead, name+" "+clean(it.Title), strings.Join(meta, " "))
	var out []string
	if sel {
		out = append(out, selected(cur+mark+" "+title+age))
	} else {
		out = append(out, padTo(cur+markStyle.Render(mark)+" "+title+t.Muted.Render(age), w, t.Glyphs.Ellipsis))
	}
	if g.Name != groupUpNext {
		changed := ""
		if d := f.diff; d != nil {
			changed = fmt.Sprintf("+%d -%d", d.added, d.removed)
		}
		latest, right := split(lead, f.latest, changed)
		indent := cur + strings.Repeat(" ", lead-ansi.StringWidth(cur))
		if sel {
			out = append(out, selected(indent+latest+right))
		} else {
			if right != "" {
				right = " " + t.Good.Render(fmt.Sprintf("+%d", f.diff.added)) + " " + t.Alarm.Render(fmt.Sprintf("-%d", f.diff.removed))
			}
			out = append(out, padTo(indent+t.Muted.Render(latest)+right, w, t.Glyphs.Ellipsis))
		}
	}
	if sel && m.peek == it.ID {
		for _, l := range m.peekBody(it, w) {
			out = append(out, padTo(l, w, t.Glyphs.Ellipsis))
		}
	}
	return out
}

// peekBody is what a peek shows under an item's row: why it waits, else the end of its output.
func (m Model) peekBody(it view.Item, w int) []string {
	f := m.facts[it.ID]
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
	for i := range text {
		text[i] = "   " + m.theme.Rule.Render(m.theme.Glyphs.Rule) + text[i]
	}
	return text
}

// stateMark is a lane's state as one cell, and its colour.
func (m Model) stateMark(it view.Item) (string, lipgloss.Style) {
	t := m.theme
	pick := func(mark, ascii string) string {
		if t.Glyphs.Name == "plain" {
			return ascii
		}
		return mark
	}
	switch p := it.PR; {
	case it.Status == view.GroupNeedsYou:
		return t.Glyphs.NeedsYou, t.NeedsYou
	case p != nil && len(p.Checks.Failing) > 0:
		return pick(t.Glyphs.Fail, "x"), t.Alarm
	case p != nil && p.Checks.Counted > 0 && p.Checks.Passed == p.Checks.Counted:
		return pick(t.Glyphs.Pass, "+"), t.Good
	}
	return m.workingMark(), t.Title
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
	item, worktree   string
	needsYou, parked bool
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
			j := rowJob{item: it.ID, needsYou: g.Name == view.GroupNeedsYou}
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
	if n := len(f.tail); n > 0 {
		f.latest = f.tail[n-1]
	}
	if j.parked {
		f.latest = "parked at a usage limit"
	}
	if j.needsYou {
		switch _, reason, answer := pendingAsk(entries); {
		case reason != "":
			f.asks = oneLineText(reason)
			f.latest = f.asks
		case answer != "":
			f.latest = "answered: " + oneLineText(answer)
		}
	}
	return f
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
