package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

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

// topFit is what the top line gives up, step by step, to fit a narrow terminal. The count of
// what needs the operator is never among it, and neither is a warning.
type topFit struct {
	short, long int // the cells of the 5-hour and the weekly bar
	gap         int // between two facts
	facts       bool
	project     bool
	one         bool // of the views only the one on screen is named, and the snapshot's age is short
	brief       bool // the counts of what needs the operator are marks and numbers
}

var topFits = []topFit{
	{short: 8, long: 12, gap: 4, facts: true, project: true},
	{short: 5, long: 8, gap: 3, facts: true, project: true},
	{short: 4, long: 6, gap: 2, facts: true, project: true},
	{project: true},
	{},
	{one: true},
	{one: true, brief: true},
}

func (m Model) topLine() string {
	left, right := m.topFitted()
	return m.theme.line(m.w, m.theme.Colours.Panel, left, right)
}

// topFitted is the top line's parts at the first fit that the terminal holds, else at the last.
func (m Model) topFitted() (left, right []seg) { return m.topParts(m.topFit()) }

func (m Model) topFit() topFit {
	for _, f := range topFits {
		if left, right := m.topParts(f); segsWidth(left)+segsWidth(right) < m.w {
			return f
		}
	}
	return topFits[len(topFits)-1]
}

// topClick takes a click on the top line: a view's name opens that view, and the count of what
// needs the operator does what n does. What is under the pointer is worked out from the parts
// the line is drawn from, so a name or a count that is no longer drawn takes no click.
func (m *Model) topClick(at tea.Mouse) tea.Cmd {
	if at.Button != tea.MouseLeft || m.overlay() != nil || !m.haveV {
		return nil
	}
	left, _ := m.topFitted()
	// The counts are flush right, with one empty cell after them.
	if m.v.Snapshot.Present {
		if end := m.w - 1; at.X < end && at.X >= end-segsWidth(m.needParts(m.topFit().brief)) {
			return m.openNeeding()
		}
	}
	x := 0
	for i, s := range left {
		// The first two parts are the program's and the project's names.
		if i >= 2 && at.X >= x && at.X < x+s.width() {
			switch strings.Trim(s.s, " []") {
			case "Map":
				m.showMap()
			case "Lanes":
				m.showLanes()
			case "Board":
				m.showBoard()
			case "Telemetry":
				m.showTrends()
			case "Settings":
				return m.showSettings()
			}
			return nil
		}
		x += s.width()
	}
	return nil
}

// showMap, showLanes, showBoard, showTrends and showSettings open a view by its name. Unlike b and T they never
// toggle: the view already on screen stays. A text box gives up the keys and keeps its text;
// syncNote does that for the note box.
func (m *Model) showLanes() {
	m.detail = false // telemetry swapped in is over the view asked for
	switch {
	case m.chart.on && !m.talk.focus: // beside the conductor's conversation it is on screen
		m.closeMap()
	case m.trends.open:
		m.closeTrends()
	case m.set.open:
		m.closeSettings()
	case m.board:
		window{}.run(m, actBoard, "")
	}
}

func (m *Model) showMap() {
	m.detail = false
	if !m.onMap() || m.entered() {
		m.bd.typing = false
		m.openMap()
	}
}

// showBoard also leaves a conversation entered on the board, which covers it.
func (m *Model) showBoard() {
	m.detail = false
	switch {
	case !m.board:
		m.bd.typing = false
		window{}.run(m, actBoard, "")
	case m.entered():
		m.leaveStream()
	}
}

func (m *Model) showTrends() {
	m.detail = false
	if !m.trends.open {
		m.bd.typing = false
		m.openTrends()
	}
}

func (m *Model) showSettings() tea.Cmd {
	m.detail = false
	if m.set.open {
		return nil
	}
	m.bd.typing = false
	return m.openSettings()
}

// openNeeding is n: the next item that needs the operator. With none, what the count holds is
// the conductor's cards, and it opens a conversation that has one, the one last on screen first.
func (m *Model) openNeeding() tea.Cmd {
	if len(m.needing()) > 0 {
		m.bd.typing = false
		m.nextNeedsYou()
		return nil
	}
	if m.talk.cur.open() == nil {
		for _, t := range m.talk.byID {
			if t.open() != nil {
				m.talk.cur = t
				break
			}
		}
	}
	return m.openConductor()
}

// topParts is the top line's left side and, flush right, the facts and the count of what needs
// the operator.
func (m Model) topParts(f topFit) (left, right []seg) {
	t := m.theme
	left = []seg{t.head(" hyperion")}
	if m.haveV {
		if f.project {
			left = append(left, t.bold("  "+clean(m.v.Project)+"    "))
		} else {
			left = append(left, t.second("  "))
		}
		left = append(left, m.viewNames(f.one)...)
	}
	warn := func(s seg) { left = append(left, t.text("  "), s) }
	// Warnings come first: they are never given up.
	if m.err != nil {
		warn(t.red("reload: " + clean(m.err.Error())))
	}
	if !m.haveV {
		return left, nil
	}
	// Whether the foreman runs is on every view, and is never given up.
	if s := m.foremanPart(!f.facts); s != nil {
		warn(s[0])
	}
	switch {
	case m.v.Foreman.Halted != nil:
		warn(t.red(t.Glyphs.Fail + " foreman halted"))
	case m.v.Foreman.Paused != nil:
		warn(t.bold("foreman paused"))
	}
	switch {
	case m.v.Foreman.Refused != nil:
		warn(t.bold("claims wait"))
	case m.v.Foreman.RefusedUnread != "":
		warn(t.bold("claims wait not known"))
	}
	note, old := m.snapshotNote()
	if f.one {
		note = strings.TrimPrefix(note, "stale: ")
	}
	if old {
		warn(t.bold(note))
	}
	var facts [][]seg
	if f.facts {
		facts = m.quotaParts(f)
		if m.v.Snapshot.Present {
			facts = append(facts, []seg{t.text(m.lanesPart()), t.text("  ")})
			if ci := m.ciPart(); ci != nil {
				last := &facts[len(facts)-1]
				*last = append(append(*last, t.text(" ")), append(ci, t.text("  "))...)
			}
		}
	}
	for i, p := range facts {
		if i > 0 {
			right = append(right, t.text(strings.Repeat(" ", f.gap)))
		}
		right = append(right, p...)
	}
	if m.v.Snapshot.Present {
		if need := m.needParts(f.brief); need != nil {
			right = append(right, need...)
		} else {
			right = append(right, t.dim("nothing needs you"))
		}
		right = append(right, t.text(" "))
	}
	return left, right
}

// needParts counts what waits on the operator, nil when nothing does: the blocked items on a filled
// chip, and beside it what is to review, the conductor's open cards among it.
func (m Model) needParts(brief bool) []seg {
	t := m.theme
	blocked, review := m.needs(m.needing())
	for _, c := range m.talk.byID {
		if c.open() != nil {
			review++
		}
	}
	count := func(n need, of int) string {
		s := t.needMark(n).s + " " + strconv.Itoa(of)
		if !brief {
			s += " " + strings.ToLower(n.word())
		}
		return s
	}
	var out []seg
	if blocked > 0 {
		out = append(out, t.chip(count(needBlocked, blocked), true))
	}
	if review > 0 {
		if out != nil {
			out = append(out, t.text("  "))
		}
		out = append(out, t.orange(count(needReview, review)).strong())
	}
	return out
}

// lanesPart is the lanes in use, of how many when that is known.
func (m Model) lanesPart() string {
	n := len(m.v.Lanes)
	if m.slots > 0 {
		return fmt.Sprintf("%d/%d lanes", n, m.slots)
	}
	return plural(n, "lane", "lanes")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// viewNames names the views, the one on screen on its own surface; that one alone when one is set.
func (m Model) viewNames(one bool) []seg {
	t := m.theme
	var out []seg
	for i, v := range []struct {
		name string
		on   bool
	}{
		{"Map", m.onMap()}, {"Lanes", !m.board && !m.trends.open && !m.set.open && !m.onMap()}, {"Board", m.board}, {"Telemetry", m.trends.open},
		{"Settings", m.set.open},
	} {
		if one && !v.on {
			continue
		}
		if i > 0 && !one {
			out = append(out, t.second(" "))
		}
		if v.on {
			out = append(out, t.chip(v.name, false).strong())
		} else {
			out = append(out, t.second(" "+v.name+" "))
		}
	}
	return out
}

// snapshotNote says how old the GitHub facts on screen are (ADR 0027, rule 2); old when the
// snapshot is past the stale limit or there is none.
func (m Model) snapshotNote() (note string, old bool) {
	s := m.v.Snapshot
	if !s.Present {
		return "no snapshot: the foreman has not run", true
	}
	age := s.Age
	if !s.Taken.IsZero() {
		age = m.now().Sub(s.Taken)
	}
	if s.Stale || age > view.DefaultStaleAfter {
		return "stale: snapshot " + formatAge(age) + " old", true
	}
	return "snapshot " + formatAge(age) + " old", false
}

// quotaParts is each quota window whose use is known: a bar, the weekly one with a mark where an
// even pace to the pool's target would be now, the share used and, for an old reading, its age.
func (m Model) quotaParts(f topFit) [][]seg {
	t, now := m.theme, m.now()
	var out [][]seg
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
			label, cells, mark := "week", f.long, -1.0
			if r.Short {
				label, cells = "5h", f.short
			} else if r.Period > 0 {
				mark = 1 - float64(r.ResetsAt.Sub(now))/float64(r.Period)
				if p.Target > 0 {
					mark *= p.Target
				}
			}
			part := []seg{t.second(name + label + " ")}
			part = append(part, t.meter(cells, r.Used, t.level(r.Used), mark)...)
			part = append(part, t.levelText(r.Used, fmt.Sprintf(" %.0f%%", r.Used*100)))
			age := r.Age + max(0, now.Sub(m.quota.read))
			if r.Stale || p.MaxAge > 0 && age > p.MaxAge {
				part = append(part, t.bold(" "+formatAge(age)+" old"))
			}
			out = append(out, part)
		}
	}
	return out
}

// ciPart is the base branch's CI as the snapshot last saw it, nil when unknown.
func (m Model) ciPart() []seg {
	t, c := m.theme, m.v.BaseCI
	name := t.Glyphs.Cloud + " " + orElse(clean(c.Branch), "base") + " "
	var out []seg
	switch c.Verdict {
	case foreman.BaseCIPassing:
		out = []seg{t.green(name + t.Glyphs.Pass)}
	case foreman.BaseCIFailing:
		out = []seg{t.red(name + t.Glyphs.Fail)}
	case foreman.BaseCIPending:
		out = []seg{t.cloud(name + t.Glyphs.Pending)}
	default:
		return nil
	}
	if !c.Seen.IsZero() {
		if age := m.now().Sub(c.Seen); age > view.DefaultStaleAfter {
			out = append(out, t.bold(" "+formatAge(age)+" old"))
		}
	}
	return out
}
