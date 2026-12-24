package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	tea "charm.land/bubbletea/v2"
	"github.com/yuin/goldmark/text"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The top of the panel beside the map (docs/ui-design.md, "Map"): what the selected item asks or
// waits for, and what its lane says it did, so that the operator can often decide on it without
// opening it. It offers nothing to press: enter opens the card.

const (
	summaryBytes = 12000 // the most read of a lane's summary, as much as a pull request takes
	summaryRows  = 12    // the least lines of a folded one, the count of the rest among them
)

// summaryState is the lane's own summary of one item, as last read.
type summaryState struct {
	item    string // whose it is
	text    string
	cut     bool // the file goes on
	reading bool
	stale   bool // the clock has ticked since the read began
}

type summaryMsg struct {
	item, text string
	cut        bool
}

// mapPanel says whether the panel is the map's: the lane list's, the board's and a conversation's
// show no question and no summary.
func (m Model) mapPanel() bool { return m.onMap() && !m.entered() }

// pollSummary reads the selected item's summary aside, when the panel that shows it is on screen
// and what is held is of another item or old. One read runs at a time.
func (m *Model) pollSummary() tea.Cmd {
	if m.summary.reading || !m.mapPanel() || !m.SidebarVisible() {
		return nil
	}
	it, ok := m.Selected()
	if !ok || m.summary.item == it.ID && !m.summary.stale {
		return nil
	}
	i := slices.IndexFunc(m.v.Lanes, func(l view.Lane) bool { return l.Item == it.ID && l.Worktree != "" })
	if i < 0 {
		m.summary = summaryState{item: it.ID}
		return nil
	}
	m.summary.reading, m.summary.stale = true, false
	item, worktree := it.ID, m.v.Lanes[i].Worktree
	return func() tea.Msg {
		s, cut := readLaneSummary(worktree)
		return summaryMsg{item: item, text: s, cut: cut}
	}
}

func (m *Model) takeSummary(msg summaryMsg) {
	m.summary.item, m.summary.text, m.summary.cut, m.summary.reading = msg.item, msg.text, msg.cut, false
}

// readLaneSummary is the start of the summary the lane of worktree wrote, or "" when there is
// none to read. The lane controls its worktree, so nothing that is a link or is not a regular
// file is read, nothing outside the worktree is reached, and opening never waits for a writer.
func readLaneSummary(worktree string) (s string, cut bool) {
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return "", false
	}
	defer root.Close()
	if st, err := root.Lstat(lanerec.Dir); err != nil || !st.IsDir() {
		return "", false
	}
	name := filepath.Join(lanerec.Dir, lanerec.FilePRSummary)
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() {
		return "", false
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !os.SameFile(before, st) { // it was swapped under us
		return "", false
	}
	b := make([]byte, summaryBytes+1)
	n, err := io.ReadFull(f, b)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", false
	}
	s = string(b[:min(n, summaryBytes)])
	if cut = n > summaryBytes; cut {
		if i := strings.LastIndexByte(s, '\n'); i > 0 {
			s = s[:i]
		}
	}
	return strings.ToValidUTF8(s, ""), cut
}

var (
	htmlComment = regexp.MustCompile(`(?s)<!--(.*?)(?:-->|$)`)
	// htmlTag is a tag of an element HTML has, or a declaration. A word in angle brackets that is
	// none, as in List<T> or <item>, is not one: a question would lose its meaning with it.
	htmlTag = regexp.MustCompile(`(?i)<[!?][^<>]*>|</?(?:a|abbr|acronym|address|article|aside|audio|b|base|bdi|bdo|big|` +
		`blockquote|body|br|button|canvas|caption|center|cite|code|col|colgroup|data|datalist|dd|del|details|dfn|dialog|div|` +
		`dl|dt|em|embed|fieldset|figcaption|figure|font|footer|form|h[1-6]|head|header|hr|html|i|iframe|img|input|ins|kbd|` +
		`label|legend|li|link|main|map|mark|marquee|math|menu|meta|meter|nav|noscript|object|ol|optgroup|option|output|p|` +
		`param|picture|pre|progress|q|rp|rt|ruby|s|samp|script|section|select|slot|small|source|span|strike|strong|style|` +
		`sub|summary|sup|svg|table|tbody|td|template|textarea|tfoot|th|thead|time|title|tr|track|tt|u|ul|var|video|wbr)` +
		`(?:[\s/][^<>]*)?>`)
)

// withoutHTML is s without its HTML markup. What stands between tags, or in a comment, stays:
// nothing a lane wrote is hidden from the operator.
func withoutHTML(s string) string {
	return htmlTag.ReplaceAllString(htmlComment.ReplaceAllString(s, "$1"), "")
}

// ask is what an item waits for, as the top of the map's panel: the whole question with its
// lettered choices, or why it waits. An item with neither draws nothing.
func (p *factPanel) ask(it view.Item) {
	t := p.m.theme
	if it.Status != view.GroupNeedsYou || it.Waits == "" {
		return
	}
	kind, reason, ok := strings.Cut(it.Waits, ": ")
	if !ok {
		kind, reason = "", it.Waits
	}
	reason = clean(withoutHTML(reason))
	var choices []choice
	title, more := orElse(waitTitles[kind], "Needs you: "+strings.ReplaceAll(clean(kind), "_", " ")), reason
	if kind == foreman.KindRuling {
		var q string
		q, choices = parseChoices(reason)
		title, more = splitQuestion(q)
		title = orElse(title, "The lane asks for your ruling")
	}
	// say is s after mark, wrapped under it.
	say := func(mark seg, s string, style func(string) seg) {
		for i, l := range wrapped("", s, p.w-mark.width()) {
			if i > 0 {
				mark = t.text(strings.Repeat(" ", mark.width()))
			}
			p.line([]seg{mark, style(l)}, nil)
		}
	}
	p.line(nil, nil)
	say(t.orange(t.Glyphs.NeedsYou+" ").strong(), title, func(s string) seg { return t.orange(s).strong() })
	if more != "" {
		say(t.text(""), more, t.text)
	}
	if len(choices) > 0 {
		p.line(nil, nil)
	}
	for i, c := range choices {
		name, means := c.words()
		letter := t.second(string(rune('a'+i)) + ") ")
		say(letter, name, t.bold)
		if means != "" {
			say(t.text(strings.Repeat(" ", letter.width())), means, t.second)
		}
	}
}

// panelSteps is how many of a lane's latest steps the panel lists.
const panelSteps = 5

// steps lists the lane's latest steps, each with its mark and how long it took.
func (p *factPanel) steps(it view.Item) {
	m, t := p.m, p.m.theme
	all := m.stepsOf(it)
	if len(all) == 0 {
		return
	}
	p.section(t.text("Latest steps"), "")
	for _, s := range all[max(0, len(all)-panelSteps):] {
		took := t.dim(m.stepTime(s))
		left := []seg{t.stepMarkOf(s).strong(), t.text(" " + s.title)}
		p.line(t.cutSegs(left, max(1, p.w-took.width()-1)), []seg{took})
	}
}

// summary is the lane's own account of its change, drawn as a conversation draws what a model
// writes but for its HTML, whole: document folds it.
func (p *factPanel) summary(it view.Item) {
	m, t := p.m, p.m.theme
	if m.summary.item != it.ID || m.summary.text == "" {
		return
	}
	src := []byte(cleanOutput(m.summary.text))
	d := mdDrawer{t: t, src: src, noHTML: true}
	lines := d.blocks(mdParser.Parse(text.NewReader(src)), p.w, seg{fg: t.Colours.Text})
	if len(lines) == 0 {
		return
	}
	p.section(t.text("Summary"), "")
	p.sumFrom = len(p.out)
	for _, l := range lines {
		p.line(l, nil)
	}
	p.sumTo = len(p.out)
	if m.summary.cut {
		p.line([]seg{t.dim(t.Glyphs.Ellipsis + " the file is cut here")}, nil)
	}
}

// panelScroll is how far the panel beside the map is scrolled, and for which item: another one
// starts at the top.
type panelScroll struct {
	item string
	at   int
}

func (m *Model) syncScroll() {
	if it, _ := m.Selected(); it.ID != m.scroll.item {
		m.scroll = panelScroll{item: it.ID}
	}
}

// panelDoc is the panel's lines at rest and scrolled. At rest a long summary is folded to the
// lines the rest of the panel leaves it, at least summaryRows, so that the numbers are in; full
// has it whole. unseen is the first line of full that the fold leaves out, 0 with no fold.
type panelDoc struct {
	rest, full []string
	unseen     int
}

func (m Model) panelDoc(w int) panelDoc {
	p := &factPanel{m: m, w: w}
	p.facts()
	d := panelDoc{rest: p.out, full: p.out}
	if !m.mapPanel() || p.sumTo == 0 {
		return d
	}
	h, n, end := m.listHeight(), p.sumTo-p.sumFrom, p.sumTo
	if m.summary.cut {
		end++ // the line that says so goes with the summary
	}
	others := len(p.out) - (end - p.sumFrom)
	// One line is for the count, which room takes in, and one for the panel's last.
	room := max(summaryRows, h-others-1)
	if len(p.out) <= h || end-p.sumFrom <= room {
		return d
	}
	left := fmt.Sprintf("%s %s", m.theme.Glyphs.Ellipsis, plural(n-(room-1), "more line", "more lines"))
	if m.summary.cut {
		left += ", file cut"
	}
	d.unseen = p.sumFrom + room - 1
	count := &factPanel{m: m, w: w}
	count.line([]seg{m.theme.dim(left)}, nil)
	d.rest = slices.Concat(p.out[:d.unseen], count.out, p.out[end:])
	return d
}

// scrolled is how far d is scrolled: never past the last screen of it.
func (m Model) scrolled(d panelDoc) int {
	if it, _ := m.Selected(); it.ID != m.scroll.item {
		return 0
	}
	return max(0, min(m.scroll.at, len(d.full)-m.listHeight()))
}

// panelLines is the map's panel as it is on screen, its last line saying when there is more
// under it.
func (m Model) panelLines(w int) []string {
	d, h := m.panelDoc(w), m.listHeight()
	at := m.scrolled(d)
	lines, folded := d.rest, d.unseen > 0
	if at > 0 {
		lines, folded = d.full[at:], false
	}
	if len(lines) <= h && !folded {
		return lines
	}
	more := &factPanel{m: m, w: w}
	more.line([]seg{m.theme.dim(m.theme.Glyphs.Expanded + " more below")}, nil)
	return append(slices.Clip(lines[:min(len(lines), h-1)]), more.out...)
}

// scrollPanel moves the panel beside the map by n lines.
func (m *Model) scrollPanel(n int) {
	if !m.mapPanel() || !m.SidebarVisible() {
		return
	}
	i := slices.IndexFunc(m.columns(), func(c column) bool { _, ok := c.p.(telemetryView); return ok })
	if i < 0 {
		return
	}
	d := m.panelDoc(m.columns()[i].inner())
	at := m.scrolled(d)
	to := at + n
	// From the fold, not past the first line it leaves out.
	if at == 0 && d.unseen > 0 {
		to = min(to, d.unseen)
	}
	m.syncScroll()
	m.scroll.at = max(0, min(to, len(d.full)-m.listHeight()))
}
