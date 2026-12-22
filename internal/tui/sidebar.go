package tui

import (
	"fmt"
	"net/url"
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

func (telemetryView) lines(m Model, w int) []string      { return m.sidebar(w) }
func (telemetryView) own(Model) []binding                { return nil }
func (telemetryView) does(Model, action) string          { return "" }
func (telemetryView) run(*Model, action, string) tea.Cmd { return nil }
func (telemetryView) mouse(*Model, tea.MouseMsg) tea.Cmd { return nil }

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
// sequences and no control characters.
func clean(s string) string {
	return strings.Join(strings.FieldsFunc(ansi.Strip(s), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}

// wrapped is text as lines of at most w cells, the first after mark and the rest indented
// under it.
func wrapped(mark, s string, w int) []string {
	indent := strings.Repeat(" ", ansi.StringWidth(mark))
	lines := strings.Split(ansi.Wrap(clean(s), max(1, w-len(indent)), ""), "\n")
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
	switch {
	case n < 1000:
		return strconv.Itoa(n)
	case n < 10_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	case n < 1_000_000:
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
}

// sidebar draws the context of the selection at width w: no controls, only facts. The
// measured numbers come first and the longest lists last, so a short terminal cuts those.
func (m Model) sidebar(w int) []string {
	t := m.theme
	var out []string
	head := func(s string) { out = append(out, "", t.Group.Render(s)) }
	field := func(k, v string) {
		if v != "" {
			out = append(out, t.Muted.Render(k+" ")+v)
		}
	}
	names := func(k string, ns []string) {
		if len(ns) > 0 {
			field(k, strings.Join(ns, ", "))
		}
	}
	list := func(items []string) {
		for _, s := range items {
			out = append(out, wrapped("- ", s, w-1)...)
		}
	}
	out = append(out, "")
	if it, ok := m.Selected(); ok {
		out = append(out, t.Group.Render(orElse(it.Ref, it.ID)), clean(it.Title))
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
		if run.Model == "" && ln != nil {
			run.Model = ln.Model
		}
		if numbers := m.telemetry(run, w-1); len(numbers) > 0 {
			out = append(append(out, ""), numbers...)
		}
		if p := it.PR; p != nil {
			out = append(out, "", t.Group.Render("pull request ")+link(fmt.Sprintf("#%d", p.PR), p.URL))
			if p.Draft {
				field("state", "draft")
			}
			field("verdict", p.Verdict)
			field("reason", p.Reason)
			field("checks", fmt.Sprintf("%d of %d passed", p.Checks.Passed, p.Checks.Counted))
			if len(p.Checks.Failing) > 0 {
				out = append(out, t.Alarm.Render("failing "+strings.Join(p.Checks.Failing, ", ")))
			}
			names("pending", p.Checks.Pending)
			names("not started", p.Checks.NotStarted)
			names("advisory", p.Checks.Advisory)
			if !p.Seen.IsZero() {
				field("seen", formatAge(m.now().Sub(p.Seen))+" ago")
			}
		}
		c := it.Contract
		if c != nil && (c.DoneWhen != "" || len(c.Acceptance) > 0) {
			head("done when")
			if c.DoneWhen != "" {
				out = append(out, wrapped("", c.DoneWhen, w-1)...)
			}
			list(c.Acceptance)
		}
		if len(run.Files) > 0 {
			head("files edited")
			out = append(out, m.files(run.Files, w-1)...)
		}
		if len(it.Proof) > 0 {
			head("proof")
			for _, p := range it.Proof {
				list([]string{strings.TrimPrefix(p, "hyperion: proof: ")})
			}
		}
		head("item")
		field("status", it.Status)
		field("kind", it.Kind)
		field("lane", it.Lane)
		field("tier", it.Tier)
		if it.AgeSeconds != nil {
			field("age", formatAge(time.Duration(*it.AgeSeconds)*time.Second))
		}
		if u := issueURL(it); u != "" {
			field("issue", link(it.Ref, u))
		}
		if ln != nil {
			head("lane " + ln.Slot)
			field("state", ln.State)
			field("harness", ln.Harness)
			if ln.Heartbeat != nil {
				field("beat", formatAge(m.now().Sub(ln.Heartbeat.Time))+" ago")
			}
			if ln.Last != nil {
				field("last", ln.Last.Kind+" "+formatAge(m.now().Sub(ln.Last.Time))+" ago")
			}
			if ln.Parked != nil {
				field("parked", "usage limit")
			}
		}
		if c != nil && len(c.Paths) > 0 {
			head("paths")
			list(c.Paths)
		}
	} else if g, ok := m.SelectedGroup(); ok {
		out = append(out, t.Group.Render(g.Name), fmt.Sprintf("%d item(s)", len(g.Items)), "")
		if q := m.v.Quota; len(q.Pools) > 0 {
			out = append(out, t.Group.Render("quota"))
			for _, p := range q.Pools {
				out = append(out, p.Line)
			}
		}
	}
	for i := range out {
		out[i] = " " + ansi.Truncate(out[i], w-1, t.Glyphs.Ellipsis)
	}
	return out
}

// telemetry is the measured numbers of a run, as lines of at most w cells. What was not
// measured has no line.
func (m Model) telemetry(r view.Telemetry, w int) []string {
	t, now := m.theme, m.now()
	var out []string
	field := func(k, v string) { out = append(out, t.Muted.Render(k+" ")+v) }
	// measured is a field with the age of its number when that is old: on a line of its own
	// when there is no room beside it.
	measured := func(k, v string, at time.Time) {
		field(k, v)
		age := now.Sub(at)
		if at.IsZero() || age <= view.DefaultStaleAfter {
			return
		}
		old := t.Warn.Render(formatAge(age) + " old")
		if last := len(out) - 1; ansi.StringWidth(out[last])+2+ansi.StringWidth(old) <= w {
			out[last] += "  " + old
		} else {
			out = append(out, "  "+old)
		}
	}
	claimed := !r.Claimed.IsZero()
	if claimed {
		end := now
		if !r.Closed.IsZero() {
			end = r.Closed
		}
		field("time", formatAge(end.Sub(r.Claimed))+" since claim")
	}
	if r.Worked > 0 {
		field("in turns", formatAge(r.Worked))
	}
	if r.CostUSD > 0 {
		measured("cost", fmt.Sprintf("$%.2f estimate", r.CostUSD), r.MeasuredAt)
	}
	if u := r.Tokens; u != nil {
		measured("tokens", fmt.Sprintf("%s in, %s out, %s cached",
			formatTokens(int(u.Input+u.CacheWrite)), formatTokens(int(u.Output)), formatTokens(int(u.CacheRead))), r.MeasuredAt)
		if r.Measured < r.Turns {
			out = append(out, t.Muted.Render(fmt.Sprintf("  from %d of %d turns", r.Measured, r.Turns)))
		}
	}
	if r.Context > 0 {
		v := formatTokens(r.Context)
		if r.Window > 0 {
			v += fmt.Sprintf(" of %s (%d%%)", formatTokens(r.Window), r.Context*100/r.Window)
		}
		measured("context", v, r.ContextAt)
	}
	if n := len(r.Calls); n > 0 {
		strip := t.Title.Render(t.activity(r.Calls, activityCells))
		if span := r.Calls[n-1].Sub(r.Calls[0]); span >= time.Second {
			strip += t.Muted.Render(" " + formatAge(span))
		}
		measured("activity", strip, r.Calls[n-1])
	}
	if r.Model != "" {
		field("model", clean(r.Model))
	}
	if r.Effort != "" {
		field("effort", clean(r.Effort))
	}
	if r.Refused != nil {
		v := fmt.Sprint(*r.Refused)
		if *r.Refused > 0 {
			v = t.Alarm.Render(v)
		}
		field("refused commands", v)
	}
	if claimed {
		field("wakes", fmt.Sprint(r.Wakes))
	}
	return out
}

const (
	activityCells = 16
	maxFiles      = 8
)

// activity is a strip of cells over the time from the first call to the last, each as high
// as its share of the busiest one. calls is not empty and is oldest first.
func (t Theme) activity(calls []time.Time, cells int) string {
	levels := []rune(" \u2581\u2582\u2583\u2584\u2585\u2586\u2587\u2588")
	if t.Glyphs.Name == "plain" {
		levels = []rune(".:-=+*#")
	}
	first := calls[0]
	span := calls[len(calls)-1].Sub(first)
	if span <= 0 {
		cells = 1
	}
	counts := make([]int, cells)
	for _, c := range calls {
		i := 0
		if span > 0 {
			i = min(cells-1, max(0, int(float64(c.Sub(first))/float64(span)*float64(cells))))
		}
		counts[i]++
	}
	busiest := slices.Max(counts)
	var s strings.Builder
	for _, n := range counts {
		// Rounded up, so a cell with one call never looks like a cell with none.
		s.WriteRune(levels[(n*(len(levels)-1)+busiest-1)/max(1, busiest)])
	}
	return s.String()
}

// files is a line for each of the most changed files: the path, cut from its start so the
// name stays, and the lines added and removed.
func (m Model) files(edits []view.FileEdit, w int) []string {
	t := m.theme
	var out []string
	for _, f := range edits[:min(len(edits), maxFiles)] {
		added, removed := fmt.Sprintf("+%d", f.Added), fmt.Sprintf("-%d", f.Removed)
		room := max(1, w-len(added)-len(removed)-2)
		path := clean(f.Path)
		if n := ansi.StringWidth(path); n > room {
			path = ansi.TruncateLeft(path, n-room+ansi.StringWidth(t.Glyphs.Ellipsis), t.Glyphs.Ellipsis)
		}
		out = append(out, padTo(path, room, "")+" "+t.Good.Render(added)+" "+t.Alarm.Render(removed))
	}
	if more := len(edits) - maxFiles; more > 0 {
		out = append(out, t.Muted.Render(fmt.Sprintf("%d more", more)))
	}
	return out
}
