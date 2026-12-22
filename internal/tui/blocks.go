package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The conversation's blocks (docs/ui-design.md, "Lanes"): a lane's output as it is drawn at the
// detail level. The blocks are grouped into entries once per read, and only the entries on
// screen are ever turned into lines, so the cost of a draw does not grow with the stream.

// detailLevel is how much of a conversation is drawn. v steps through them.
type detailLevel int

const (
	detailNormal detailLevel = iota
	detailVerbose
	detailSummary
	detailLevels
)

func (d detailLevel) String() string {
	return [...]string{"Normal", "Verbose", "Summary"}[d]
}

// The classes of tool call. Any tool not named is drawn as a command.
type callClass int

const (
	classRun callClass = iota
	classRead
	classSearch
	classEdit
)

func toolClass(tool string) callClass {
	switch tool {
	case "Read", "NotebookRead", "WebFetch":
		return classRead
	case "Grep", "Glob", "LS", "WebSearch", "ToolSearch":
		return classSearch
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		return classEdit
	}
	return classRun
}

// How many lines of an answer an opened line shows.
const (
	openNormal  = 20
	openVerbose = outputLines
)

// proseCells is the widest that text is set: a longer line is hard to read.
const proseCells = 72

// entry is one thing drawn: a block, or a run of blocks folded into one line. It covers the
// blocks from..to-1; the first line of them all has from -1, and the end of them all, which is the
// card and what an idle lane waits for (cards.go), has from and to past the last.
type entry struct {
	from, to   int
	fold, card bool
	note       int // one of the lane's notes (note.go), counted from 1; from and to are where
}

// folds says whether a block joins a folded line at the level. What runs now never does, and
// neither does what was refused.
func folds(b LaneBlock, d detailLevel) bool {
	switch {
	case d == detailVerbose || b.Kind != BlockTool || b.hook || b.Status == ToolRunning || b.Status == ToolDenied:
		return false
	case d == detailSummary:
		return toolClass(b.Tool) != classRun || looks(b) || b.Status != ToolError && !testFailed(b)
	}
	return looks(b)
}

// looks says whether a call only read or searched. A command that did is told by its parts.
func looks(b LaneBlock) bool {
	switch toolClass(b.Tool) {
	case classRead, classSearch:
		return true
	case classEdit:
		return false
	}
	c := b.command
	return c != nil && (c.Work == view.WorkRead || readsBoard(*c))
}

// left says whether a block is left out at the level: the turn a claim began and one that ended
// well say nothing the rest does not, and neither does a thought of no length.
func left(b LaneBlock, d detailLevel) bool {
	if d == detailVerbose {
		return false
	}
	switch b.Kind {
	case BlockTurn:
		return b.Text == "claim"
	case BlockCard:
		return endedWell(b)
	case BlockThink:
		return d == detailSummary || b.Ended.Sub(b.Started) < time.Second || b.Started.IsZero()
	}
	return false
}

func group(o LaneOutput, d detailLevel) []entry {
	var out []entry
	if !o.Headless {
		out = append(out, entry{from: -1})
	}
	for i := 0; i < len(o.Blocks); {
		b := o.Blocks[i]
		if left(b, d) {
			i++
			continue
		}
		e := entry{from: i, to: i + 1, fold: folds(b, d)}
		// A thought left out does not end a run of calls, and thoughts in a row are one.
		for j := i + 1; j < len(o.Blocks); j++ {
			n := o.Blocks[j]
			switch {
			case e.fold && folds(n, d), d != detailVerbose && b.Kind == BlockThink && n.Kind == BlockThink:
				e.to = j + 1
				continue
			case n.Kind == BlockThink && left(n, d):
				continue
			}
			break
		}
		i = e.to
		out = append(out, e)
	}
	if len(out) == 0 {
		out = append(out, entry{from: -1})
	}
	return out
}

func newStreamPane(log *LaneLog, it view.Item) streamPane {
	return streamPane{log: log, name: orElse(it.Ref, it.ID), toggled: map[string]bool{}, cache: &lineCache{}}
}

// regroup makes the entries of what was read at the level now chosen.
func (m *Model) regroup() {
	m.pane.entries = nil
	if m.pane.read {
		m.pane.entries = group(m.pane.out, m.level)
		if m.talk.api != nil {
			m.pane.entries = withNotes(m.pane.entries, m.pane.out)
		}
	}
	if m.pane.log != nil {
		if len(m.pane.entries) > 0 && m.pane.entries[0].from >= 0 {
			m.pane.entries = slices.Insert(m.pane.entries, 0, entry{from: -1}) // who claimed it
		}
		n := len(m.pane.out.Blocks)
		m.pane.entries = append(m.pane.entries, entry{from: n, to: n, card: true})
	}
}

// key names an entry that can be opened, "" for one that cannot. It stays the entry's while
// the stream grows.
func (p streamPane) key(e entry) string {
	if e.from < 0 || e.card || e.note > 0 {
		return ""
	}
	b := p.out.Blocks[e.from]
	switch {
	case e.fold:
	case b.Kind != BlockTool:
		return ""
	case b.Status == ToolRunning || len(b.Output) == 0 && b.Status != ToolOK && b.Status != ToolError:
		return ""
	case b.Status == ToolOK && b.created:
	case b.Status == ToolOK && toolClass(b.Tool) == classEdit && len(b.Diff) <= editPreview:
		return "" // all of its diff, if it has one, is already on screen
	}
	if b.id != "" {
		return b.id
	}
	return fmt.Sprintf("#%d", e.from)
}

// showsInside says whether an entry shows what is in it. Verbose opens commands by itself.
func (m Model) showsInside(e entry) bool {
	k := m.pane.key(e)
	if k == "" {
		return false
	}
	own := m.level == detailVerbose && !e.fold && toolClass(m.pane.out.Blocks[e.from].Tool) == classRun
	return own != m.pane.toggled[k]
}

// lineCache holds the lines of entries already drawn, at one width and level. A running line
// is drawn every time, for its clock.
type lineCache struct {
	w     int
	level detailLevel
	lines map[int]cachedLines
}

type cachedLines struct {
	sig   string
	lines []string
}

// entryLines is an entry's lines at w cells, the empty one before it among them.
func (m Model) entryLines(i, w int) []string {
	e := m.pane.entries[i]
	if e.card { // drawn every time: it is short, and changes with the focus
		var out []string
		for _, l := range m.choiceBody(w) {
			out = append(out, l.s)
		}
		return out
	}
	if e.note > 0 {
		return m.noteLines(m.pane.out.Notes[e.note-1], w)
	}
	if e.from < 0 {
		return m.firstLines(w)
	}
	if b := m.pane.out.Blocks[e.from]; b.drawn != nil {
		return b.drawn(w)
	}
	open, gap := m.showsInside(e), m.gap(i)
	sel := m.pane.focus && m.pane.sel != "" && m.pane.sel == m.pane.key(e)
	var statuses []byte
	live := false
	for j := e.from; j < e.to; j++ {
		b := m.pane.out.Blocks[j]
		statuses = append(append(statuses, b.Status...), ',')
		live = live || b.Status == ToolRunning
	}
	sig := fmt.Sprintf("%d %t %t %t %s", e.to, open, gap, sel, statuses)
	c := m.pane.cache
	if c.w != w || c.level != m.level || c.lines == nil {
		c.w, c.level, c.lines = w, m.level, map[int]cachedLines{}
	}
	if got, ok := c.lines[e.from]; ok && got.sig == sig && !live {
		return got.lines
	}
	lines := m.drawEntry(e, w, open, sel)
	if gap {
		lines = append([]string{""}, lines...)
	}
	c.lines[e.from] = cachedLines{sig: sig, lines: lines}
	return lines
}

// gap says whether an empty line stands before an entry: calls stand together, and so do journal
// entries, and everything else has room around it.
func (m Model) gap(i int) bool {
	const alone, call, event = 0, 1, 2
	kind := func(e entry) int {
		if e.from < 0 || e.card || e.note > 0 {
			return alone
		}
		switch b := m.pane.out.Blocks[e.from]; {
		case e.fold, b.Kind == BlockThink:
			return call
		case b.Kind == BlockTool && (b.created || len(b.Diff) == 0):
			return call
		case b.Kind == BlockEvent:
			return event
		}
		return alone
	}
	e := m.pane.entries[i]
	k := kind(e)
	if k == event && strings.HasPrefix(m.pane.out.Blocks[e.from].Text, "\n") {
		return false // it brings its own
	}
	return i == 0 || k == alone || k != kind(m.pane.entries[i-1])
}

// firstLines says who claimed the lane, unless it waits on the operator, who knows; and what
// there is instead of a stream.
func (m Model) firstLines(w int) []string {
	t, bg := m.theme, m.theme.Colours.Background
	o := m.pane.out
	var out []string
	add := func(s seg) {
		for _, l := range wrapText(s.s, w) {
			s.s = l
			out = append(out, t.line(w, bg, []seg{s}, nil))
		}
	}
	if !o.Headless {
		add(t.bold(NoStream))
		return out
	}
	if i := foreman.LastClaim(o.Journal); i >= 0 && m.pane.log != nil && m.viewItem(m.pane.log.item).Status != view.GroupNeedsYou {
		by := "the foreman"
		if foreman.Operator(o.Journal) {
			by = "you"
		}
		add(t.dim("Claimed by " + by + ", " + localTime(o.Journal[i].Time, m.now())))
	}
	if len(o.Blocks) == 0 {
		add(t.second("No output yet."))
	}
	return out
}

// headed draws an entry's first line, on the selected surface when it is selected. Where there are
// no surfaces the cursor's mark stands before it.
func (m Model) headed(w int, sel bool, left, right []seg) string {
	t, on := m.theme, m.theme.Colours.Background
	if sel {
		if on = t.Colours.Selected; on == "" {
			left = append([]seg{t.blue(t.Glyphs.Cursor + " ").strong()}, left...)
		}
	}
	return t.line(w, on, left, right)
}

func (m Model) drawEntry(e entry, w int, open, sel bool) []string {
	t, g, bg := m.theme, m.theme.Glyphs, m.theme.Colours.Background
	var out []string
	add := func(indent string, s string, style func(string) seg) {
		for _, l := range wrapText(s, w-len(indent)) {
			out = append(out, t.line(w, bg, []seg{t.text(indent), style(l)}, nil))
		}
	}
	mark := t.dim(m.openMark(open) + " ")
	b := m.pane.out.Blocks[e.from]
	switch {
	case e.fold:
		what, counts, took := m.foldParts(e)
		out = append(out, m.headed(w, sel, []seg{mark, t.text(what), t.second(counts)}, []seg{t.dim(took)}))
		if open {
			for _, c := range m.pane.out.Blocks[e.from:e.to] {
				if c.Kind == BlockTool {
					out = append(out, m.callLine(c, w, false, []seg{t.text("  ")}, t.text("")))
				}
			}
		}
	case b.Kind == BlockThink:
		took := ""
		if d := m.pane.out.Blocks[e.to-1].Ended.Sub(b.Started); !b.Started.IsZero() && d >= time.Second {
			took = tookText(d.Round(time.Second))
		}
		out = append(out, m.headed(w, sel, []seg{mark, t.text("Thought it through")}, []seg{t.dim(took)}))
	case b.Kind == BlockTool && b.Status == ToolOK && len(b.Diff) > 0 && !b.created:
		return m.editBox(b, w, open, sel)
	case b.Kind == BlockTool:
		out = append(out, m.callLine(b, w, sel, nil, mark))
		switch {
		case b.Status == ToolRunning && m.isVerify(b):
			if took := m.v.VerifyTook; took > 0 && !b.Started.IsZero() && w > 2 {
				bar := t.meter(w-2, float64(m.now().Sub(b.Started))/float64(took), t.Colours.Blue, -1)
				out = append(out, t.line(w, bg, append([]seg{t.text("  ")}, bar...), nil))
			}
		case open && b.created:
			out = append(out, t.diffBody(b, w, true)...)
		case open:
			limit := openNormal
			if m.level == detailVerbose {
				limit = openVerbose
			}
			lines, earlier := b.Output, b.Earlier
			if n := len(lines) - limit; n > 0 {
				lines, earlier = lines[n:], earlier+n
			}
			if earlier > 0 {
				add("  ", fmt.Sprintf("%s %d earlier lines", g.Ellipsis, earlier), t.dim)
			}
			if len(lines) == 0 {
				add("  ", "(no output)", t.dim)
			}
			for _, l := range lines {
				add("  ", l, t.dim)
			}
		}
	case b.Kind == BlockText:
		out = append(out, markdown(t, b.Text, min(w, proseCells))...)
	case b.Kind == BlockTurn:
		add("", wokenText(b.Text), t.dim)
	case b.Kind == BlockCard:
		if !endedWell(b) {
			out = append(out, t.line(w, bg, []seg{t.red(g.Fail + " ").strong(), t.text("The turn ended early")}, nil))
		}
		if m.level == detailVerbose || !endedWell(b) {
			add("", strings.Join(b.Card, ", "), t.dim)
		}
	case b.Kind == BlockEvent && m.pane.log != nil:
		what := b.Text
		if _, after, ok := strings.Cut(what, "Z "); ok {
			what = after
		}
		at := localTime(b.at, m.now()) + "  "
		for i, l := range wrapText(what, w-len(at)) {
			if i > 0 {
				at = strings.Repeat(" ", len(at))
			}
			out = append(out, t.line(w, bg, []seg{t.dim(at), t.second(l)}, nil))
		}
	default: // the UI's own lines in the conductor's conversation, some already drawn (talk.go)
		for _, l := range b.Plain() {
			out = append(out, wrapText(l, w)...)
		}
	}
	return out
}

// openMark is the mark of a line that opens.
func (m Model) openMark(open bool) string {
	if open {
		return m.theme.Glyphs.Expanded
	}
	return m.theme.Glyphs.Collapsed
}

// spot is a line of the conversation: the entry that holds the block, and a line of it.
type spot struct {
	block, note, line int
}

// at is the index of the entry that holds the block.
func (p streamPane) at(block int) int {
	i, found := slices.BinarySearchFunc(p.entries, block, func(e entry, b int) int { return e.from - b })
	if !found {
		i--
	}
	return max(0, i)
}

// headRows is the pane's lines above the conversation.
func (m Model) headRows() int {
	if m.pane.log == nil { // the conductor's, which has a title of its own (talk.go)
		return 1
	}
	return len(m.headLines(m.mainWidth()))
}

// bodyHeight is the lines under them, and above the note's box.
func (m Model) bodyHeight() int {
	box, _ := m.noteRows(m.mainWidth())
	return max(1, m.listHeight()-m.headRows()-len(box))
}

// tail is the entry and line at which the last screenful starts.
func (m Model) tail(w int) (int, int) {
	need := m.bodyHeight()
	for i := len(m.pane.entries) - 1; i >= 0; i-- {
		if need -= len(m.entryLines(i, w)); need <= 0 {
			return i, -need
		}
	}
	return 0, 0
}

// first is the entry and line at the top of the screen.
func (m Model) first(w int) (int, int) {
	ti, tl := m.tail(w)
	if !m.pane.held {
		return ti, tl
	}
	i := m.pane.at(m.pane.top.block)
	// A note starts at the same block as what follows it.
	for i+1 < len(m.pane.entries) && m.pane.entries[i].note != m.pane.top.note && m.pane.entries[i+1].from == m.pane.top.block {
		i++
	}
	l := max(0, min(m.pane.top.line, len(m.entryLines(i, w))-1))
	if i > ti || i == ti && l > tl { // the end is nearer than a screenful
		return ti, tl
	}
	return i, l
}

// streamRow is one line on screen.
type streamRow struct {
	text  string
	key   string // of the entry whose first line this is, when it opens
	entry int
	card  bool   // a line of the card
	pick  string // what a click on such a line presses
}

// visible is the lines on screen at width w.
func (m Model) visible(w int) []streamRow {
	t := m.theme
	h := m.bodyHeight()
	var out []streamRow
	if !m.pane.read {
		out = append(out, streamRow{text: t.line(w, t.Colours.Background, []seg{t.second("Reading" + t.Glyphs.Ellipsis)}, nil)})
	}
	for i, l := m.first(w); i < len(m.pane.entries) && len(out) < h; i, l = i+1, 0 {
		lines := m.entryLines(i, w)
		key := m.pane.key(m.pane.entries[i])
		var card []cardLine
		if m.pane.entries[i].card {
			card = m.choiceBody(w)
		}
		head := 0 // the first line past the blank one names the entry
		if len(lines) > 1 && lines[0] == "" {
			head = 1
		}
		for ; l < len(lines) && len(out) < h; l++ {
			r := streamRow{text: lines[l], entry: i}
			if card != nil {
				r.card, r.pick = card[l].card, card[l].key
			}
			if l == head && key != "" {
				r.key = key
			}
			out = append(out, r)
		}
	}
	return out
}

// hold keeps line l of entry i at the top. At the last screenful the end is followed again.
func (m *Model) hold(i, l int) {
	ti, tl := m.tail(m.mainWidth())
	if i > ti || i == ti && l >= tl {
		m.pane.held = false
		return
	}
	m.pane.held, m.pane.top = true, spot{block: m.pane.entries[i].from, note: m.pane.entries[i].note, line: l}
}

// scrollStream moves d lines up from where the pane is (down when d is negative).
func (m *Model) scrollStream(d int) {
	if !m.pane.read || len(m.pane.entries) == 0 {
		return
	}
	w := m.mainWidth()
	i, l := m.first(w)
	l -= d
	for l < 0 && i > 0 {
		i--
		l += len(m.entryLines(i, w))
	}
	l = max(0, l)
	for i < len(m.pane.entries)-1 && l >= len(m.entryLines(i, w)) {
		l -= len(m.entryLines(i, w))
		i++
	}
	m.hold(i, l)
}

// scrollStart goes to the first line without drawing what lies between.
func (m *Model) scrollStart() {
	if m.pane.read && len(m.pane.entries) > 0 {
		m.hold(0, 0)
	}
}

// moveStream is an arrow key: to the next line that opens on the screen in that direction, else
// one line of scrolling.
func (m *Model) moveStream(d int) {
	rows := m.visible(m.mainWidth())
	at := slices.IndexFunc(rows, func(r streamRow) bool { return r.key != "" && r.key == m.pane.sel })
	if at < 0 {
		m.pane.sel = ""
		at = len(rows)
		if d < 0 {
			at = -1
		}
	}
	for i := at - d; i >= 0 && i < len(rows); i -= d {
		if rows[i].key != "" {
			m.pane.sel = rows[i].key
			return
		}
	}
	m.scrollStream(d)
}

// selected is the key of the selected line while it is on screen, else "".
func (m Model) selected() string {
	if m.pane.sel == "" || !slices.ContainsFunc(m.visible(m.mainWidth()), func(r streamRow) bool { return r.key == m.pane.sel }) {
		return ""
	}
	return m.pane.sel
}

// lastOpenable is the key of the lowest line on screen that opens.
func (m Model) lastOpenable() string {
	rows := m.visible(m.mainWidth())
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].key != "" {
			return rows[i].key
		}
	}
	return ""
}

// toggle opens or closes the line on screen with the key, keeping it where it is and bringing
// as much of what it opens into view as fits.
func (m *Model) toggle(key string) {
	w := m.mainWidth()
	rows := m.visible(w)
	at := slices.IndexFunc(rows, func(r streamRow) bool { return r.key == key })
	if at < 0 || key == "" {
		return
	}
	i := rows[at].entry
	top, line := m.first(w)
	m.pane.sel = key
	m.pane.toggled[key] = !m.pane.toggled[key]
	line = max(0, min(line, len(m.entryLines(top, w))-1))
	m.pane.held, m.pane.top = true, spot{block: m.pane.entries[top].from, note: m.pane.entries[top].note, line: line}
	over := at + len(m.entryLines(i, w)) - m.bodyHeight()
	if m.showsInside(m.pane.entries[i]) && over > 0 {
		m.scrollStream(-min(over, at))
		return
	}
	m.hold(m.first(w))
}

// clickStream takes a click at row y of the screen, under the top line and the pane's head: on
// the card it gives it the focus and picks what is there, and elsewhere takes the focus from
// it, opening or closing the line clicked.
func (m *Model) clickStream(y int) {
	rows := m.visible(m.mainWidth())
	i := y - bodyTop - m.headRows()
	if i >= 0 && i < len(rows) && rows[i].card {
		m.pane.focus, m.choice.focus = true, true
		m.pick(rows[i].pick)
		return
	}
	m.choice.focus = false
	if i >= 0 && i < len(rows) && rows[i].key != "" {
		m.pane.focus = true
		m.toggle(rows[i].key)
	}
}
