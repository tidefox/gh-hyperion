package tui

import (
	"fmt"
	"math"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The top line (docs/ui-design.md, "The window"): the project, the views, each quota window
// with a mark at even pace, the lanes in use, the base branch's CI and how many items need the
// operator. What is not known is left out, never guessed, and an old reading shows its age.
//
// The quota is read from the pools, not the View: the View is rebuilt only when a state file
// changes, so a reading's age in it stands still.

type quotaState struct {
	pools []PacePool
	read  time.Time // when pools was read
	busy  bool
}

type quotaMsg struct {
	at    time.Time
	pools []PacePool
	err   error
}

func (m Model) readQuota() tea.Cmd {
	read, now := m.pools, m.now
	if read == nil {
		return nil
	}
	return func() tea.Msg {
		at := now()
		pools, err := read(at)
		return quotaMsg{at: at, pools: pools, err: err}
	}
}

// pollQuota is readQuota on the clock's tick.
func (m *Model) pollQuota() tea.Cmd {
	if m.quota.busy || m.now().Sub(m.quota.read) < paceEvery {
		return nil
	}
	cmd := m.readQuota()
	m.quota.busy = cmd != nil
	return cmd
}

func (m *Model) takeQuota(msg quotaMsg) {
	m.quota = quotaState{pools: msg.pools, read: msg.at}
	if msg.err != nil {
		m.quota.pools = nil // old figures are not shown as the present ones
	}
}

// topFit is what the top line gives up, step by step, to fit a narrow terminal. The mark at
// even pace and the count of what needs the operator are never among it.
type topFit struct {
	cells                     int // of a quota bar
	sep                       int
	age, otherViews, projects bool
}

var topFits = func() []topFit {
	f := topFit{cells: 10, sep: 2, age: true, otherViews: true, projects: true}
	out := []topFit{f}
	for _, less := range []func(){
		func() { f.cells = 5 },
		func() { f.age = false },
		func() { f.sep = 1 },
		func() { f.cells = 4 },
		func() { f.otherViews = false },
		func() { f.projects = false },
	} {
		less()
		out = append(out, f)
	}
	return out
}()

func (m Model) topLine() string {
	t := m.theme
	var left, right string
	for _, f := range topFits {
		left, right = m.topParts(f)
		if ansi.StringWidth(left)+ansi.StringWidth(right) < m.w {
			break
		}
	}
	if right == "" {
		return padTo(left, m.w, t.Glyphs.Ellipsis)
	}
	room := max(0, m.w-ansi.StringWidth(right))
	return padTo(padTo(left, max(0, room-1), t.Glyphs.Ellipsis)+" "+right, m.w, t.Glyphs.Ellipsis)
}

// topParts is the top line's left side and, flush right, the count of what needs the operator.
func (m Model) topParts(f topFit) (left, right string) {
	t := m.theme
	var parts []string
	add := func(s string) {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if !m.haveV {
		add(t.Title.Render("hyp ui"))
	} else {
		if f.projects {
			add(t.Title.Render(clean(m.v.Project)))
		}
		add(m.viewNames(f.otherViews))
	}
	// Warnings come first: the end of the line is what a narrow terminal cuts.
	if m.err != nil {
		add(t.Alarm.Render("reload: " + m.err.Error()))
	}
	if m.haveV {
		switch {
		case m.v.Foreman.Halted != nil:
			add(t.Alarm.Render(t.Glyphs.Alarm + " foreman halted"))
		case m.v.Foreman.Paused != nil:
			add(t.Warn.Render("foreman paused"))
		}
		note, old := m.snapshotNote()
		if old {
			add(note)
		}
		for _, q := range m.quotaParts(f.cells) {
			add(q)
		}
		if m.v.Snapshot.Present {
			add(plural(len(m.v.Lanes), "lane", "lanes"))
			add(m.ciPart())
			switch n := len(m.needsYou()); n {
			case 0:
				right = t.Muted.Render("0 need you")
			default:
				right = t.NeedsYou.Render(t.Glyphs.NeedsYou + " " + plural(n, "needs you", "need you"))
			}
		}
		if !old && f.age {
			add(note)
		}
	}
	return strings.Join(parts, strings.Repeat(" ", f.sep)), right
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// viewNames names the views that are built, the one on screen in brackets.
func (m Model) viewNames(others bool) string {
	t := m.theme
	var out []string
	for _, v := range []struct {
		name string
		on   bool
	}{
		{"Lanes", !m.board && !m.trends.open}, {"Board", m.board}, {"Telemetry", m.trends.open},
	} {
		switch {
		case v.on:
			out = append(out, t.Title.Render("["+v.name+"]"))
		case others:
			out = append(out, t.Muted.Render(v.name))
		}
	}
	return strings.Join(out, " ")
}

// snapshotNote says how old the GitHub facts on screen are (ADR 0027, rule 2); old when the
// snapshot is past the stale limit or there is none.
func (m Model) snapshotNote() (note string, old bool) {
	t, s := m.theme, m.v.Snapshot
	if !s.Present {
		return t.Warn.Render(t.Glyphs.Stale + " no snapshot: the foreman has not run"), true
	}
	age := s.Age
	if !s.Taken.IsZero() {
		age = m.now().Sub(s.Taken)
	}
	if s.Stale || age > view.DefaultStaleAfter {
		return t.Warn.Render(t.Glyphs.Stale + " stale: snapshot " + formatAge(age) + " old"), true
	}
	return t.Muted.Render("snapshot " + formatAge(age) + " old"), false
}

// quotaParts is each quota window whose use is known: a bar with a mark at even pace, the
// share used and, for an old reading, its age.
func (m Model) quotaParts(cells int) []string {
	t, now := m.theme, m.now()
	var out []string
	for _, p := range m.quota.pools {
		name := ""
		if len(m.quota.pools) > 1 {
			name = clean(p.Name) + " "
		}
		for _, r := range p.Readings {
			// No reading, or one of a window since reset, says nothing about the use now.
			if r.Missing || r.ResetPassed || r.ResetsAt.IsZero() || !now.Before(r.ResetsAt) {
				continue
			}
			label := "wk"
			if r.Short {
				label = "5h"
			}
			s := name + label + " "
			if r.Period > 0 {
				even := 1 - float64(r.ResetsAt.Sub(now))/float64(r.Period)
				s += t.quotaBar(cells, r.Used, even) + " "
			}
			s += fmt.Sprintf("%.0f%%", r.Used*100)
			age := r.Age + max(0, now.Sub(m.quota.read))
			if r.Stale || p.MaxAge > 0 && age > p.MaxAge {
				s += t.Warn.Render(" " + formatAge(age) + " old")
			}
			out = append(out, s)
		}
	}
	return out
}

// quotaBar is used of cells filled, with the mark of even pace (the share of the window that
// has passed) over one of them.
func (t Theme) quotaBar(cells int, used, even float64) string {
	full := max(0, min(int(math.Round(used*float64(cells))), cells))
	mark := max(0, min(int(even*float64(cells)), cells-1))
	var s strings.Builder
	for i := range cells {
		switch {
		case i == mark:
			s.WriteString(t.Key.Render(t.Glyphs.Pace))
		case i < full:
			s.WriteString(t.Title.Render(t.Glyphs.BarFull))
		default:
			s.WriteString(t.Muted.Render(t.Glyphs.BarEmpty))
		}
	}
	return s.String()
}

// ciPart is the base branch's CI as the snapshot last saw it, "" when unknown.
func (m Model) ciPart() string {
	t, c := m.theme, m.v.BaseCI
	var s string
	switch c.Verdict {
	case foreman.BaseCIPassing:
		s = t.Good.Render(t.Glyphs.Pass)
	case foreman.BaseCIFailing:
		s = t.Alarm.Render(t.Glyphs.Fail)
	case foreman.BaseCIPending:
		s = t.Muted.Render(t.Glyphs.Pending)
	default:
		return ""
	}
	s = orElse(clean(c.Branch), "base") + " " + s
	if !c.Seen.IsZero() {
		if age := m.now().Sub(c.Seen); age > view.DefaultStaleAfter {
			s += t.Warn.Render(" " + formatAge(age) + " old")
		}
	}
	return s
}
