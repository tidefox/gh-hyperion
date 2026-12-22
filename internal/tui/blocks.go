package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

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
	case "Read", "NotebookRead", "WebFetch", "LS":
		return classRead
	case "Grep", "Glob", "WebSearch", "ToolSearch":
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

// entry is one thing drawn: a block, or a run of blocks folded into one line. It covers the
// blocks from..to-1; the note above them all has from -1, and the card below them all
// (cards.go) has from and to past the last.
type entry struct {
	from, to   int
	fold, card bool
	note       int // one of the lane's notes (note.go), counted from 1; from and to are where
}

// folds says whether a block joins a folded line at the level. What runs now never does, and
// neither does what was refused.
func folds(b LaneBlock, d detailLevel) bool {
	switch {
	case d == detailVerbose:
		return false
	case b.Kind == BlockThink:
		return true
	case b.Kind != BlockTool || b.Status == ToolRunning || b.Status == ToolDenied:
		return false
	}
	c := toolClass(b.Tool)
	if d == detailSummary {
		return c != classRun || b.Status != ToolError
	}
	return c == classRead || c == classSearch
}

func group(o LaneOutput, d detailLevel) []entry {
	var out []entry
	if !o.Headless || len(o.Blocks) == 0 {
		out = append(out, entry{from: -1})
	}
	for i := 0; i < len(o.Blocks); i++ {
		e := entry{from: i, to: i + 1, fold: folds(o.Blocks[i], d)}
		for e.fold && e.to < len(o.Blocks) && folds(o.Blocks[e.to], d) {
			e.to++
		}
		i = e.to - 1
		out = append(out, e)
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
	if m.pane.log != nil && m.choice.item == m.pane.log.item {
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
		// Thinking alone holds nothing to show.
		if !slices.ContainsFunc(p.out.Blocks[e.from:e.to], func(b LaneBlock) bool { return b.Kind == BlockTool }) {
			return ""
		}
	case b.Kind != BlockTool:
		return ""
	case b.Status == ToolRunning || len(b.Output) == 0 && b.Status != ToolOK && b.Status != ToolError:
		return ""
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

// entryLines is an entry's lines at w cells, without the selection's mark.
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
	if e.from >= 0 && m.pane.out.Blocks[e.from].drawn != nil {
		return m.pane.out.Blocks[e.from].drawn(w)
	}
	open := m.showsInside(e)
	var statuses []byte
	live := e.from < 0
	for j := max(0, e.from); j < e.to; j++ {
		b := m.pane.out.Blocks[j]
		statuses = append(append(statuses, b.Status...), ',')
		live = live || b.Status == ToolRunning
	}
	sig := fmt.Sprintf("%d %t %t %s", e.to, open, m.afterText(e), statuses)
	c := m.pane.cache
	if c.w != w || c.level != m.level || c.lines == nil {
		c.w, c.level, c.lines = w, m.level, map[int]cachedLines{}
	}
	if got, ok := c.lines[e.from]; ok && got.sig == sig && !live {
		return got.lines
	}
	lines := m.drawEntry(e, w, open)
	c.lines[e.from] = cachedLines{sig: sig, lines: lines}
	return lines
}

// afterText says whether the entry follows the model's words, and so takes a blank line if it
// is a call.
func (m Model) afterText(e entry) bool {
	return e.from > 0 && m.pane.out.Blocks[e.from-1].Kind == BlockText
}

func (m Model) drawEntry(e entry, w int, open bool) []string {
	t := m.theme
	var out []string
	add := func(indent int, s string) {
		pad := strings.Repeat(" ", indent)
		for _, l := range strings.Split(ansi.Wrap(s, max(1, w-indent-1), ""), "\n") {
			out = append(out, pad+l)
		}
	}
	if e.from < 0 {
		if !m.pane.out.Headless {
			add(1, t.Warn.Render(NoStream))
		} else {
			add(1, t.Muted.Render("no output yet"))
		}
		return out
	}
	b := m.pane.out.Blocks[e.from]
	if (b.Kind == BlockTool || e.fold) && m.afterText(e) {
		out = append(out, "")
	}
	switch {
	case e.fold:
		out = append(out, m.foldLine(e, w, open))
		if open {
			for _, c := range m.pane.out.Blocks[e.from:e.to] {
				if c.Kind == BlockTool {
					out = append(out, m.toolLine(c, w, "     "))
				}
			}
		}
	case b.Kind == BlockTool:
		out = append(out, m.toolLine(b, w, " "+m.openMark(e, open)+" "))
		switch {
		case b.Status == ToolOK && toolClass(b.Tool) == classEdit:
			out = append(out, editLines(t, b, w, open)...)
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
				add(5, t.Muted.Render(fmt.Sprintf("%s %d earlier lines", t.Glyphs.Ellipsis, earlier)))
			}
			if len(lines) == 0 {
				add(5, t.Muted.Render("(no output)"))
			}
			for _, l := range lines {
				add(5, t.Muted.Render(l))
			}
		}
	case b.Kind == BlockThink:
		out = append(out, m.timed(w, "   "+t.Muted.Render("thought"), span(b.Started, b.Ended)))
	case b.Kind == BlockText:
		out = append(out, "")
		for _, l := range markdown(t, b.Text, w-2) {
			add(1, l)
		}
	case b.Kind == BlockTurn:
		out = append(out, "")
		add(1, t.Muted.Render("turn: "+b.Text))
	case b.Kind == BlockCard:
		add(1, t.Muted.Render(strings.Join(b.Card, ", ")))
	default:
		for _, l := range b.Plain() {
			add(1, l)
		}
	}
	return out
}

// openMark shows that an entry opens, and whether it is open.
func (m Model) openMark(e entry, open bool) string {
	switch {
	case m.pane.key(e) == "":
		return " "
	case open:
		return m.theme.Glyphs.Expanded
	}
	return m.theme.Glyphs.Collapsed
}

// span is how long something took, "" when the times are not both known or it was under a
// second.
func span(from, to time.Time) string {
	if from.IsZero() || to.IsZero() || to.Sub(from) < time.Second {
		return ""
	}
	return formatAge(to.Sub(from))
}

// timed is left, cut to leave room for right at the line's end: what is at the end is never cut.
func (m Model) timed(w int, left, right string) string {
	w = max(1, w-1)
	if right == "" {
		return ansi.Truncate(left, w, m.theme.Glyphs.Ellipsis)
	}
	room := max(0, w-ansi.StringWidth(right)-2)
	left = padTo(ansi.Truncate(left, room, m.theme.Glyphs.Ellipsis), room, "")
	return ansi.Truncate(left+"  "+m.theme.Muted.Render(right), w, "")
}

// toolLine is one call on one line: its result, what it was, what it said, and its time. A
// call still running is the live line, with the time so far. The stream gives no total for
// anything, so no line has a bar.
func (m Model) toolLine(b LaneBlock, w int, lead string) string {
	t := m.theme
	var result, word string
	switch b.Status {
	case ToolOK:
		result = t.Good.Render(t.Glyphs.Pass)
	case ToolError:
		result, word = t.Alarm.Render(t.Glyphs.Fail), "failed"
	case ToolDenied:
		result, word = t.Alarm.Render(t.Glyphs.Fail), "refused"
	case ToolRunning:
		result = t.Title.Render(t.Glyphs.Pending)
		if t.Glyphs.Pending != "running" { // else the plain mark is the word
			word = "running"
		}
	default:
		result, word = t.Muted.Render("-"), "no result"
	}
	class := toolClass(b.Tool)
	what := b.Text
	switch class {
	case classEdit:
		what = "edit " + shortPath(b.Text)
		if b.Added > 0 {
			what += " " + t.Good.Render(fmt.Sprintf("+%d", b.Added))
		}
		if b.Removed > 0 {
			what += " " + t.Alarm.Render(fmt.Sprintf("-%d", b.Removed))
		}
	case classRead:
		what = "read " + shortPath(b.Text)
	case classSearch:
		what = "search " + b.Text
	default:
		if b.Tool != "Bash" {
			what = b.Tool + " " + b.Text
		}
	}
	took := span(b.Started, b.Ended)
	if b.Status == ToolRunning && !b.Started.IsZero() {
		took = formatAge(m.now().Sub(b.Started))
	}
	said := word
	if class == classRun || b.Status == ToolError {
		if s := lastLine(b.Output); s != "" {
			said = strings.TrimSpace(word + "  " + s)
		}
	}
	if said != "" {
		// A long command leaves the answer up to a third of the line.
		room := max(0, w-ansi.StringWidth(lead+result+" "+took)-5)
		what = ansi.Truncate(what, max(room*2/3, room-ansi.StringWidth(said)), t.Glyphs.Ellipsis)
		what += "  " + t.Muted.Render(said)
	}
	return m.timed(w, lead+result+" "+what, took)
}

// shortPath is a path's last two parts.
func shortPath(p string) string {
	parts := strings.Split(p, "/")
	return strings.Join(parts[max(0, len(parts)-2):], "/")
}

func lastLine(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(lines[i]); s != "" {
			return s
		}
	}
	return ""
}

// foldLine is a run of calls as their counts and the time from the first to the last.
func (m Model) foldLine(e entry, w int, open bool) string {
	var n [classEdit + 1]int
	thought, failed := false, 0
	var from, to time.Time
	for _, b := range m.pane.out.Blocks[e.from:e.to] {
		if from.IsZero() {
			from = b.Started
		}
		if !b.Ended.IsZero() {
			to = b.Ended
		}
		if b.Kind == BlockThink {
			thought = true
			continue
		}
		n[toolClass(b.Tool)]++
		if b.Status == ToolError {
			failed++
		}
	}
	var parts []string
	if thought {
		parts = append(parts, "thought")
	}
	count := func(k int, one, many string) {
		if k == 1 {
			parts = append(parts, one)
		} else if k > 1 {
			parts = append(parts, fmt.Sprintf(many, k))
		}
	}
	count(n[classRead], "read 1 file", "read %d files")
	count(n[classSearch], "searched once", "searched %d times")
	count(n[classEdit], "1 edit", "%d edits")
	count(n[classRun], "1 command", "%d commands")
	count(failed, "1 failed", "%d failed")
	return m.timed(w, " "+m.openMark(e, open)+" "+m.theme.Muted.Render(strings.Join(parts, ", ")), span(from, to))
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

// headRows is the pane's lines above the conversation: its title, and the path when known.
func (m Model) headRows() int {
	if m.pathLine(m.mainWidth()) == "" {
		return 1
	}
	return 2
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
		out = append(out, streamRow{text: " " + t.Muted.Render("reading"+t.Glyphs.Ellipsis)})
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
			if card != nil && l > 0 {
				r.card, r.pick = true, card[l].key
			}
			if l == head && key != "" {
				r.key = key
				if m.pane.focus && key == m.pane.sel {
					r.text = t.Title.Render(t.Glyphs.Cursor) + ansi.TruncateLeft(r.text, 1, "")
				}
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
