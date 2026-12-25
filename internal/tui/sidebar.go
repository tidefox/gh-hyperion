package tui

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The telemetry column draws the facts of whatever is selected and holds no controls. On a wide
// terminal it is on screen unless the operator hides it with `t`; on a narrower one `t` swaps it
// in.
//
// A pull request and an issue are drawn as OSC 8 hyperlinks, so a terminal that supports them
// opens the page in the browser on a click (with the terminal's modifier key, since the UI
// reports the mouse itself).

// SidebarVisible says whether the telemetry is on screen: in its own column on a wide terminal
// unless the operator hid it, else swapped in by `t`.
func (m Model) SidebarVisible() bool { return m.teleBeside() || m.swapped() }

// toggleSidebar is `t`: it hides or shows the column, or swaps the telemetry in and out.
func (m *Model) toggleSidebar() {
	switch {
	case m.w >= threeFrom && m.board && !m.reading():
		m.bd.side = !m.bd.side
	case m.w >= threeFrom:
		m.sideOff = !m.sideOff
	default:
		m.detail = !m.detail
	}
	m.reveal()
}

// showTelemetry puts the telemetry on screen.
func (m *Model) showTelemetry() {
	switch {
	case m.w >= threeFrom && m.board && !m.reading():
		m.bd.side = true
	case m.w >= threeFrom:
		m.sideOff = false
	default:
		m.detail = true
	}
}

type telemetryView struct{}

func (telemetryView) lines(m Model, w int) []string {
	if m.mapPanel() {
		return m.panelLines(w)
	}
	return m.sidebar(w)
}
func (telemetryView) own(Model) []binding                { return nil }
func (telemetryView) does(Model, action) string          { return "" }
func (telemetryView) run(*Model, action, string) tea.Cmd { return nil }

// mouse scrolls the map's panel with the wheel; the others do not scroll.
func (telemetryView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	switch msg.Mouse().Button {
	case tea.MouseWheelUp:
		m.scrollPanel(-1)
	case tea.MouseWheelDown:
		m.scrollPanel(1)
	}
	return nil
}

// link draws text as an OSC 8 hyperlink to target; with no target it is the text alone.
func link(text, target string) string {
	if target == "" {
		return text
	}
	return ansi.SetHyperlink(target) + text + ansi.ResetHyperlink()
}

// issueURL is the page of an item's issue, from its reference (owner/name#N). The host is the
// pull request's when the item has one, else github.com; an item with no issue (a draft) has
// no page.
func issueURL(it view.Item) string {
	i := strings.LastIndex(it.Ref, "#")
	if it.Kind == "draft" || i <= 0 {
		return ""
	}
	repo, num := it.Ref[:i], it.Ref[i+1:]
	if _, err := strconv.Atoi(num); err != nil || strings.Count(repo, "/") != 1 {
		return ""
	}
	host := "https://github.com"
	if it.PR != nil {
		if u, err := url.Parse(it.PR.URL); err == nil && u.Scheme != "" && u.Host != "" {
			host = u.Scheme + "://" + u.Host
		}
	}
	return host + "/" + repo + "/issues/" + num
}

// clean makes text from an item's body or the journal safe to draw on one line: no escape
// sequences, no control characters and none that are unseen.
func clean(s string) string {
	return strings.Join(strings.FieldsFunc(withoutUnseen(ansi.Strip(s)), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}

// wrapped is text as lines of at most w cells, the first after mark and the rest indented
// under it.
func wrapped(mark, s string, w int) []string {
	indent := strings.Repeat(" ", cells.StringWidth(mark))
	lines := strings.Split(cells.Wrap(clean(s), max(1, w-len(indent)), ""), "\n")
	for i := range lines {
		if i == 0 {
			lines[i] = mark + lines[i]
		} else {
			lines[i] = indent + lines[i]
		}
	}
	return lines
}

// formatTokens is a token count in a few characters.
func formatTokens(n int) string {
	short := func(v float64, unit string) string {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + unit
	}
	switch {
	case n < 1000:
		return strconv.Itoa(n)
	case n < 99_950:
		return short(float64(n)/1000, "k")
	case n < 1_000_000:
		return fmt.Sprintf("%dk", n/1000)
	}
	return short(float64(n)/1_000_000, "M")
}

// clock is how long a lane has run, to the second while that says something.
func clock(d time.Duration) string {
	d = max(d, 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm %02ds", int(d/time.Minute), int(d/time.Second)%60)
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh %02dm", int(d/time.Hour), int(d/time.Minute)%60)
	}
	return formatAge(d)
}

var claudeModel = regexp.MustCompile(`^claude-([a-z]+)-(\d{1,2})(?:-(\d{1,2}))?(?:-\d{8})?(?:\[1m\])?$`)

// shortModel is a model's name as said, "Sonnet 5.6"; an id it does not know is as it is.
func shortModel(id string) string {
	m := claudeModel.FindStringSubmatch(id)
	if m == nil {
		return id
	}
	name := strings.ToUpper(m[1][:1]) + m[1][1:] + " " + m[2]
	if m[3] != "" {
		name += "." + m[3]
	}
	return name
}

// The side panel's sections are built line by line: a title with what sums it up at the other
// end, then the facts under it, a name and its value. A section with nothing known is not
// drawn.
type factPanel struct {
	m   Model
	w   int
	out []string

	sumFrom, sumTo int // the lines of the summary's text in out, 0 with none
}

func (p *factPanel) line(left, right []seg) {
	p.out = append(p.out, p.m.theme.line(p.w, p.m.theme.Colours.Panel, left, right))
}

// section starts one, under a ruled line. The first has an empty one, as it is under the panel's edge.
func (p *factPanel) section(title seg, right string, extra ...seg) {
	var end []seg
	if right != "" {
		end = []seg{p.m.theme.dim(right)}
	}
	p.sectionOf(title, end, extra...)
}

// sectionOf is section with what sums it up in colours of its own.
func (p *factPanel) sectionOf(title seg, right []seg, extra ...seg) {
	t := p.m.theme
	if len(p.out) == 0 {
		p.line(nil, nil)
	} else {
		p.line([]seg{t.border(strings.Repeat(t.Glyphs.Line, p.w))}, nil)
	}
	title.fg, title.bold = t.head("").fg, true
	p.line(append([]seg{title}, extra...), right)
}

// field is a name and its value at the other end. A value with no room beside the name has the
// lines under it.
func (p *factPanel) field(name string, value seg, extra ...seg) {
	t := p.m.theme
	left := append([]seg{t.second(name)}, extra...)
	if segsWidth(left)+1+value.width() <= p.w {
		p.line(left, []seg{value})
		return
	}
	p.line(left, nil)
	for _, l := range wrapped("  ", value.s, p.w) {
		v := value
		v.s = l
		p.line([]seg{v}, nil)
	}
}

// list is texts, one under the other, each wrapped under its mark.
func (p *factPanel) list(mark seg, text func(string) seg, items ...string) {
	for _, s := range items {
		for i, l := range wrapped("", s, p.w-mark.width()) {
			lead := mark
			if i > 0 {
				lead = p.m.theme.text(strings.Repeat(" ", mark.width()))
			}
			p.line([]seg{lead, text(l)}, nil)
		}
	}
}

// old is the age of a figure read at at, when that is old enough to say (ADR 0027, rule 2).
func (p *factPanel) old(at time.Time) []seg {
	age := p.m.now().Sub(at)
	if at.IsZero() || age <= view.DefaultStaleAfter {
		return nil
	}
	return []seg{p.m.theme.bold("  " + formatAge(age) + " old")}
}

// sidebar draws the context of the selection at width w: no controls, only facts. What is read
// first comes first and the rest last, so a short terminal cuts those; the map's panel scrolls.
func (m Model) sidebar(w int) []string { return m.panelDoc(w).rest }

// facts draws the whole of it.
func (p *factPanel) facts() {
	m := p.m
	if it, ok := m.Selected(); ok {
		p.item(it)
	} else if g, ok := m.SelectedGroup(); ok {
		p.section(m.theme.text(g.Name), strconv.Itoa(len(g.Items)))
		if q := m.v.Quota; len(q.Pools) > 0 {
			p.section(m.theme.text("Quota"), "")
			for _, pool := range q.Pools {
				p.list(m.theme.text(""), m.theme.second, pool.Line)
			}
		}
	}
}

func (p *factPanel) item(it view.Item) {
	m, t := p.m, p.m.theme
	var ln *view.Lane
	for i := range m.v.Lanes {
		if m.v.Lanes[i].Item == it.ID {
			ln = &m.v.Lanes[i]
		}
	}
	var run view.Telemetry
	if it.Telemetry != nil {
		run = *it.Telemetry
	}
	claimed := !run.Claimed.IsZero()

	title, slot := t.text("This lane"), it.Lane
	if slot == "" && ln != nil {
		slot = ln.Slot
	}
	right := "lane " + clean(slot)
	if slot == "" {
		title, right = t.text("This item"), ""
		if it.Ref != "" {
			right = shortRef(it)
		}
	}
	title.url = issueURL(it)
	// Where neither the list nor the conversation is beside it, say whose facts these are.
	if !m.sideBySide() {
		p.line(nil, nil)
		for _, l := range wrapped("", it.Title, p.w) {
			p.line([]seg{t.bold(l)}, nil)
		}
		if it.Ref != "" {
			ref := t.second(clean(it.Ref)).strong()
			ref.url = title.url
			p.line([]seg{ref}, nil)
		}
	}
	if m.mapPanel() {
		if c := it.Contract; c != nil && c.Goal != "" {
			for _, l := range wrapped("", c.Goal, p.w) {
				p.line([]seg{t.second(l)}, nil)
			}
		}
		p.ask(it)
		p.summary(it)
		p.steps(it)
	}
	p.section(title, right)

	if slot == "" {
		if it.Priority != "" {
			p.field("Priority", t.text(clean(it.Priority)))
		}
		if it.Size != "" {
			p.field("Size", t.text(clean(it.Size)))
		}
		if it.Held != "" {
			p.field("Held back", t.text(clean(it.Held)))
		}
		if len(it.WaitsOn) > 0 {
			p.field("Waits on", t.text(clean(strings.Join(it.WaitsOn, ", "))))
		}
	}
	who := m.crewOf(it)
	for _, f := range [][2]string{{"Harness", who.harness}, {"Model", who.model}, {"Effort", who.effort}} {
		if f[1] != "" {
			p.field(f[0], t.text(f[1]))
		}
	}
	if run.CostUSD > 0 {
		p.field("Cost", t.text(fmt.Sprintf("$%.2f", run.CostUSD)), p.old(run.MeasuredAt)...)
	}
	if claimed {
		end := m.now()
		if !run.Closed.IsZero() {
			end = run.Closed
		}
		p.field("Time", t.text(clock(end.Sub(run.Claimed))))
	}
	if u := run.Tokens; u != nil {
		p.field("Tokens out", t.text(formatTokens(int(u.Output))), p.old(run.MeasuredAt)...)
	}
	if run.Measured > 0 && run.Measured < run.Turns {
		p.line([]seg{t.dim(fmt.Sprintf("  from %d of %d turns", run.Measured, run.Turns))}, nil)
	}
	if run.Context > 0 {
		v := formatTokens(run.Context)
		if run.Window > 0 {
			v += " of " + formatTokens(run.Window)
		}
		full := float64(run.Context) / float64(max(1, run.Window))
		if run.Window == 0 {
			full = 0
		}
		p.field("Context", t.levelText(full, v), p.old(run.ContextAt)...)
		// The meter is for a context that is filling: a waiting or closed lane's is not.
		if run.Window > 0 && run.Closed.IsZero() && it.Status != view.GroupNeedsYou {
			p.line(t.meter(p.w, full, t.level(full), -1), nil)
		}
	}

	p.activity(run)
	p.doneWhen(it)
	p.files(run)

	var setup []func()
	set := func(name string, value seg) { setup = append(setup, func() { p.field(name, value) }) }
	if run.Refused != nil {
		v := t.text(strconv.Itoa(*run.Refused))
		if *run.Refused > 0 {
			v = t.red(v.s)
		}
		set("Refused commands", v)
	}
	if claimed {
		set("Wakes", t.text(strconv.Itoa(run.Wakes)))
	}
	if len(setup) > 0 {
		p.section(t.text("Setup"), "")
		for _, f := range setup {
			f()
		}
	}

	p.pullRequest(it)
	if len(it.Proof) > 0 {
		p.section(t.text("Proof"), "")
		for _, s := range it.Proof {
			p.list(t.dim("- "), t.second, strings.TrimPrefix(s, "hyperion: proof: "))
		}
	}
	if c := it.Contract; c != nil && len(c.Paths) > 0 {
		p.section(t.text("Paths"), "")
		p.list(t.dim("- "), t.second, c.Paths...)
	}
	p.more(it, ln, run)
}

const maxFiles = 8

// activity is the lane's tool calls from the first to now, each cell in the colour of the kind of
// work most of its calls did, and under them the kinds there are.
func (p *factPanel) activity(run view.Telemetry) {
	m, t := p.m, p.m.theme
	n := len(run.Calls)
	if n == 0 {
		return
	}
	first, now := run.Calls[0], m.now()
	if !run.Closed.IsZero() {
		now = run.Closed
	}
	span := max(now.Sub(first), run.Calls[n-1].Sub(first), time.Second)
	last := "last " + strconv.Itoa(max(1, int(span/time.Minute))) + " min"
	switch {
	case span >= 48*time.Hour:
		last = "last " + strconv.Itoa(int(span/(24*time.Hour))) + " days"
	case span >= 2*time.Hour:
		last = "last " + strconv.Itoa(int(span/time.Hour)) + " h"
	}
	p.section(t.text("Activity"), last, p.old(run.Calls[n-1])...)

	// A stamp is no finer than a millisecond: a call that near a cell's edge is in the later one.
	in := func(at time.Time, parts int) int {
		return max(0, min(parts-1, int(float64(at.Sub(first)+time.Millisecond)/float64(span)*float64(parts))))
	}
	counts, did := make([]int, p.w), make([]map[string]int, p.w)
	for i, c := range run.Calls {
		k := in(c, p.w)
		counts[k]++
		if len(run.Work) == n {
			if did[k] == nil {
				did[k] = map[string]int{}
			}
			did[k][run.Work[i]]++
		}
	}
	kinds := make([]string, p.w)
	for i, work := range did {
		for _, k := range workKinds {
			if work[k] > work[kinds[i]] {
				kinds[i] = k
			}
		}
	}
	p.line(t.activity(counts, kinds), nil)
	if legend := t.workLegend(run.Work, p.w); len(run.Work) == n && legend != nil {
		p.line(legend, nil)
	}
}

// workKinds are the kinds of work a call does, in the order the legend has them.
var workKinds = []string{view.WorkRead, view.WorkEdit, view.WorkTest, view.WorkRun}

// workShort names them where the legend has no room for the whole names.
var workShort = map[string]string{view.WorkRead: "read", view.WorkEdit: "edit", view.WorkTest: "test", view.WorkRun: "run"}

// work is a text in the colour of a kind of work: an edit has Hyperion's blue, a test that of a
// local check, and reading and other commands no hue of their own.
func (t Theme) work(kind, s string) seg {
	switch kind {
	case view.WorkRead:
		return t.dim(s)
	case view.WorkTest:
		return t.local(s)
	case view.WorkRun:
		return t.second(s)
	}
	return t.blue(s)
}

// workLegend names the kinds among work that have a cell in the strip or could have had one, each
// after a sample of its colour.
func (t Theme) workLegend(work []string, w int) []seg {
	sample := "\u25a0 " // ■
	if t.Glyphs.Name == "plain" || t.Colours.Blue == "" {
		sample = ""
	}
	draw := func(short bool) (out []seg) {
		for _, k := range workKinds {
			if !slices.Contains(work, k) {
				continue
			}
			if len(out) > 0 {
				out = append(out, t.text("   "))
			}
			if sample != "" {
				out = append(out, t.work(k, sample))
			}
			if short {
				k = workShort[k]
			}
			out = append(out, t.second(k))
		}
		return out
	}
	out := draw(false)
	if segsWidth(out) > w {
		out = draw(true)
	}
	return t.cutSegs(out, w)
}

// activity is a strip of one cell per count, each as high as its share of the busiest, rounded
// up so that a cell with one call never looks like one with none. A cell with none is a
// baseline in the border's colour, or blank where there is no colour. kinds is the kind of work of
// each cell, where it is known.
func (t Theme) activity(counts []int, kinds []string) []seg {
	levels, zero := []rune("\u2581\u2582\u2583\u2584\u2585\u2586\u2587\u2588"), "\u2581"
	if t.Glyphs.Name == "plain" {
		levels, zero = []rune(".:-=+*#"), "_"
	} else if t.Colours.Border == "" {
		zero = " "
	}
	busiest := max(1, slices.Max(counts))
	var out []seg
	for i, n := range counts {
		s := t.border(zero)
		if n > 0 {
			kind := ""
			if i < len(kinds) {
				kind = kinds[i]
			}
			s = t.work(kind, string(levels[(n*len(levels)-1)/busiest]))
		}
		if last := len(out) - 1; last >= 0 && out[last].fg == s.fg {
			out[last].s += s.s
		} else {
			out = append(out, s)
		}
	}
	return out
}

// doneWhen is what must hold for the item to be done, each with whether it does.
func (p *factPanel) doneWhen(it view.Item) {
	t := p.m.theme
	if len(it.Checks) == 0 {
		return
	}
	pick := func(mark, ascii string) string {
		if t.Glyphs.Name == "plain" {
			return ascii
		}
		return mark
	}
	met := 0
	for _, c := range it.Checks {
		if c.State == view.CheckMet {
			met++
		}
	}
	sum := t.dim(fmt.Sprintf("%d of %d", met, len(it.Checks)))
	if met == len(it.Checks) {
		sum = t.green(sum.s)
	}
	p.sectionOf(t.text("Done when"), []seg{sum})
	for _, c := range it.Checks {
		mark, text := t.dim(t.Glyphs.Open+" "), t.second
		switch c.State {
		case view.CheckMet:
			mark, text = t.green(pick(t.Glyphs.Pass, "+")+" "), t.green
		case view.CheckNow:
			at := p.m.checkedAt(it)
			mark, text = t.ran(at, p.m.workingMark()+" "), func(s string) seg { return t.ran(at, s).strong() }
		}
		p.list(mark, text, c.Text)
	}
}

// files is the most changed files of a headless lane, with the lines added and removed; a
// pane lane's stream says nothing of them.
func (p *factPanel) files(run view.Telemetry) {
	t := p.m.theme
	if len(run.Files) == 0 && run.Turns == 0 && run.Refused == nil {
		return
	}
	added, removed := 0, 0
	for _, f := range run.Files {
		added, removed = added+f.Added, removed+f.Removed
	}
	sum := []seg{t.dim("none yet")}
	if len(run.Files) > 0 {
		sum = t.changed(added, removed)
	}
	p.sectionOf(t.text("Files"), sum)
	for _, f := range run.Files[:min(len(run.Files), maxFiles)] {
		counts := t.changed(f.Added, f.Removed)
		p.line(t.pathSegs(t.cutPath(clean(f.Path), max(1, p.w-segsWidth(counts)-2))), counts)
	}
	if more := len(run.Files) - maxFiles; more > 0 {
		p.line([]seg{t.dim(fmt.Sprintf("%d more", more))}, nil)
	}
}

// cutPath is a path in at most room cells. The end of its name is cut while half of the name
// stays; else the start of the path, so the name does.
func (t Theme) cutPath(s string, room int) string {
	over := cells.StringWidth(s) - room
	if over <= 0 {
		return s
	}
	ell := t.Glyphs.Ellipsis
	name := s[strings.LastIndexByte(s, '/')+1:]
	if kept := cells.StringWidth(name) - over - cells.StringWidth(ell); 2*kept >= cells.StringWidth(name) {
		return cells.Truncate(s, room, ell)
	}
	return cells.TruncateLeft(s, over+cells.StringWidth(ell), ell)
}

// pullRequest is the item's open pull request as the snapshot last saw it, with its links.
func (p *factPanel) pullRequest(it view.Item) {
	m, t := p.m, p.m.theme
	pr := it.PR
	if pr == nil {
		return
	}
	number := t.second(fmt.Sprintf("#%d", pr.PR)).strong()
	number.url = pr.URL
	p.sectionOf(t.text("Pull request"), []seg{number})
	field := func(name, value string) {
		if value != "" {
			p.field(name, t.text(clean(value)))
		}
	}
	if pr.Draft {
		field("State", "draft")
	}
	if n := p.m.needOf(it); n == needReview {
		p.field("State", t.needWord(n))
	}
	field("Verdict", pr.Verdict)
	field("Reason", pr.Reason)
	checks := t.text(fmt.Sprintf("%d of %d passed", pr.Checks.Passed, pr.Checks.Counted))
	if pr.Checks.Counted > 0 && pr.Checks.Passed == pr.Checks.Counted {
		checks = t.green(checks.s)
	}
	name := t.cloud("CI")
	p.field("", checks, t.placed(cloudCheck, name))
	if len(pr.Checks.Failing) > 0 {
		p.field("Failing", t.red(clean(strings.Join(pr.Checks.Failing, ", "))))
	}
	if len(pr.Checks.Pending) > 0 {
		p.field("Pending", t.cloud(clean(strings.Join(pr.Checks.Pending, ", "))))
	}
	field("Not started", strings.Join(pr.Checks.NotStarted, ", "))
	field("Advisory", strings.Join(pr.Checks.Advisory, ", "))
	if !pr.Seen.IsZero() {
		field("Seen", formatAge(m.now().Sub(pr.Seen))+" ago")
	}
	if u := issueURL(it); u != "" {
		ref := t.text(cells.Truncate(clean(it.Ref), max(1, p.w-6), t.Glyphs.Ellipsis))
		ref.url = u
		p.line([]seg{t.second("Issue")}, []seg{ref})
	}
}

// more is what is known of the item and its lane and worth a line only when it says something
// the rest of the screen does not.
func (p *factPanel) more(it view.Item, ln *view.Lane, run view.Telemetry) {
	m, t := p.m, p.m.theme
	var facts [][2]string
	add := func(name, value string) {
		if value != "" {
			facts = append(facts, [2]string{name, value})
		}
	}
	add("Tier", clean(it.Tier))
	if ln != nil {
		if ln.State == view.LaneOperator {
			add("State", ln.State)
		}
		if ln.Parked != nil {
			add("Parked", "usage limit")
		}
		if b := ln.Heartbeat; b != nil && m.now().Sub(b.Time) > view.DefaultStaleAfter {
			add("Heartbeat", formatAge(m.now().Sub(b.Time))+" ago")
		}
		if ln.Last != nil {
			add("Last entry", clean(ln.Last.Kind)+" "+formatAge(m.now().Sub(ln.Last.Time))+" ago")
		}
	}
	if run.Worked > 0 {
		add("In turns", clock(run.Worked))
	}
	if u := run.Tokens; u != nil {
		if in := int(u.Input + u.CacheWrite); in > 0 {
			add("Tokens in", formatTokens(in))
		}
		if u.CacheRead > 0 {
			add("Tokens cached", formatTokens(int(u.CacheRead)))
		}
	}
	if len(facts) == 0 {
		return
	}
	p.section(t.text("More"), "")
	for _, f := range facts {
		p.field(f[0], t.text(f[1]))
	}
}
