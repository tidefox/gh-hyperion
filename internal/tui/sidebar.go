package tui

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The context sidebar draws the facts of whatever is selected and holds no controls (ADR 0027,
// "Context sidebar"). Beside the list or the board it is on screen unless the operator hides it
// with `s`; on a terminal narrower than foldBelow it is folded away and `s` (or Tab) shows it
// in place of the main view.
//
// A pull request and an issue are drawn as OSC 8 hyperlinks, so a terminal that supports them
// opens the page in the browser on a click (with the terminal's modifier key, since the UI
// reports the mouse itself).

// sidebarOn says whether the sidebar takes room beside the main view: a wide layout the operator
// has not hidden.
func (m Model) sidebarOn() bool { return !m.folded() && !m.sideOff }

// SidebarVisible says whether the context sidebar is on screen: beside the main view unless
// the operator hid it, or, on a narrow terminal, in place of it after `s` or Tab.
func (m Model) SidebarVisible() bool {
	if m.folded() {
		return m.detail
	}
	return !m.sideOff
}

// toggleSidebar shows or hides the sidebar: on a narrow terminal it swaps with the main view,
// on a wide one it gives the main view the whole width.
func (m *Model) toggleSidebar() {
	if m.folded() {
		m.detail = !m.detail
	} else {
		m.sideOff = !m.sideOff
	}
	m.reveal()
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

// sidebar draws the context of the selection at width w: no controls, only facts.
func (m Model) sidebar(w int) []string {
	t := m.theme
	var out []string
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
	out = append(out, "")
	if it, ok := m.Selected(); ok {
		out = append(out, t.Group.Render(orElse(it.Ref, it.ID)), it.Title, "")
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
		for _, l := range m.v.Lanes {
			if l.Item != it.ID {
				continue
			}
			out = append(out, "", t.Group.Render("lane "+l.Slot))
			field("state", l.State)
			field("harness", l.Harness)
			field("model", l.Model)
			if l.Heartbeat != nil {
				field("beat", formatAge(m.now().Sub(l.Heartbeat.Time))+" ago")
			}
			if l.Last != nil {
				field("last", l.Last.Kind+" "+formatAge(m.now().Sub(l.Last.Time))+" ago")
			}
			if l.Parked != nil {
				field("parked", "usage limit")
			}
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
		// The short facts come before the contract: it is the longest, so it is what a short
		// terminal cuts.
		if u := it.Usage; u != nil {
			out = append(out, "", t.Group.Render("usage"))
			field("tokens", fmt.Sprintf("%s in, %s out, %s cached",
				formatTokens(u.Input+u.CacheWrite), formatTokens(u.Output), formatTokens(u.CacheRead)))
			if u.CostUSD > 0 {
				field("cost", fmt.Sprintf("$%.2f", u.CostUSD))
			}
		}
		if len(it.Proof) > 0 {
			out = append(out, "", t.Group.Render("proof"))
			for _, p := range it.Proof {
				out = append(out, wrapped("- ", strings.TrimPrefix(p, "hyperion: proof: "), w-1)...)
			}
		}
		if c := it.Contract; c != nil {
			out = append(out, "", t.Group.Render("contract"))
			list := func(k string, items []string) {
				if len(items) == 0 {
					return
				}
				out = append(out, t.Muted.Render(k))
				for _, s := range items {
					out = append(out, wrapped("- ", s, w-1)...)
				}
			}
			list("acceptance", c.Acceptance)
			list("paths", c.Paths)
			if c.DoneWhen != "" {
				out = append(out, t.Muted.Render("done when"))
				out = append(out, wrapped("  ", c.DoneWhen, w-1)...)
			}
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
