package tui

import (
	"fmt"
	"math"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The Telemetry view (docs/ui-design.md, "Board and Telemetry"): the project over time on one
// screen, where the sidebar (sidebar.go) draws one selection. Every figure is the View's, from
// the state directory. What was not measured is left out and an old reading shows its age.

const (
	telemetryTwoFrom = 120 // two columns of sections side by side
	quotaRows        = 6
	lanesRows        = 4
	maxChartCols     = 56
	lanesBuckets     = 48 // half hours of the last day
	maxCostRows      = 8
)

// trendsState is the model's state for the view.
type trendsState struct {
	open bool
	top  int // the first line drawn
}

func (m *Model) openTrends() {
	m.pane, m.detail, m.board = streamPane{}, false, false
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
	body := m.trendsBody(w)
	return body[max(0, min(m.trends.top, len(body)-m.listHeight())):]
}

func (trendsView) own(Model) []binding { return nil }

func (trendsView) does(_ Model, a action) string {
	switch a {
	case actMove:
		return "scroll"
	case actPage:
		return "page"
	case actTop:
		return "top"
	case actBottom:
		return "bottom"
	case actBack:
		return "lanes"
	}
	return ""
}

func (trendsView) run(m *Model, a action, key string) tea.Cmd {
	d := 1
	if back1(key) {
		d = -1
	}
	switch a {
	case actMove:
		m.scrollTrends(d)
	case actPage:
		m.scrollTrends(d * m.listHeight())
	case actTop:
		m.trends.top = 0
	case actBottom:
		m.scrollTrends(len(m.trendsBody(m.w)))
	case actBack:
		m.closeTrends()
	}
	return nil
}

func (trendsView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	if msg.Action != tea.MouseActionPress {
		return nil
	}
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		m.scrollTrends(-1)
	case tea.MouseButtonWheelDown:
		m.scrollTrends(1)
	}
	return nil
}

func (m *Model) scrollTrends(d int) {
	m.trends.top = max(0, min(m.trends.top+d, len(m.trendsBody(m.w))-m.listHeight()))
}

// trendsBody is the whole view at w cells.
func (m Model) trendsBody(w int) []string {
	if m.v.Trends.Unread {
		return []string{"", " " + ansi.Truncate(m.theme.Alarm.Render("a journal cannot be read, so there are no trends"), w-1, m.theme.Glyphs.Ellipsis)}
	}
	if w < telemetryTwoFrom {
		var out []string
		for _, s := range [][]string{m.quotaSection(w - 1), m.lanesSection(w - 1), m.todaySection(w - 1), m.costSection(w - 1), m.eventsSection(w - 1)} {
			out = append(append(out, ""), s...)
		}
		for i := range out {
			out[i] = " " + ansi.Truncate(out[i], w-1, m.theme.Glyphs.Ellipsis)
		}
		return out
	}
	lw := (w - 3) / 2
	rw := w - 3 - lw
	join := func(sections ...[]string) []string {
		var out []string
		for _, s := range sections {
			out = append(append(out, ""), s...)
		}
		return out
	}
	left := join(m.quotaSection(lw), m.lanesSection(lw), m.todaySection(lw))
	right := join(m.costSection(rw-1), m.eventsSection(rw-1)) // a space follows the rule
	out := make([]string, max(len(left), len(right)))
	for i := range out {
		var l, r string
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		out[i] = " " + padTo(l, lw, m.theme.Glyphs.Ellipsis) + " " + m.theme.Rule.Render(m.theme.Glyphs.Rule) +
			ansi.Truncate(" "+r, rw, m.theme.Glyphs.Ellipsis)
	}
	return out
}

// quotaSection is each pool's weekly window: a column for each stretch of it, as high as the
// last reading taken in that stretch, with a line at even pace.
func (m Model) quotaSection(w int) []string {
	t, now := m.theme, m.now()
	title := t.Group.Render("weekly quota against even pace")
	if len(m.v.Trends.Quota) == 0 {
		return []string{title, t.Muted.Render("no quota pool is configured")}
	}
	out := []string{title}
	cols := max(1, min(w-5, maxChartCols))
	for i, q := range m.v.Trends.Quota {
		if i > 0 {
			out = append(out, "")
		}
		name := ""
		if len(m.v.Trends.Quota) > 1 {
			name = "pool " + clean(q.Pool) + ": "
		}
		if len(q.Readings) == 0 || !now.Before(q.Reset) {
			out = append(out, t.Muted.Render(name+"no reading of this week's quota"))
			continue
		}
		period := q.Reset.Sub(q.Start)
		values, pace := make([]float64, cols), make([]float64, cols)
		for c := range cols {
			values[c] = gap
			pace[c] = float64(c+1) / float64(cols)
		}
		for _, r := range q.Readings {
			c := max(0, min(int(float64(r.At.Sub(q.Start))/float64(period)*float64(cols)), cols-1))
			values[c] = r.Used // oldest first, so a stretch keeps its latest
		}
		last := q.Readings[len(q.Readings)-1]
		even := max(0, min(float64(now.Sub(q.Start))/float64(period), 1))
		line := fmt.Sprintf("%s%.0f%% used, even pace %.0f%%, resets in %s", name, last.Used*100, even*100, formatAge(q.Reset.Sub(now)))
		if age := now.Sub(last.At); q.MaxAge > 0 && age > q.MaxAge {
			line += "  " + t.Warn.Render("read "+formatAge(age)+" ago")
		}
		out = append(out, strings.Split(ansi.Wrap(line, w, ""), "\n")...)
		for row, l := range t.columnChart(values, pace, 1, quotaRows) {
			label := "    "
			switch row {
			case 0:
				label = "100%"
			case quotaRows - 1:
				label = "  0%"
			}
			out = append(out, t.Muted.Render(label)+" "+t.Title.Render(l))
		}
		out = append(out, t.Muted.Render("     "+axis(q.Start.Local().Format("Jan 02"), q.Reset.Local().Format("Jan 02"), cols)))
	}
	return out
}

// axis names the two ends of a chart of cols cells.
func axis(from, to string, cols int) string {
	return from + strings.Repeat(" ", max(1, cols-len(from)-len(to))) + to
}

// lanesSection is the most lanes at work at once in each half hour of the last day.
func (m Model) lanesSection(w int) []string {
	t, tr := m.theme, m.v.Trends
	out := []string{t.Group.Render("lanes over time")}
	cols := max(1, min(w-5, lanesBuckets))
	// The journals were read when the View was built: nothing later is known.
	end := m.v.Built
	start := end.Add(-24 * time.Hour)
	step := 24 * time.Hour / time.Duration(cols)
	values := make([]float64, cols)
	most := 0
	for c := range cols {
		a, b := start.Add(time.Duration(c)*step), start.Add(time.Duration(c+1)*step)
		if tr.Since.IsZero() || !b.After(tr.Since) {
			values[c] = gap
			continue
		}
		n := atOnce(tr.Active, a, b)
		values[c], most = float64(n), max(most, n)
	}
	if most == 0 {
		return append(out, t.Muted.Render("no lane worked in the last 24 hours"))
	}
	head := fmt.Sprintf("at most %d at once", most)
	if age := m.now().Sub(end); age > view.DefaultStaleAfter {
		head += "  " + t.Warn.Render(formatAge(age)+" old")
	}
	out = append(out, head)
	for row, l := range t.columnChart(values, nil, float64(most), min(most, lanesRows)) {
		label := "    "
		if row == 0 {
			label = fmt.Sprintf("%4d", most)
		}
		out = append(out, t.Muted.Render(label)+" "+t.Title.Render(l))
	}
	return append(out, t.Muted.Render("     "+axis("24h ago", "now", cols)))
}

// atOnce is the most spans that ran at one moment within [from, to).
func atOnce(spans []view.Span, from, to time.Time) int {
	var in []view.Span
	for _, s := range spans {
		if s.Start.Before(to) && s.End.After(from) {
			in = append(in, s)
		}
	}
	// The count only rises where a span starts.
	most := 0
	for _, s := range in {
		at := s.Start
		if at.Before(from) {
			at = from
		}
		n := 0
		for _, o := range in {
			if !o.Start.After(at) && o.End.After(at) {
				n++
			}
		}
		most = max(most, n)
	}
	return most
}

// todaySection is the latest day's numbers, each beside its trend over the days.
func (m Model) todaySection(w int) []string {
	t, days := m.theme, m.v.Trends.Days
	if len(days) == 0 {
		return []string{t.Group.Render("today"), t.Muted.Render("no journal yet: no numbers")}
	}
	today := days[len(days)-1]
	name := "today"
	if now := m.now().UTC(); now.Format(time.DateOnly) != today.Day.Format(time.DateOnly) {
		name = today.Day.Format("Jan 02")
	}
	out := []string{t.Group.Render(name+" (UTC)") + t.Muted.Render(fmt.Sprintf(", trend over %d days", len(days)))}
	row := func(label, value string, of func(view.DayNumbers) float64) {
		values := make([]float64, len(days))
		known := false
		for i, d := range days {
			values[i] = gap
			if d.Known {
				values[i] = of(d)
			}
			known = known || !math.IsNaN(values[i])
		}
		if !known {
			return
		}
		out = append(out, ansi.Truncate(padTo(label, 18, "")+padTo(value, 14, "")+t.Title.Render(t.spark(values)), w, t.Glyphs.Ellipsis))
	}
	row("merged by lanes", fmt.Sprint(today.Merged), func(d view.DayNumbers) float64 { return float64(d.Merged) })
	green := ""
	if today.Evaluated > 0 {
		green = fmt.Sprintf("%d%% (%d/%d)", int(math.Round(float64(today.Green)*100/float64(today.Evaluated))), today.Green, today.Evaluated)
	}
	row("first push green", green, func(d view.DayNumbers) float64 {
		if d.Evaluated == 0 {
			return gap
		}
		return float64(d.Green) / float64(d.Evaluated)
	})
	row("wakes", fmt.Sprint(today.Wakes), func(d view.DayNumbers) float64 { return float64(d.Wakes) })
	cost := ""
	if today.Measured > 0 {
		cost = fmt.Sprintf("$%.2f est", today.CostUSD)
	}
	row("cost", cost, func(d view.DayNumbers) float64 {
		if d.Measured == 0 {
			return gap
		}
		return d.CostUSD
	})
	return out
}

// costSection is what each item's lane cost over the trend's days.
func (m Model) costSection(w int) []string {
	t, costs := m.theme, m.v.Trends.Cost
	out := []string{t.Group.Render("cost by lane") + t.Muted.Render(fmt.Sprintf(", last %d days, estimate", view.TrendDays))}
	if len(costs) == 0 {
		return append(out, t.Muted.Render("no headless turn reported a cost"))
	}
	names := map[string]string{}
	for _, c := range m.v.Columns {
		for _, it := range c.Items {
			names[it.ID] = shortRef(it) + " " + it.Title
		}
	}
	bar := max(4, min(w/3, 20))
	name := max(8, w-bar-10)
	for _, c := range costs[:min(len(costs), maxCostRows)] {
		out = append(out, padTo(clean(orElse(names[c.Item], c.Item)), name, t.Glyphs.Ellipsis)+" "+
			padTo(t.Title.Render(t.hbar(c.CostUSD/costs[0].CostUSD, bar)), bar, "")+
			fmt.Sprintf(" %8s", fmt.Sprintf("$%.2f", c.CostUSD)))
	}
	if more := len(costs) - maxCostRows; more > 0 {
		out = append(out, t.Muted.Render(fmt.Sprintf("%d more", more)))
	}
	return out
}

// eventsSection is the latest journal events, newest first.
func (m Model) eventsSection(w int) []string {
	t := m.theme
	out := []string{t.Group.Render("recent events")}
	if len(m.v.Events) == 0 {
		return append(out, t.Muted.Render("no events yet"))
	}
	refs := map[string]string{}
	for _, c := range m.v.Columns {
		for _, it := range c.Items {
			refs[it.ID] = shortRef(it)
		}
	}
	for _, e := range m.v.Events {
		s := e.Kind + " " + orElse(refs[e.Item], e.Item)
		if e.PR > 0 {
			s += fmt.Sprintf(" PR %d", e.PR)
		}
		if e.Detail != "" {
			s += ": " + e.Detail
		}
		out = append(out, t.Muted.Render(fmt.Sprintf("%4s ", formatAge(m.now().Sub(e.Time))))+
			ansi.Truncate(clean(s), max(1, w-5), t.Glyphs.Ellipsis))
	}
	return out
}
