// Package tui is the terminal UI over the state directory (docs/adr/0027-terminal-ui.md): a
// Bubbletea model that draws internal/view's read model and changes nothing itself: the
// operator's acts are `hyp` commands it runs (palette.go). The screen is one window of one to
// three columns (window.go), and each view is a pane drawn from its own file (keys.go).
//
// The model is a plain value that takes messages (keys, mouse, a new View) and draws a
// screen, so a test drives it without a terminal. Only Run starts a program. Nothing outside
// cmd/gh-hyperion imports this package, so a build of the rest of the binary carries none of
// its dependencies (ADR 0027, "The first UI dependency").
package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/tidefox/gh-hyperion/internal/usage"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// DefaultInterval is how often the model looks for new state when Options.Interval is zero.
const DefaultInterval = time.Second

// Source gives the model its View. *view.Loader is one.
type Source interface {
	// Reload returns the current View; changed is false when it is the one last returned.
	Reload() (v view.View, changed bool, err error)
}

// Options is what a Model is made from.
type Options struct {
	Source   Source
	Theme    Theme
	Interval time.Duration    // DefaultInterval when zero
	Now      func() time.Time // time.Now when nil
	// Lanes opens a lane's output (LaneLogs); with none, no lane's stream can be opened.
	Lanes func(item string) (*LaneLog, error)
	Dir   string // the project directory the acts run in; "." when empty
	Exec  Exec   // runs an act's hyp command; this binary when nil
	// Pace reads the pools for the top line and the pacing panel (PaceReader).
	Pace func(now time.Time) ([]PacePool, error)
	// Settings reads the host settings and the project's policy for the Settings view; with
	// none that view says they cannot be read.
	Settings func() (SettingsData, error)
	// Providers lists every provider's quotas for the pacing panel (ProviderReader).
	Providers func() ([]usage.ProviderRow, error)
	// ConfigDir is the host's config directory, where what the operator has opened is kept
	// (seen.go); with none it is kept in memory only.
	ConfigDir string
	// Talk is the conductor (talk.go). It is nil while [lab] conversation is off.
	Talk Talker
	// Slots is how many lanes the project may run at once; 0 when not known.
	Slots int
	// Verify is the project's verify command, to know a call of it in a lane's stream.
	Verify string
	// StartFailed is why a `hyp foreman start` made before the UI opened failed, for the
	// foreman panel; "" when none did.
	StartFailed string
	// Restart starts again a foreman that ends without a stop; nil restarts none (foreman.go).
	Restart Restarter
	// Version is this build's, for the bottom line and the ? overlay.
	Version string
}

// Model is the UI's state. It is a value: Update returns the next one. A view keeps its own
// part in a struct of its own file.
type Model struct {
	src      Source
	theme    Theme
	interval time.Duration
	now      func() time.Time
	zone     *zone.Manager
	lanes    func(item string) (*LaneLog, error)
	pane     streamPane  // a lane's conversation (conversation.go)
	level    detailLevel // how much of a conversation is drawn, the same for every lane

	w, h    int
	v       view.View
	haveV   bool
	loading bool
	err     error

	listState // the lane list (lanelist.go)

	detail  bool // on a narrow terminal: the telemetry swapped in
	sideOff bool // on a wide one: the telemetry column hidden by the operator

	board bool       // the board view in place of the lanes (board.go)
	bd    boardState // where the board's cursor and scrolling are
	chart mapState   // the map of the lanes, the home view when it is on (map.go)

	summary summaryState // the selected item's, for the panel beside the map (mappanel.go)
	scroll  panelScroll  // how far that panel is scrolled

	trends trendsState   // the Telemetry view in place of both (telemetry.go)
	set    settingsState // the Settings view in place of them (settings.go)

	version string // Options.Version

	slots  int    // Options.Slots
	verify string // Options.Verify

	quota quotaState // the top line's quota readings (topline.go)
	help  helpState  // the ? overlay (help.go)

	dir     string
	cfgDir  string
	exec    Exec
	palette palette    // the command palette, when open (palette.go)
	choice  choiceCard // the card of the conversation on screen (cards.go)
	whole   wholeDiff  // a lane's whole diff, when open (diff.go)
	stale   bool       // an act finished during a read: read again after it
	pools   func(now time.Time) ([]PacePool, error)
	pace    pacePanel // the pacing panel, when open (pace.go)

	providers func() ([]usage.ProviderRow, error) // Options.Providers

	fm          foremanPanel // the foreman panel, when open (foreman.go)
	startFailed string       // why the last `hyp foreman start`, from here or before, failed
	restart     restartState // of a foreman that ends by itself (foreman.go)

	conductor conductorState // the full harness, and the bottom line's note (conductor.go)
	talk      talkState      // the conductor's conversations (talk.go)
	note      noteState      // the box under a lane's conversation (note.go)

	asked  heldAsk       // what a yes would be to (yes.go)
	settle time.Duration // how long it must have been so

	footYes time.Time // the last click on the bottom line that said yes (window.go)
}

type (
	viewMsg struct {
		v       view.View
		changed bool
		err     error
	}
	tickMsg time.Time
)

// New returns a Model; its first View places the cursor (lanelist.go).
func New(o Options) Model {
	if o.Interval <= 0 {
		o.Interval = DefaultInterval
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Theme.Glyphs.Name == "" {
		o.Theme = NewTheme(PlainGlyphs())
	}
	if o.Dir == "" {
		o.Dir = "."
	}
	if o.Exec == nil {
		o.Exec = execHyp
	}
	m := Model{
		talk: newTalkState(o.Talk),
		dir:  o.Dir, cfgDir: o.ConfigDir, exec: o.Exec, pools: o.Pace, providers: o.Providers,
		version: o.Version, slots: o.Slots, verify: o.Verify, startFailed: o.StartFailed,
		restart: restartState{by: o.Restart},
		set:     settingsState{read: o.Settings},
		src:     o.Source, lanes: o.Lanes, theme: o.Theme, interval: o.Interval, now: o.Now,
		zone: zone.New(), w: 80, h: 24, listState: listState{collapsed: map[string]bool{}},
	}
	m.loading = m.src != nil // Init's load: a tick that comes before it is back starts no other
	m.buildRows()
	return m
}

// Close releases the mouse-zone worker. Run calls it; a test may.
func (m Model) Close() { m.zone.Close() }

// Init loads the first View, reads the quota and starts the clock.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.reload(), m.tick(), m.readQuota(), m.listTalks())
}

func (m Model) tick() tea.Cmd {
	return tea.Tick(m.interval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) reload() tea.Cmd {
	src := m.src
	if src == nil {
		return nil
	}
	return func() tea.Msg {
		v, changed, err := src.Reload()
		return viewMsg{v: v, changed: changed, err: err}
	}
}

// Update takes one message.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if f, ok := msg.(frameMsg); ok { // the same state, drawn at another moment
		if int(f) != m.chart.motion.seq {
			return m, nil
		}
		m.chart.motion.due = false
		return m, m.nextFrame()
	}
	var was, shown mapScene
	if m.moving() {
		was, shown = m.sceneAtRest(), m.sceneShown()
	}
	w, h := m.w, m.h
	next, cmd := m.update(msg)
	m = next.(Model)
	m.follow()
	m.syncCard()
	m.syncNote()
	m.syncTalkRows()
	m.followTalk()
	m.syncScroll()
	m.syncAsked()
	var read tea.Cmd
	// One just shown is read at once. A read that failed waits for the clock.
	if m.pane.log != nil && !m.pane.read && m.pane.err == nil {
		read = m.pollStream()
	}
	m.markOpened()
	m.takeNews(msg, shown)
	m.glide(was, shown, w, h)
	return m, tea.Batch(cmd, read, m.pollSummary(), m.nextFrame())
}

func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.reveal()
	case tea.ModeReportMsg:
		m.measure(msg)
	case viewMsg:
		m.loading = false
		m.err = msg.err
		if msg.err == nil && (msg.changed || !m.haveV) {
			m.setView(msg.v)
		}
		rows := m.pollRows()
		if m.stale {
			m.stale = false
			cmd := m.reload()
			m.loading = cmd != nil
			return m, tea.Batch(cmd, rows)
		}
		var restart tea.Cmd
		if msg.err == nil {
			restart = m.restartForeman()
		}
		return m, tea.Batch(rows, restart)
	case tea.BlurMsg:
		m.chart.motion.news.away = true
	case tea.FocusMsg:
		m.chart.motion.news.back()
	case restartMsg:
		m.tookRestart(msg)
	case rowsMsg:
		m.facts, m.busy = msg, false
		m.regroupRows()
		m.reveal()
	case actMsg:
		m.pace.touched = m.pace.touched && msg.err != nil // a refused act keeps what was set
		act := m.takeAct(msg)
		return m, tea.Batch(act, m.readPace(), m.readQuota(), m.readSettings())
	case noteMsg:
		cmd := m.takeNote(msg)
		return m, cmd
	case talkMsg:
		cmd := msg.take(&m)
		return m, cmd
	case paceMsg:
		m.takePace(msg)
	case paceSimMsg:
		m.takeSim(msg)
	case quotaMsg:
		m.takeQuota(msg)
	case settingsMsg:
		m.takeSettings(msg)
	case laneMsg:
		m.takeStream(msg)
	case wholeMsg:
		m.takeDiff(msg)
	case summaryMsg:
		m.takeSummary(msg)
	case tickMsg:
		m.summary.stale = true
		lane := tea.Batch(m.pollStream(), m.pollPace(), m.pollQuota(), m.pollRows(), m.pollSettings())
		if m.loading {
			return m, tea.Batch(lane, m.tick())
		}
		cmd := m.reload()
		m.loading = cmd != nil
		return m, tea.Batch(cmd, lane, m.tick())
	case tea.KeyPressMsg:
		return m.key(msg)
	case tea.PasteMsg:
		m.paste(msg.Content)
	case tea.MouseClickMsg:
		return m, m.mouse(msg)
	case tea.MouseWheelMsg:
		return m, m.mouse(msg)
	case tea.MouseMotionMsg:
		return m, m.dragMap(msg)
	case tea.MouseReleaseMsg:
		return m, m.dragMap(msg)
	}
	return m, nil
}

// setView takes a new View, keeping the cursor on the same group or item when it is still
// there.
func (m *Model) setView(v view.View) {
	key, bid := m.cursorKey(), m.boardCursorID()
	if !m.haveV {
		m.seen = openSeen(m.cfgDir, v.Project)
	}
	m.v, m.haveV = v, true
	m.boardSettle(bid)
	m.buildRows()
	m.cursor = 0
	for i := range m.rows {
		if m.keyOf(m.rows[i]) == key {
			m.cursor = i
			break
		}
	}
	m.place()
	m.settleMap()
	m.reveal()
}

// reveal scrolls the view in front so its cursor is on screen.
func (m *Model) reveal() {
	if m.set.open {
		m.revealSettings()
		return
	}
	if m.board {
		m.revealBoard()
		return
	}
	if m.onMap() {
		m.revealMap()
		return
	}
	m.revealList()
}

// listHeight is the lines the body has: all but those above it and the bottom line.
func (m Model) listHeight() int { return max(1, m.h-bodyTop-1) }

// Collapsed says whether the named group is folded.
func (m Model) Collapsed(group string) bool { return m.collapsed[group] }

// Selected is the item the keys act on: the one whose conversation was entered, else the one
// under the cursor. It is false when the cursor is on a group header (or there is nothing).
func (m Model) Selected() (view.Item, bool) {
	if m.trends.open || m.set.open {
		return view.Item{}, false
	}
	if m.entered() {
		return m.viewItem(m.pane.log.item), true
	}
	if m.board {
		return m.boardSelected()
	}
	if m.onMap() {
		return m.viewItem(m.chart.sel), m.chart.sel != ""
	}
	if m.cursor >= len(m.rows) || m.rows[m.cursor].item < 0 {
		return view.Item{}, false
	}
	r := m.rows[m.cursor]
	return m.groups[r.group].Items[r.item], true
}

// SelectedGroup is the group the cursor is in.
func (m Model) SelectedGroup() (view.Group, bool) {
	if m.trends.open || m.set.open {
		return view.Group{}, false
	}
	if m.board {
		return m.boardGroup()
	}
	if m.onMap() {
		return view.Group{}, false
	}
	if m.cursor >= len(m.rows) || m.rows[m.cursor].group < 0 {
		return view.Group{}, false
	}
	return m.groups[m.rows[m.cursor].group], true
}

func orElse(s, d string) string {
	if s != "" {
		return s
	}
	return d
}

// fit makes lines exactly h lines of exactly w cells, as a block that can sit beside another.
func fit(lines []string, w, h int) string {
	out := make([]string, h)
	for i := range out {
		if i < len(lines) {
			out[i] = padTo(lines[i], w, "")
		} else {
			out[i] = strings.Repeat(" ", w)
		}
	}
	return strings.Join(out, "\n")
}

// padTo cuts s to w cells and fills it with spaces to w.
func padTo(s string, w int, tail string) string {
	if w <= 0 {
		return ""
	}
	s = cells.Truncate(s, w, tail)
	if n := w - cells.StringWidth(s); n > 0 {
		s += strings.Repeat(" ", n)
	}
	return s
}

// formatAge is a duration as one short unit: 42s, 7m, 3h, 2d.
func formatAge(d time.Duration) string {
	d = max(d, 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}
