package tui

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The foreman (docs/ui-design.md, "Foreman"): its state on the top line, and behind `f` a panel
// with how it was started, why it last claimed nothing and its log. The foreman is a process of
// its own: the UI starts and stops it by `hyp foreman start` and `stop`, each on a yes (ADR
// 0027, rule 3), and quitting the UI leaves it running. With a Restarter, one that ends without
// a stop while the UI is open is started again with no yes (ADR 0037).

// Restarter starts again a foreman that ended without a stop. Its calls are never concurrent.
type Restarter interface {
	// Restart starts it; an error that is ErrNotRestarted says it is not to be.
	Restart() error
	// Why is why the last one ended.
	Why() string
}

// ErrNotRestarted is a Restarter refusing: what wraps it says why, where there is something to say.
var ErrNotRestarted = errors.New("not restarted")

// maxRestarts is how many restarts are tried while the UI is open.
const maxRestarts = 3

type restartState struct {
	by    Restarter
	seen  bool      // a first state of the foreman has been read
	done  time.Time // the start of the ended run that is dealt with
	tries int
	busy  bool
	note  string // for the panel
}

type restartMsg struct {
	since time.Time // of the ended run
	err   error
	spent bool // no restart was left, and why says why it ended
	why   string
}

// restartForeman is the restart the View just read asks for, or nil. A run that had ended at
// the first read is left as it is.
func (m *Model) restartForeman() tea.Cmd {
	r, s := m.v.Foreman.Run, &m.restart
	if s.by == nil || r.State == "" {
		return nil
	}
	if !s.seen {
		s.seen = true
		if r.State == view.ForemanEnded {
			s.done = r.Since
		}
		return nil
	}
	if r.State != view.ForemanEnded {
		s.note = ""
		return nil
	}
	if s.busy || r.Since.Equal(s.done) {
		return nil
	}
	s.busy = true
	by, since, spent := s.by, r.Since, s.tries >= maxRestarts
	return func() tea.Msg {
		if spent {
			return restartMsg{since: since, spent: true, why: by.Why()}
		}
		return restartMsg{since: since, err: by.Restart()}
	}
}

// tookRestart takes a restart's answer. One that did not start is tried again at the next read.
func (m *Model) tookRestart(msg restartMsg) {
	s := &m.restart
	s.busy = false
	switch {
	case msg.spent:
		s.done = msg.since
		s.note = fmt.Sprintf("It ended again after %d restarts, and is not restarted: %s", maxRestarts, msg.why)
	case errors.Is(msg.err, ErrNotRestarted):
		s.done = msg.since
		if msg.err != ErrNotRestarted {
			s.note = msg.err.Error()
		}
	case msg.err != nil:
		s.tries++
		s.note = "A restart failed: " + msg.err.Error()
		if s.tries >= maxRestarts {
			s.done = msg.since
			s.note = fmt.Sprintf("It is not restarted after %d restarts. The last failed: %s", maxRestarts, msg.err)
		}
	default:
		s.tries++
		s.done, s.note, m.startFailed = msg.since, "", ""
	}
}

const (
	foremanStartAct = "foreman start"
	foremanStopAct  = "foreman stop"
)

type foremanPanel struct {
	open bool
	// bottom is the last log line on screen while scrolled up; empty follows the log.
	bottom string
}

// foremanPart is the foreman's state for the top line, nil when it is not known.
func (m Model) foremanPart(short bool) []seg {
	t, r := m.theme, m.v.Foreman.Run
	name := "foreman "
	if short {
		name = "fm "
	}
	age := ""
	if !r.Since.IsZero() {
		age = " " + formatAge(m.now().Sub(r.Since))
	}
	switch r.State {
	case view.ForemanRunning:
		return []seg{t.second(name + "running" + age)}
	case view.ForemanStopped:
		if r.Since.IsZero() {
			return []seg{t.bold(name + "not running")}
		}
		return []seg{t.bold(name + "stopped" + age)}
	case view.ForemanEnded:
		// Nothing says when it ended: the age is of its start.
		if short {
			return []seg{t.red(t.Glyphs.Fail + " " + name + "ended" + age)}
		}
		return []seg{t.red(t.Glyphs.Fail + " " + name + "ended without a stop, started" + age + " ago")}
	}
	return nil
}

// foremanArgs is the command that stops a running foreman, and else starts one.
func (m Model) foremanArgs() (name string, args []string) {
	if m.v.Foreman.Run.State == view.ForemanRunning {
		return foremanStopAct, actNamed(foremanStopAct).args(m.dir, "", "")
	}
	return foremanStartAct, actNamed(foremanStartAct).args(m.dir, "", "")
}

// tookForeman keeps why the last start failed, for the panel; in memory only.
func (m *Model) tookForeman(msg actMsg) {
	if m.palette.act.name != foremanStartAct {
		return
	}
	m.startFailed = ""
	if msg.err != nil {
		m.startFailed = orElse(strings.TrimSpace(msg.out), msg.err.Error())
	}
}

// quitNote is what is said after the UI has gone, "" when no foreman runs.
func quitNote(m Model) string {
	r := m.v.Foreman.Run
	if r.State != view.ForemanRunning {
		return ""
	}
	return fmt.Sprintf("The foreman is still running (pid %d). To stop it: %s",
		r.PID, commandLine(actNamed(foremanStopAct).args(m.dir, "", "")))
}

// foremanView is the panel as a pane.
type foremanView struct{}

func (foremanView) own(m Model) []binding {
	key := []string{"s"}
	return []binding{
		{actResume, []string{"r"}, "r"},
		{actPower, key, "s"},
		{actBack, []string{"f"}, ""},
	}
}

func (foremanView) does(m Model, a action) string {
	switch a {
	case actResume:
		if m.v.Foreman.Paused == nil && m.v.Foreman.Halted == nil {
			return ""
		}
		return "resume"
	case actPower:
		if !m.haveV || m.v.Foreman.Run.State == "" {
			return ""
		}
		if m.v.Foreman.Run.State == view.ForemanRunning {
			return "stop"
		}
		return "start"
	case actBack:
		return "back"
	case actMove:
		return "scroll the log"
	case actPage:
		return "page"
	case actTop:
		return "oldest"
	case actBottom:
		return "follow"
	}
	return ""
}

func (foremanView) hinted(Model) []named {
	return []named{{act: actResume}, {act: actPower}, {act: actBack}, {act: actMove}, {act: actCommands}}
}

func (foremanView) run(m *Model, a action, key string) tea.Cmd {
	d := 1
	if back1(key) {
		d = -1
	}
	switch a {
	case actResume:
		resume := actNamed("resume")
		m.palette = palette{step: paletteConfirm, act: resume, args: resume.args(m.dir, "", "")}
	case actPower:
		name, args := m.foremanArgs()
		m.palette = palette{step: paletteConfirm, act: actNamed(name), args: args}
	case actBack:
		m.fm = foremanPanel{}
		m.reveal()
	case actMove:
		m.scrollForeman(d)
	case actPage:
		m.scrollForeman(d * m.listHeight())
	case actTop:
		m.scrollForeman(-len(m.v.Foreman.Run.Log))
	case actBottom:
		m.fm.bottom = ""
	}
	return nil
}

func (foremanView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd {
	switch msg.Mouse().Button {
	case tea.MouseWheelUp:
		m.scrollForeman(-1)
	case tea.MouseWheelDown:
		m.scrollForeman(1)
	}
	return nil
}

// logEnd is the lines of the log up to the one at the bottom of the panel.
func (m Model) logEnd() int {
	log := m.v.Foreman.Run.Log
	if m.fm.bottom == "" {
		return len(log)
	}
	for i := len(log) - 1; i >= 0; i-- {
		if log[i] == m.fm.bottom {
			return i + 1
		}
	}
	return min(1, len(log)) // it has left the part that is read: the oldest
}

func (m *Model) scrollForeman(d int) {
	log := m.v.Foreman.Run.Log
	// Never so far up that the panel has empty lines under the oldest.
	first, room := 0, max(1, m.listHeight()-len(m.foremanHead()))
	for rows := 0; first < len(log); first++ {
		if rows += len(m.logRows(log[first])); rows >= room {
			break
		}
	}
	end := max(min(first+1, len(log)), min(m.logEnd()+d, len(log)))
	m.fm.bottom = ""
	if end > 0 && end < len(log) {
		m.fm.bottom = log[end-1]
	}
}

func (m Model) foremanRow(left ...seg) string {
	return m.theme.inset(max(1, m.w-2), 2, m.theme.Colours.Panel, left, nil)
}

// logRows is one line of the log as drawn: the day is left out of its time.
func (m Model) logRows(line string) []string {
	at := ""
	if stamp, rest, ok := strings.Cut(line, " foreman: "); ok {
		if _, clock, ok := strings.Cut(stamp, "T"); ok {
			at, line = clean(strings.TrimSuffix(clock, "Z"))+"  ", rest
		}
	}
	var out []string
	for _, l := range wrapText(at+clean(line), max(1, m.w-6)) {
		out = append(out, m.foremanRow(m.theme.second(l)))
	}
	return out
}

// foremanHead is the panel above the log.
func (m Model) foremanHead() []string {
	t, r := m.theme, m.v.Foreman.Run
	var out []string
	add := func(left ...seg) { out = append(out, m.foremanRow(left...)) }
	wrap := func(style func(string) seg, s string) {
		for _, l := range wrapText(clean(s), max(1, m.w-6)) {
			add(style(l))
		}
	}
	if m.boxPadded() {
		add()
	}
	add(t.head("Foreman"), t.dim("   claims items and watches lanes"))
	state := m.foremanPart(false)
	if state == nil {
		add(t.bold("state not known"))
		return out
	}
	if r.State == view.ForemanRunning {
		state = append(state, t.dim(fmt.Sprintf("   pid %d", r.PID)))
	}
	add(state...)
	if !r.Since.IsZero() {
		width := "not known"
		if r.MaxLanes > 0 {
			width = plural(r.MaxLanes, "lane", "lanes") + " wide"
		}
		wrap(t.second, fmt.Sprintf("model %s · effort %s · %s",
			orElse(r.Model, "default"), orElse(r.Effort, "default"), width))
	}
	if h := m.v.Foreman.Halted; h != nil {
		wrap(t.red, "halted: "+orElse(h.Reason, "no reason given"))
	}
	if p := m.v.Foreman.Paused; p != nil {
		wrap(t.bold, "paused: "+orElse(p.Reason, "no reason given"))
	}
	if c := m.v.Foreman.Refused; c != nil {
		wrap(t.bold, "claims wait: "+c.String())
		wrap(t.second, "Checked "+formatAge(m.now().Sub(c.CheckedAt))+" ago")
	}
	if why := m.v.Foreman.RefusedUnread; why != "" {
		wrap(t.red, "Cannot read whether claims wait: "+why)
	}
	if n := r.NoClaim; n != nil {
		ago := ""
		if !n.Time.IsZero() {
			ago = " " + formatAge(m.now().Sub(n.Time)) + " ago"
		}
		wrap(t.bold, "Last claimed nothing"+ago+": "+n.Reason)
	} else {
		add(t.dim("The log of this run has no reason for claiming nothing."))
	}
	if m.startFailed != "" && r.State != view.ForemanRunning {
		wrap(t.red, "The last start failed: "+m.startFailed)
	}
	if m.restart.note != "" && r.State != view.ForemanRunning {
		wrap(t.red, m.restart.note)
	}
	add()
	title := "Log"
	if m.fm.bottom != "" {
		title += " · scrolled up, " + strconv.Itoa(len(r.Log)-m.logEnd()) + " lines below"
	}
	add(t.sub(title))
	return out
}

func (foremanView) lines(m Model, _ int) []string {
	out := m.foremanHead()
	log := m.v.Foreman.Run.Log[:m.logEnd()]
	if len(log) == 0 {
		return append(out, m.foremanRow(m.theme.dim("no log yet")))
	}
	room := max(1, m.listHeight()-len(out))
	var rows []string
	for i := len(log) - 1; i >= 0 && len(rows) < room; i-- {
		rows = slices.Concat(m.logRows(log[i]), rows)
	}
	return append(out, rows[max(0, len(rows)-room):]...)
}
