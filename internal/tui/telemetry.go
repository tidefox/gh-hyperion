package tui

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The Telemetry view (docs/ui-design.md, "Board and Telemetry"): the project over time on one
// screen of panels, where the sidebar (sidebar.go) draws one selection. Every figure is the
// View's, from the state directory. What was not measured is left out and an old reading shows
// its age.

const (
	trendsWideFrom = 150 // two panels over three
	trendsTwoFrom  = 110 // at most two side by side; under it, one

	quotaRows  = 10 // the height of 100% in the quota chart
	costCells  = 18 // the dearest lane's bar
	laneIndent = 10 // the lanes' names, before their hour

	// panelLines is the most lines of text in a panel whose list is longer than the screen.
	panelLines = 18
)

// trendsState is the model's state for the view.
type trendsState struct {
	open bool
	top  int // the first line drawn
	days int // how many days the trends cover; 0 for all the View has
	// The chosen event, counted from 1; 0 for none. Newer ones push it down, so the event itself
	// is kept too (chosen).
	sel   int
	event view.Event
}

func (m *Model) openTrends() {
	m.pane, m.detail, m.board, m.set.open = streamPane{}, false, false, false
	m.leaveTalk()
	m.trends = trendsState{open: true}
}

func (m *Model) closeTrends() {
	m.trends.open = false
	m.reveal()
}

// trendsView is the view as a pane.
type trendsView struct{}

func (trendsView) lines(m Model, w int) []string {
	body, _ := m.trendsBody(w)
	return body[max(0, min(m.trends.top, len(body)-m.listHeight())):]
}

func (trendsView) own(Model) []binding {
	return []binding{{actDays, []string{"1", "2", "3", "4", "5", "6", "7"}, "1-7"}}
}

func (trendsView) does(m Model, a action) string {
	switch a {
	case actDays:
		return "days"
	case actMove:
		return "choose an event, or scroll"
	case actPage:
		return "page"
	case actTop:
		return "top"
	case actBottom:
		return "bottom"
	case actOpen:
		if len(m.v.Events) > 0 {
			return "open lane"
		}
	case actBack:
		return "lanes"
	}
	return ""
}

func (trendsView) hinted(Model) []named {
	return []named{{act: actDays}, {act: actPace, what: "change pace"}, {act: actOpen}, {act: actCommands}}
}

func (trendsView) run(m *Model, a action, key string) tea.Cmd {
	d := 1
	if back1(key) {
		d = -1
	}
	switch a {
	case actDays:
		m.trends.days, _ = strconv.Atoi(key)
		m.scrollTrends(0)
	case actMove:
		m.stepEvent(d)
	case actPage:
		m.scrollTrends(d * m.listHeight())
	case actTop:
		m.trends.top = 0
	case actBottom:
		body, _ := m.trendsBody(m.w)
		m.scrollTrends(len(body))
	case actOpen:
		return m.openEvent()
	case actBack:
		m.closeTrends()
	}
	return nil
}

func (trendsView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	switch msg.Mouse().Button {
	case tea.MouseWheelUp:
		m.scrollTrends(-1)
	case tea.MouseWheelDown:
		m.scrollTrends(1)
	case tea.MouseLeft:
		_, at := m.trendsBody(m.w)
		for n, y := range at { // only what is on screen: the zone of a line scrolled away may linger
			if y >= m.trends.top && y < m.trends.top+m.listHeight() && m.over(msg, eventID(n)) {
				m.choose(n)
				return m.openEvent()
			}
		}
	}
	return nil
}

func (m *Model) scrollTrends(d int) {
	body, _ := m.trendsBody(m.w)
	m.trends.top = max(0, min(m.trends.top+d, len(body)-m.listHeight()))
}

// chosen is the place of the chosen event among the View's, counted from 1; 0 when there is none
// or it is no longer listed.
func (m Model) chosen() int {
	same := func(e view.Event) bool {
		c := m.trends.event
		return e.Item == c.Item && e.Kind == c.Kind && e.Detail == c.Detail && e.Time.Equal(c.Time)
	}
	n, evs := m.trends.sel, m.v.Events
	if n == 0 || n <= len(evs) && same(evs[n-1]) {
		return n
	}
	return slices.IndexFunc(evs, same) + 1
}

// choose makes the event at n, counted from 1, the chosen one; 0 is none.
func (m *Model) choose(n int) {
	m.trends.sel = 0
	if n > 0 && n <= len(m.v.Events) {
		m.trends.sel, m.trends.event = n, m.v.Events[n-1]
	}
}

// stepEvent chooses the next event, or the one before. While that one is off the screen, it
// scrolls towards it.
func (m *Model) stepEvent(d int) {
	want := max(0, m.chosen()+d)
	next := *m
	next.choose(want)
	_, at := next.trendsBody(m.w)
	if y, ok := at[want]; ok && y >= m.trends.top && y < m.trends.top+m.listHeight() {
		m.choose(want)
		return
	}
	if want == 0 {
		m.choose(0)
	}
	m.scrollTrends(d)
}

// openEvent opens the item of the chosen event, or of the newest: from the lane list when it is
// there, else from the board.
func (m *Model) openEvent() tea.Cmd {
	if len(m.v.Events) == 0 {
		return nil
	}
	e := m.v.Events[max(0, m.chosen()-1)]
	for _, g := range m.groups {
		if slices.ContainsFunc(g.Items, func(it view.Item) bool { return it.ID == e.Item }) {
			delete(m.collapsed, g.Name)
		}
	}
	m.buildRows()
	if i := slices.IndexFunc(m.rows, func(r row) bool { return m.keyOf(r) == "i:"+e.Item }); i >= 0 {
		m.trends.open, m.cursor = false, i
		m.chart.sel = e.Item
		m.reveal()
		return m.openSelected()
	}
	if !m.boardSelect(e.Item) {
		m.conductor.note = orElse(m.itemRefs()[e.Item], "that item") + " has no lane now, and no card on the board"
		return nil
	}
	m.trends.open, m.board = false, true
	m.reveal()
	return m.openCard()
}

// itemRefs names the board's items by their number.
func (m Model) itemRefs() map[string]string {
	refs := map[string]string{}
	for _, c := range m.v.Columns {
		for _, it := range c.Items {
			refs[it.ID] = clean(shortRef(it))
		}
	}
	return refs
}

// trendsPanel draws a panel's lines, w cells wide and at most h; the events' also say on which
// of them each event is.
type trendsPanel struct {
	lines func(w, h int) []string
	at    map[int]int
}

// trendsBody is the whole view at w cells, and the line each event on it is on.
func (m Model) trendsBody(w int) (body []string, events map[int]int) {
	t := m.theme
	on, bg := t.Colours.Panel, t.Colours.Background
	if m.v.Trends.Unread {
		return []string{t.fill(w, bg), t.line(w, bg, []seg{t.red("  " + t.Glyphs.Alarm + " a journal cannot be read, so there are no trends")}, nil)}, nil
	}
	quota, lanes := trendsPanel{lines: m.quotaPanel}, trendsPanel{lines: m.lanesPanel}
	today, cost := trendsPanel{lines: m.todayPanel}, trendsPanel{lines: m.costPanel}
	happened := trendsPanel{at: map[int]int{}}
	happened.lines = func(w, h int) []string { return m.eventsPanel(w, h, happened.at) }

	var rows [][]trendsPanel
	switch {
	case w >= trendsWideFrom:
		rows = [][]trendsPanel{{quota, lanes}, {today, cost, happened}}
	case w >= trendsTwoFrom:
		rows = [][]trendsPanel{{quota, today}, {lanes}, {cost, happened}}
	default:
		rows = [][]trendsPanel{{quota}, {lanes}, {today}, {cost}, {happened}}
	}
	top, bottom := 1, 2 // the empty lines in a panel, over and under its text
	if !m.roomy() {
		bottom = 1
	}
	events = map[int]int{}
	for i, row := range rows {
		if i > 0 || m.roomy() {
			body = append(body, t.fill(w, bg))
		}
		// The last row takes the rest of a tall screen.
		most := panelLines
		if i == len(rows)-1 {
			most = max(most, m.listHeight()-len(body)-top-bottom)
			if m.roomy() {
				bottom-- // so that a line of the ground is left over the bottom line, on a panel too
			}
		}
		texts, widths, high := make([][]string, len(row)), make([]int, len(row)), 0
		rest := w - (len(row) - 1)
		for n, p := range row {
			widths[n] = rest / (len(row) - n)
			rest -= widths[n]
			texts[n] = p.lines(max(1, widths[n]-4), most)
			high = max(high, len(texts[n]))
			for e, y := range p.at {
				events[e] = len(body) + top + y
			}
		}
		if i == len(rows)-1 && len(row) > 1 {
			high = max(high, most)
		}
		for y := range top + high + bottom {
			line := ""
			for n, text := range texts {
				if n > 0 {
					line += t.fill(1, bg)
				}
				if y < top || y-top >= len(text) {
					line += t.fill(widths[n], on)
					continue
				}
				line += t.pad(t.fill(2, on)+text[y-top]+t.fill(2, on), widths[n], on)
			}
			body = append(body, t.pad(line, w, bg))
		}
	}
	return body, events
}

// panelHead is a panel's name and, at the other end, what it comes to: on a line of its own
// where there is no room beside the name.
func (m Model) panelHead(w int, title string, right ...seg) []string {
	t := m.theme
	on, left := t.Colours.Panel, []seg{t.head(title)}
	if segsWidth(left)+segsWidth(right) < w {
		return []string{t.line(w, on, left, right)}
	}
	return []string{t.line(w, on, left, nil), t.line(w, on, right, nil)}
}

// spaced adds an empty line where there is height for it.
func (m Model) spaced(out []string, w int) []string {
	if m.roomy() {
		out = append(out, m.theme.fill(w, m.theme.Colours.Panel))
	}
	return out
}

func (m Model) panelNote(w int, s seg) string {
	return m.theme.line(w, m.theme.Colours.Panel, []seg{s}, nil)
}

// quotaPanel is each pool's weekly window as an area: a cell for each share of it that has
// begun, as high as the last reading then, under a line of even pace to the pool's target.
func (m Model) quotaPanel(w, _ int) []string {
	t := m.theme
	if len(m.v.Trends.Quota) == 0 {
		return append(m.panelHead(w, "Weekly quota"), m.panelNote(w, t.dim("no quota pool is configured")))
	}
	var out []string
	for i, q := range m.v.Trends.Quota {
		title := "Weekly quota"
		if len(m.v.Trends.Quota) > 1 {
			title += ", " + clean(q.Pool)
		}
		if i > 0 {
			out = append(out, t.fill(w, t.Colours.Panel))
		}
		if len(q.Readings) == 0 || !m.now().Before(q.Reset) || !q.Reset.After(q.Start) {
			out = append(append(out, m.panelHead(w, title)...), m.panelNote(w, t.dim("no reading of this week's quota")))
			continue
		}
		out = append(out, m.quotaChart(w, title, q)...)
	}
	return out
}

func (m Model) quotaChart(w int, title string, q view.QuotaTrend) []string {
	const indent = 6 // the percentages
	t, now, on := m.theme, m.now(), m.theme.Colours.Panel
	target := m.paceTarget(q.Pool)
	period := q.Reset.Sub(q.Start)
	elapsed := max(0, min(float64(now.Sub(q.Start))/float64(period), 1))

	last := q.Readings[len(q.Readings)-1]
	head := fmt.Sprintf("%.0f%% used", last.Used*100)
	var old []seg
	if age := now.Sub(last.At); q.MaxAge > 0 && age > q.MaxAge {
		// It says nothing about the pace now.
		old = []seg{t.bold("  read " + formatAge(age) + " ago")}
	} else {
		switch by := int(math.Round((last.Used - elapsed*target) * 100)); {
		case by == 0:
			head += ", on pace"
		case by > 0:
			head += ", " + plural(by, "point", "points") + " ahead of pace"
		default:
			head += ", " + plural(-by, "point", "points") + " behind pace"
		}
	}
	out := m.panelHead(w, title, append([]seg{t.second(head)}, old...)...)

	cells := max(2, (w-indent)&^1) // even, for the dots of the pace
	step := float64(period) / float64(cells)
	values, pace := make([]float64, cells), make([]float64, cells)
	begun := min(cells, int(elapsed*float64(cells))+1)
	// A reading stands until it is stale, and for the cell after its own at least: readings a
	// little further apart than a cell are not gaps.
	stands := max(q.MaxAge, time.Duration(step))
	next := 0
	for c := range cells {
		pace[c] = float64(c) / float64(cells) * target
		values[c] = gap
		if c >= begun {
			continue
		}
		start, end := q.Start.Add(time.Duration(float64(c)*step)), q.Start.Add(time.Duration(float64(c+1)*step))
		for next < len(q.Readings) && q.Readings[next].At.Before(end) {
			next++
		}
		if next > 0 && start.Sub(q.Readings[next-1].At) <= stands {
			values[c] = q.Readings[next-1].Used
		}
	}
	// One row more than 100% needs: each percentage stands at the foot of its row.
	for i, line := range t.areaChart(values, pace, float64(quotaRows+1)/quotaRows, quotaRows+1) {
		label := ""
		if at := quotaRows - i; at%2 == 0 {
			label = fmt.Sprintf("%d%%", at*100/quotaRows)
		}
		out = append(out, t.line(w, on, append([]seg{t.dim(fmt.Sprintf("%4s  ", label))}, line...), nil))
	}

	out = m.spaced(out, w)
	first, resets := q.Start.In(now.Location()).Format("Mon"), "resets "+q.Reset.In(now.Location()).Format("Mon 15:04")
	at := max(len(first)+1, begun-3) // where "now" starts: its end is under the last cell begun
	axis := []seg{t.dim(first + strings.Repeat(" ", at-len(first))), t.bold("now")}
	legend := []seg{t.text(strings.Repeat(" ", indent)), t.blue(t.chartGlyphs().half), t.second(" used    "), t.text(t.chartGlyphs().pace)}
	if target < 1 {
		pct := fmt.Sprintf("%.0f%%", target*100)
		article := "a"
		if pct[0] == '8' || pct == "11%" || pct == "18%" {
			article = "an"
		}
		legend = append(legend, t.second(" even pace to "+article+" "+pct+" target"))
	} else {
		legend = append(legend, t.second(" even pace"))
	}
	var under []seg
	if room := cells - at - 3 - len(resets); room > 0 {
		axis = append(axis, t.dim(strings.Repeat(" ", room)+resets))
	} else { // late in the week now is where the reset would stand
		under = []seg{t.dim(resets)}
	}
	out = append(out, t.line(w, on, append([]seg{t.dim(strings.Repeat(" ", indent))}, axis...), nil))
	if len(under) > 0 && segsWidth(legend)+segsWidth(under) >= w {
		return append(out, t.line(w, on, legend, nil), t.line(w, on, append([]seg{t.dim(strings.Repeat(" ", indent))}, under...), nil))
	}
	return append(out, t.line(w, on, legend, under))
}

// paceTarget is the share of its week a pool is paced to use; all of it when that is not known.
func (m Model) paceTarget(pool string) float64 {
	for _, p := range m.quota.pools {
		if p.Name == pool && p.Target > 0 {
			return p.Target
		}
	}
	return 1
}

// lanesPanel is what each lane did in the last hour, a cell a minute, from a quarter hour on. A
// narrow one covers as many minutes as it has cells.
func (m Model) lanesPanel(w, _ int) []string {
	const quarter = 15
	t, now, on := m.theme, m.now(), m.theme.Colours.Panel
	span := max(1, min(60, w-laneIndent-1))
	title := "Lanes, last hour"
	if span < 60 {
		title = fmt.Sprintf("Lanes, last %d minutes", span)
	}
	start := now.Add(-time.Duration(span) * time.Minute)
	if span > 2*quarter { // else a quarter hour is too much of it to leave out
		if q := start.Truncate(quarter * time.Minute); q.Before(start) {
			start = q.Add(quarter * time.Minute)
		}
	}
	cell := func(at time.Time) int { return int(math.Floor(at.Sub(start).Minutes())) }
	current := cell(now)

	merged := 0
	var rows []string
	for _, lane := range m.v.Trends.Lanes {
		cells := make([]seg, max(span, current+1))
		for i := range cells {
			cells[i] = t.text(" ")
		}
		names, named, shown := "", "", false
		for _, b := range lane.Bars {
			end := b.End
			if m.err == nil && !end.Before(m.v.Built) && b.State != view.BarMerged && b.State != view.BarFailed {
				end = now // it was going on when the state was read, and nothing has changed since
			}
			if !end.After(start) || b.Start.After(now) {
				continue
			}
			shown = true
			from := max(0, cell(b.Start))
			for i := from; i < min(max(from+1, cell(end)), len(cells)); i++ {
				cells[i] = t.barCell(b.State)
			}
			if b.State == view.BarMerged {
				merged++
			}
			if b.State == view.BarFailed || b.Item == named {
				continue
			}
			named = b.Item
			ref := clean(b.Ref[strings.LastIndex(b.Ref, "#")+1:])
			if room := from - len(names); ref != "" && (room > 0 || names == "") && from+len(ref)+1 <= w-laneIndent {
				names += strings.Repeat(" ", room) + "#" + ref
			}
		}
		if !shown {
			continue
		}
		name := padTo("lane "+clean(lane.Slot), laneIndent-1, t.Glyphs.Ellipsis) + " "
		rows = append(rows, t.line(w, on, append([]seg{t.second(name)}, joined(cells)...), nil),
			t.line(w, on, []seg{t.dim(strings.Repeat(" ", laneIndent) + names)}, nil))
		rows = m.spaced(rows, w)
	}
	if len(rows) == 0 {
		return append(m.spaced(m.panelHead(w, title), w), m.panelNote(w, t.dim("no lane ran in it")))
	}
	head := t.second(fmt.Sprintf("%d merged", merged))
	if merged == 0 {
		head = t.dim("none merged")
	}
	out := append(m.spaced(m.panelHead(w, title, head), w), rows...)

	axis := ""
	if span > 2*quarter {
		for at := 0; at+quarter <= current; at += quarter {
			axis = padTo(axis, at, "") + start.Add(time.Duration(at)*time.Minute).In(now.Location()).Format("15:04")
		}
	}
	axis = padTo(axis, max(0, current-2), "")
	out = append(out, t.line(w, on, []seg{t.dim(strings.Repeat(" ", laneIndent) + axis), t.bold("now")}, nil))
	legend := []seg{t.text(strings.Repeat(" ", laneIndent))}
	for i, s := range [][2]string{{view.BarWorking, "working"}, {view.BarNeedsYou, "needs you"}, {view.BarMerged, "merged"}, {view.BarFailed, "failed"}} {
		if i > 0 {
			legend = append(legend, t.text("   "))
		}
		legend = append(legend, t.barCell(s[0]), t.second(" "+s[1]))
	}
	return append(out, t.line(w, on, legend, nil))
}

// numbered is a text that starts with an item's number, that number bold.
func (t Theme) numbered(s string, style func(string) seg) []seg {
	if n, rest, ok := strings.Cut(s, " "); ok && strings.HasPrefix(n, "#") {
		return []seg{t.bold(n), style(" " + rest)}
	}
	return []seg{style(s)}
}

// barCell is one minute of a lane in a state. Where there are no colours, or no blocks, each
// state has its own letter.
func (t Theme) barCell(state string) seg {
	s, letter := t.blue("\u2584"), "="
	switch state {
	case view.BarMerged:
		s, letter = t.green(s.s), "+"
	case view.BarNeedsYou:
		s, letter = t.orange(s.s), "!"
	case view.BarFailed:
		s, letter = t.red(s.s), "x"
	}
	if t.Glyphs.Name == "plain" || s.fg == "" {
		s.s = letter
	}
	return s
}

// trendDays are the days the trends cover, the latest last.
func (m Model) trendDays() []view.DayNumbers {
	days := m.v.Trends.Days
	if n := m.trends.days; n > 0 && n < len(days) {
		days = days[len(days)-n:]
	}
	return days
}

// daysNote says how many days are covered when the operator chose fewer than all.
func (m Model) daysNote() []seg {
	n := len(m.trendDays())
	if n == len(m.v.Trends.Days) {
		return nil
	}
	return []seg{m.theme.second("last " + plural(n, "day", "days"))}
}

// todayPanel is the latest day's numbers, each beside its trend over the days. A number no day
// has is left out. The days are UTC, as in `hyp stats`.
func (m Model) todayPanel(w, _ int) []string {
	const labelCells, valueCells = 21, 13
	t, on, days := m.theme, m.theme.Colours.Panel, m.trendDays()
	if len(days) == 0 {
		return append(m.spaced(m.panelHead(w, "Today"), w), m.panelNote(w, t.dim("no journal yet: no numbers")))
	}
	today := days[len(days)-1]
	title := "Today"
	if today.Day.Format(time.DateOnly) != m.now().Local().Format(time.DateOnly) {
		title = today.Day.Format("Jan 02") + ", UTC" // an old view, or the hours the two days differ
	}
	out := m.spaced(m.panelHead(w, title, m.daysNote()...), w)
	first := true
	// A row with a note stands even when no day has a number for it: the note is what is known.
	row := func(label, value string, ink func(string) seg, least float64, of func(view.DayNumbers) float64, note ...string) {
		values := make([]float64, len(days))
		known := false
		for i, d := range days {
			values[i] = gap
			if d.Known {
				values[i] = of(d)
			}
			known = known || !math.IsNaN(values[i])
		}
		if !known && len(note) == 0 {
			return
		}
		if !first {
			out = m.spaced(m.spaced(out, w), w)
		}
		first = false
		out = append(out, t.line(w, on, append([]seg{t.second(padTo(label, labelCells, "")), t.bold(padTo(value, valueCells, ""))},
			t.trend(values, sparkTop(values, least), ink)...), nil))
		for _, n := range note {
			out = append(out, t.line(w, on, []seg{t.dim("  " + n)}, nil))
		}
	}
	when := func(ok bool, v float64) float64 {
		if ok {
			return v
		}
		return gap
	}
	said := func(ok bool, s string) string {
		if ok {
			return s
		}
		return ""
	}
	const counts, minutes = 8, 60 // what a full cell stands for at least
	row("Merged", said(today.Known, strconv.Itoa(today.Merged)), t.green, counts, func(d view.DayNumbers) float64 { return float64(d.Merged) })
	spent := said(today.Measured > 0, fmt.Sprintf("$%.2f", today.CostUSD))
	var short []string
	if n := today.Unmeasured; n > 0 {
		spent = cmp.Or(spent, "unknown")
		short = []string{plural(n, "turn", "turns") + " reported no usage"}
	}
	row("Spent", spent, t.blue, 0,
		func(d view.DayNumbers) float64 { return when(d.Measured > 0, d.CostUSD) }, short...)
	row("First push green", said(today.Evaluated > 0, fmt.Sprintf("%d of %d", today.Green, today.Evaluated)), t.green, 1,
		func(d view.DayNumbers) float64 {
			return when(d.Evaluated > 0, float64(d.Green)/float64(max(1, d.Evaluated)))
		})
	row("Claim to merge", said(today.ClaimToMerge > 0, formatAge(today.ClaimToMerge)), t.blue, minutes,
		func(d view.DayNumbers) float64 { return when(d.ClaimToMerge > 0, d.ClaimToMerge.Minutes()) })
	row("Woken lanes", said(today.Known, strconv.Itoa(today.Wakes)), t.red, counts, func(d view.DayNumbers) float64 { return float64(d.Wakes) })
	row("Commands refused", said(today.Known, strconv.Itoa(today.Refused)), t.red, counts, func(d view.DayNumbers) float64 { return float64(d.Refused) })
	if first {
		out = append(out, m.panelNote(w, t.dim("no journal yet: no numbers")))
	}
	return out
}

// listFit is how many of n entries fit in h lines, and whether an empty line stands between
// them. When some do not fit, the last line is kept for the count of those.
func (m Model) listFit(n, h int) (fit, step int) {
	step = 1
	if m.roomy() {
		step = 2
	}
	if n*step-(step-1) <= h {
		return n, step
	}
	return max(1, (h+step-1)/step), step
}

// costPanel is what each item's lane cost over the trend's days. With fewer days chosen it lists
// the lanes that ran in those, each still with its whole cost: the View has no other.
func (m Model) costPanel(w, h int) []string {
	const moneyCells = 10
	t, on := m.theme, m.theme.Colours.Panel
	costs := m.v.Trends.Cost
	if days := m.trendDays(); len(days) > 0 && len(days) < len(m.v.Trends.Days) {
		costs = slices.DeleteFunc(slices.Clone(costs), func(c view.ItemCost) bool { return c.Last.Before(days[0].Day) })
	}
	if len(costs) == 0 {
		return append(m.spaced(m.panelHead(w, "Cost by lane"), w), m.panelNote(w, t.dim("no headless turn reported a cost")))
	}
	right := m.daysNote()
	if right == nil {
		right = []seg{t.second("measured")}
	}
	out := m.spaced(m.panelHead(w, "Cost by lane", right...), w)
	bar := max(4, min(costCells, w/2-6))
	name := max(1, w-bar-moneyCells)
	fit, step := m.listFit(len(costs), h-len(out)-1)
	for i, c := range costs[:fit] {
		if i > 0 && step > 1 {
			out = append(out, t.fill(w, on))
		}
		b := t.hbar(c.CostUSD/costs[0].CostUSD, bar)
		out = append(out, t.line(w, on, append(t.numbered(padTo(m.costName(c), name, t.Glyphs.Ellipsis), t.second), t.text("  "), b),
			[]seg{t.text(fmt.Sprintf("$%.2f", c.CostUSD))}))
	}
	if more := len(costs) - fit; more > 0 {
		out = append(out, m.panelNote(w, t.dim(fmt.Sprintf("%d more", more))))
	}
	return out
}

// costName is the number and title of what a cost is of, or its ID when the board has it no more.
func (m Model) costName(c view.ItemCost) string {
	if c.Ref == "" && c.Title == "" {
		return clean(c.Item)
	}
	return clean(shortRef(view.Item{ID: c.Item, Ref: c.Ref}) + " " + c.Title)
}

func eventID(n int) string { return fmt.Sprintf("event-%d", n) }

// eventsPanel is the latest events, newest first, scrolled to the chosen one. It writes the line
// each is on to at.
func (m Model) eventsPanel(w, h int, at map[int]int) []string {
	t, evs := m.theme, m.v.Events
	live := t.second("live")
	if m.err != nil { // the state can no longer be read
		live = t.bold("as of " + formatAge(m.now().Sub(m.v.Built)) + " ago")
	}
	out := m.spaced(m.panelHead(w, "What just happened", live), w)
	if len(evs) == 0 {
		return append(out, m.panelNote(w, t.dim("no events yet")))
	}
	refs := m.itemRefs()
	fit, step := m.listFit(len(evs), h-len(out))
	chosen := m.chosen()
	first := max(0, chosen-fit)
	for i := first; i < min(first+fit, len(evs)); i++ {
		if i > first && step > 1 {
			out = append(out, t.fill(w, t.Colours.Panel))
		}
		e, on, cur := evs[i], t.Colours.Panel, t.text(" ")
		if i+1 == chosen {
			on = t.Colours.Selected
			cur = t.blue(t.Glyphs.Cursor)
		}
		mark, what := m.eventWords(i)
		at[i+1] = len(out)
		out = append(out, m.zone.Mark(eventID(i+1), t.line(w, on, []seg{t.dim(eventTime(e.Time, m.now())), t.text(" "), cur, mark,
			t.bold(" " + orElse(refs[e.Item], clean(e.Item))), t.text(" " + what)}, nil)))
	}
	return out
}

// eventTime is the local time of an event of today, the day of one before, or the age of one more
// than a week old, in five cells.
func eventTime(at, now time.Time) string {
	at = at.In(now.Location())
	switch {
	case at.Format(time.DateOnly) == now.Format(time.DateOnly):
		return at.Format("15:04")
	case now.Sub(at) < 6*24*time.Hour:
		return at.Format("Mon  ")
	}
	return padTo(formatAge(now.Sub(at)), 5, "")
}
