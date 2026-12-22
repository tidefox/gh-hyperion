package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

// The pacing panel (ADR 0026): `p` shows each pool's readings, the mode in force and what that
// mode would have done with the last claims. Its buttons and slider only build a `hyp pace`
// command, which goes to the palette's confirm step and runs on a yes (ADR 0027, rule 3).
//
// The panel reads the pools itself: the View is rebuilt only when a state file changes, so a
// reading's age in it stands still. A reading that is missing, stale or from before a reset is
// said to be so and is never drawn as room left.

const (
	paceEvery   = 5 * time.Second // how often the open panel reads the pools again
	paceStep    = 5               // percent: one slider cell
	paceCurveAt = 6               // the most points of the curve drawn
)

var (
	paceModes     = usage.SimModes
	paceDurations = []string{"30m", "1h", "4h", "8h", "24h"}
)

const paceDefaultDuration = 1 // 1h, as `hyp pace` without --for

// PaceReading is one quota window of a pool as last read.
type PaceReading struct {
	Window      string
	Used        float64
	Age         time.Duration // when the pool was read
	Missing     bool
	Stale       bool
	ResetPassed bool
	ResetsAt    time.Time
	Short       bool          // the pool's short (5-hour) window, not its weekly one
	Period      time.Duration // the window's length; zero when not known
}

// PacePool is one pool as the gate sees it.
type PacePool struct {
	Name, Harness string
	Mode, Window  string
	Target        float64 // a fraction of the window's quota
	Shadow        bool
	Schedule      string
	MaxAge        time.Duration // a reading older than this is stale
	Until         time.Time     // when the override lapses; zero without one
	ConfigMode    string        // the mode in pools.toml
	Unknown       string        // why the mode in force cannot be known (claims are refused)
	Readings      []PaceReading
}

// PaceReader is Options.Pace over a state directory (journal.DefaultRoot when empty) and the
// host's config directory. It reads pools.toml on every call, so an edit shows.
func PaceReader(root, cfgDir string) func(now time.Time) ([]PacePool, error) {
	return func(now time.Time) ([]PacePool, error) {
		dir := root
		if dir == "" {
			d, err := journal.DefaultRoot()
			if err != nil {
				return nil, err
			}
			dir = d
		}
		if cfgDir == "" {
			return nil, errors.New("no config directory")
		}
		cfg, err := usage.LoadConfig(cfgDir)
		if err != nil {
			return nil, err
		}
		var out []PacePool
		for _, name := range cfg.Names() {
			p := cfg.Pools[name]
			_, _, o, oerr := usage.PoolInForce(dir, p, now)
			c := usage.CheckPool(dir, p, 0, now)
			pp := PacePool{
				Name: name, Harness: p.Harness,
				Mode: c.Pool.Mode, Window: c.Pool.Window, Target: c.Pool.Target, Shadow: c.Pool.Shadow,
				MaxAge: c.Pool.MaxAge, ConfigMode: usage.WithDefaults(p).Mode,
			}
			if c.Pool.Schedule != nil {
				pp.Schedule = c.Pool.Schedule.String()
			}
			if o != nil {
				pp.Until = o.Until
			}
			if oerr != nil {
				pp.Unknown = oerr.Error()
			}
			for _, w := range c.Windows {
				r := PaceReading{
					Window: w.Window, Used: w.Used, Age: w.Age, Missing: w.Missing,
					Stale: w.Stale, ResetPassed: w.ResetPassed, ResetsAt: w.ResetsAt,
					Short: w.Window == c.Pool.ShortWindow, Period: c.Pool.WeeklyPeriod,
				}
				if r.Short {
					r.Period = usage.DefaultShortPeriod
					if b := c.Pool.Windows[w.Window]; b.Period > 0 {
						r.Period = b.Period
					}
				}
				pp.Readings = append(pp.Readings, r)
			}
			// The gate lists a closed schedule's window first; the panel keeps one order.
			slices.SortStableFunc(pp.Readings, func(a, b PaceReading) int {
				rank := func(r PaceReading) int {
					if r.Window == c.Pool.ShortWindow {
						return 0
					}
					return 1
				}
				return rank(a) - rank(b)
			})
			out = append(out, pp)
		}
		return out, nil
	}
}

// pacePanel is the model's state for the panel.
type pacePanel struct {
	open bool

	pools []PacePool
	read  time.Time // when pools was read; zero before the first
	err   error
	seq   int // the latest read asked for: an older answer is dropped
	busy  bool

	sim     usage.SimReport
	simmed  bool
	simErr  error
	simSeq  int
	simBusy bool

	sel string // the selected pool's name
	// What the controls are set to. Until the operator touches one, mode and target follow
	// the pool's own.
	touched bool
	mode    string
	target  float64 // percent
	dur     int     // in paceDurations
	top     int     // the first line drawn
}

type (
	paceMsg struct {
		seq   int
		at    time.Time
		pools []PacePool
		err   error
	}
	paceSimMsg struct {
		seq int
		sim usage.SimReport
		err error
	}
)

func (m *Model) openPace() tea.Cmd {
	m.pace = pacePanel{open: true, seq: m.pace.seq, simSeq: m.pace.simSeq, dur: paceDefaultDuration}
	return tea.Batch(m.readPace(), m.simulatePace())
}

// readPace reads the pools again.
func (m *Model) readPace() tea.Cmd {
	if !m.pace.open || m.pools == nil {
		return nil
	}
	m.pace.seq++
	m.pace.busy = true
	read, seq, at := m.pools, m.pace.seq, m.now()
	return func() tea.Msg {
		pools, err := read(at)
		return paceMsg{seq: seq, at: at, pools: pools, err: err}
	}
}

// pollPace is readPace on the clock's tick.
func (m *Model) pollPace() tea.Cmd {
	if m.pace.busy || m.now().Sub(m.pace.read) < paceEvery {
		return nil
	}
	return m.readPace()
}

func (m *Model) simulatePace() tea.Cmd {
	m.pace.simSeq++
	m.pace.simBusy = true
	run, seq := m.exec, m.pace.simSeq
	return func() tea.Msg {
		out, err := run([]string{"pace", "simulate", "--json"})
		msg := paceSimMsg{seq: seq}
		switch {
		case err != nil:
			msg.err = fmt.Errorf("%w: %s", err, clean(out))
		default:
			if e := json.Unmarshal([]byte(out), &msg.sim); e != nil {
				msg.err = fmt.Errorf("its answer does not parse: %w", e)
			}
		}
		return msg
	}
}

func (m *Model) takePace(msg paceMsg) {
	if msg.seq != m.pace.seq {
		return
	}
	p := &m.pace
	p.busy, p.err, p.read = false, msg.err, msg.at
	if msg.err != nil {
		p.pools = nil // old figures are not shown as the present ones
		return
	}
	p.pools = msg.pools
	if _, ok := p.selected(); !ok && len(p.pools) > 0 {
		p.sel, p.touched = p.pools[0].Name, false
	}
}

func (m *Model) takeSim(msg paceSimMsg) {
	if msg.seq != m.pace.simSeq {
		return
	}
	m.pace.simBusy, m.pace.simmed, m.pace.sim, m.pace.simErr = false, true, msg.sim, msg.err
}

func (p pacePanel) selected() (PacePool, bool) {
	for _, pp := range p.pools {
		if pp.Name == p.sel {
			return pp, true
		}
	}
	return PacePool{}, false
}

// draft is the mode and target the controls show.
func (p pacePanel) draft() (mode string, target float64) {
	if p.touched {
		return p.mode, p.target
	}
	pp, _ := p.selected()
	mode = pp.Mode
	if !slices.Contains(paceModes, mode) {
		mode = usage.ModeGradual
	}
	target = math.Round(pp.Target*1000) / 10
	return mode, max(1, min(target, 100))
}

func (m *Model) setDraft(mode string, target float64) {
	m.pace.touched, m.pace.mode, m.pace.target = true, mode, max(1, min(target, 100))
}

// paceArgs is the `hyp` command the controls stand for.
func (p pacePanel) paceArgs(clear bool) ([]string, bool) {
	pp, ok := p.selected()
	if !ok {
		return nil, false
	}
	args := []string{"pace"}
	if pp.Name == "simulate" {
		args = append(args, "--")
	}
	if clear {
		return append(args, pp.Name, "--clear"), true
	}
	mode, target := p.draft()
	args = append(args, pp.Name, mode)
	if mode != usage.ModeOff {
		args = append(args, "--to", strconv.FormatFloat(target, 'f', -1, 64))
		// The target belongs to the window in force, which an override may have changed.
		if pp.Window != "" {
			args = append(args, "--window", pp.Window)
		}
	}
	return append(args, "--for", paceDurations[p.dur]), true
}

// paceConfirm shows the command on the palette's confirm step.
func (m *Model) paceConfirm(clear bool) {
	args, ok := m.pace.paceArgs(clear)
	if !ok {
		return
	}
	m.palette = palette{step: paletteConfirm, act: actNamed("pace"), args: args}
}

// paceDo takes one control, named as its mouse zone is.
func (m *Model) paceDo(what string) tea.Cmd {
	p := &m.pace
	mode, target := p.draft()
	verb, arg, _ := strings.Cut(what, ":")
	n, _ := strconv.Atoi(arg)
	switch verb {
	case "pool":
		if arg != p.sel {
			p.sel, p.touched = arg, false
		}
		m.revealPace()
	case "mode":
		m.setDraft(arg, target)
	case "to":
		m.setDraft(mode, float64(n))
	case "step":
		m.setDraft(mode, target+float64(n*paceStep))
	case "for":
		p.dur = max(0, min(n, len(paceDurations)-1))
	case "set":
		m.paceConfirm(false)
	case "clear":
		m.paceConfirm(true)
	case "reload":
		return tea.Batch(m.readPace(), m.simulatePace())
	}
	return nil
}

// paceView is the panel as a pane.
type paceView struct{}

func (paceView) lines(m Model, _ int) []string { return m.paceLines() }

func (paceView) own(Model) []binding {
	return []binding{
		{actMode, []string{"m"}, "m"},
		{actSide, []string{"left", "right", "h", "l"}, "left/right"},
		{actFor, []string{"d"}, "d"},
		{actClear, []string{"c"}, "c"},
		{actReload, []string{"r"}, "r"},
		{actBack, []string{"p"}, ""},
	}
}

func (paceView) does(_ Model, a action) string {
	switch a {
	case actMode:
		return "mode"
	case actSide:
		return "target"
	case actFor:
		return "for"
	case actClear:
		return "clear"
	case actReload:
		return "reload"
	case actMove:
		return "pool"
	case actOpen:
		return "apply"
	case actBack:
		return "back"
	case actPage:
		return "page"
	}
	return ""
}

func (paceView) run(m *Model, a action, key string) tea.Cmd {
	d := 1
	if back1(key) {
		d = -1
	}
	switch a {
	case actMode:
		mode, _ := m.pace.draft()
		return m.paceDo("mode:" + paceModes[(slices.Index(paceModes, mode)+1)%len(paceModes)])
	case actSide:
		return m.paceDo("step:" + strconv.Itoa(d))
	case actFor:
		return m.paceDo("for:" + strconv.Itoa((m.pace.dur+1)%len(paceDurations)))
	case actClear:
		return m.paceDo("clear")
	case actReload:
		return m.paceDo("reload")
	case actMove:
		m.stepPool(d)
	case actOpen:
		return m.paceDo("set")
	case actBack:
		m.pace.open = false
		m.reveal()
	case actPage:
		m.scrollPace(d * m.listHeight())
	}
	return nil
}

func (paceView) mouse(m *Model, msg tea.MouseMsg) tea.Cmd { return m.paceMouse(msg) }

func (m *Model) stepPool(d int) {
	ps := m.pace.pools
	i := slices.IndexFunc(ps, func(p PacePool) bool { return p.Name == m.pace.sel })
	if i < 0 {
		return
	}
	m.paceDo("pool:" + ps[max(0, min(i+d, len(ps)-1))].Name)
}

func (m *Model) scrollPace(d int) {
	m.pace.top = max(0, min(m.pace.top+d, len(m.paceBody())-m.listHeight()))
}

// revealPace scrolls so the selected pool, and as much of its controls as fit, are on screen.
func (m *Model) revealPace() {
	body := m.paceBody()
	first, last := -1, -1
	for i, l := range body {
		if l.pool == m.pace.sel {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return
	}
	m.pace.top = min(max(m.pace.top, last-m.listHeight()+1), first)
	m.scrollPace(0)
}

func (m *Model) paceMouse(msg tea.MouseMsg) tea.Cmd {
	if msg.Action != tea.MouseActionPress {
		return nil
	}
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		m.scrollPace(-1)
	case tea.MouseButtonWheelDown:
		m.scrollPace(1)
	case tea.MouseButtonLeft:
		body := m.paceBody()
		// Only what is on screen: the zone of a line scrolled away may linger.
		for i := m.pace.top; i < len(body) && i < m.pace.top+m.listHeight(); i++ {
			for _, c := range body[i].controls {
				if z := m.zone.Get(paceID(c)); z != nil && z.InBounds(msg) {
					return m.paceDo(c)
				}
			}
		}
	}
	return nil
}

func paceID(control string) string { return "pace-" + control }

// paceLine is one line of the panel: the pool it belongs to and the controls on it.
type paceLine struct {
	text, pool string
	controls   []string
}

// paceLines is the part of the panel on screen.
func (m Model) paceLines() []string {
	body := m.paceBody()
	top := max(0, min(m.pace.top, len(body)-m.listHeight()))
	var out []string
	for _, l := range body[top:] {
		out = append(out, l.text)
	}
	return out
}

// paceBody is the whole panel.
func (m Model) paceBody() []paceLine {
	t, p := m.theme, m.pace
	var out []paceLine
	pool := ""
	add := func(s string, controls ...string) {
		out = append(out, paceLine{text: " " + s, pool: pool, controls: controls})
	}
	wrap := func(style func(...string) string, s string) {
		for _, l := range strings.Split(ansi.Wrap(clean(s), max(1, m.w-4), ""), "\n") {
			add("  " + style(l))
		}
	}
	button := func(control, label string, on bool) string {
		s := "[" + label + "]"
		switch {
		case on:
			s = t.Selected.Render("[*" + label + "]")
		default:
			s = t.Key.Render(s)
		}
		return m.zone.Mark(paceID(control), s)
	}
	add(t.Group.Render("pacing"))
	switch {
	case m.pools == nil:
		add(t.Warn.Render("no pool reader: pacing is not known"))
	case p.err != nil:
		wrap(t.Alarm.Render, "cannot read the pools: "+p.err.Error())
	case p.read.IsZero():
		add(t.Muted.Render("reading the pools" + t.Glyphs.Ellipsis))
	case len(p.pools) == 0:
		add(t.Muted.Render("no pool in pools.toml: claims run unpaced"))
	}
	for _, pp := range p.pools {
		pool = ""
		add("")
		pool = pp.Name
		sel := pp.Name == p.sel
		cur := " "
		if sel {
			cur = t.Glyphs.Cursor
		}
		c := "pool:" + pp.Name
		add(cur+m.zone.Mark(paceID(c), t.Group.Render("pool "+pp.Name))+t.Muted.Render(" ("+pp.Harness+")"), c)
		enforce := t.Good.Render("enforcing")
		if pp.Shadow {
			enforce = t.Warn.Render("shadow (not enforced)")
		}
		if pp.Unknown != "" {
			wrap(t.Alarm.Render, "mode unknown, claims are refused: "+pp.Unknown)
		} else {
			line := "  mode " + pp.Mode
			if pp.Mode != usage.ModeOff {
				line += fmt.Sprintf(", target %s of %s", paceWhole(pp.Target), pp.Window)
			}
			add(line + "  " + enforce)
			if !pp.Until.IsZero() {
				if left := pp.Until.Sub(m.now()); left > 0 {
					add("  " + t.Warn.Render(fmt.Sprintf("override for %s more; pools.toml has %s", formatAge(left), pp.ConfigMode)))
				} else {
					add("  " + t.Muted.Render("override lapsed; reading again"))
				}
			}
			if pp.Schedule != "" {
				add("  " + t.Muted.Render("schedule "+pp.Schedule))
			}
		}
		for _, r := range pp.Readings {
			add("  " + m.paceReading(pp, r))
		}
		if !sel {
			continue
		}
		mode, target := p.draft()
		line, ctl := "  set ", []string{}
		for _, md := range paceModes {
			line += " " + button("mode:"+md, md, md == mode)
			ctl = append(ctl, "mode:"+md)
		}
		add(line, ctl...)
		if mode != usage.ModeOff {
			line, ctl = "  to  "+button("step:-1", "-", false)+" ", []string{"step:-1", "step:1"}
			for v := paceStep; v <= 100; v += paceStep {
				cell := "-"
				if float64(v) <= target {
					cell = "#"
				}
				c := "to:" + strconv.Itoa(v)
				line += m.zone.Mark(paceID(c), cell)
				ctl = append(ctl, c)
			}
			line += " " + button("step:1", "+", false) + " " + strconv.FormatFloat(target, 'f', -1, 64) + "%"
			add(line, ctl...)
		}
		line, ctl = "  for ", nil
		for i, d := range paceDurations {
			c := "for:" + strconv.Itoa(i)
			line += " " + button(c, d, i == p.dur)
			ctl = append(ctl, c)
		}
		add(line, ctl...)
		line, ctl = "       "+button("set", "apply", false), []string{"set"}
		if !pp.Until.IsZero() || pp.Unknown != "" {
			line += " " + button("clear", "clear override", false)
			ctl = append(ctl, "clear")
		}
		line += " " + button("reload", "reload", false)
		add(line, append(ctl, "reload")...)
		m.paceCurve(pp, mode, add, wrap)
	}
	return out
}

func paceWhole(f float64) string {
	return strconv.FormatFloat(math.Round(f*1000)/10, 'f', -1, 64) + "%"
}

// paceReading is one window's line. Only a reading that is current has its figure drawn as the
// pool's use.
func (m Model) paceReading(pp PacePool, r PaceReading) string {
	t, now := m.theme, m.now()
	name := padTo(r.Window, 10, t.Glyphs.Ellipsis) + " "
	if r.Missing {
		return name + t.Alarm.Render(t.Glyphs.Alarm+" no reading: use is unknown")
	}
	age := r.Age + max(0, now.Sub(m.pace.read))
	switch {
	case r.ResetPassed || !r.ResetsAt.IsZero() && !now.Before(r.ResetsAt):
		return name + t.Warn.Render(t.Glyphs.Stale+" reset since it was read "+formatAge(age)+" ago: use is unknown")
	case r.Stale || pp.MaxAge > 0 && age > pp.MaxAge:
		return name + t.Warn.Render(fmt.Sprintf("%s stale, %s old: last read %s used", t.Glyphs.Stale, formatAge(age), paceWhole(r.Used)))
	}
	s := fmt.Sprintf("%s used, read %s ago", paceWhole(r.Used), formatAge(age))
	if !r.ResetsAt.IsZero() {
		s += ", resets in " + formatAge(r.ResetsAt.Sub(now))
	}
	return name + s
}

// paceCurve draws what `hyp pace simulate` says mode would have done with the pool's claims.
// It is a replay of the past, and at the replay's target, not the slider's.
func (m Model) paceCurve(pp PacePool, mode string, add func(string, ...string), wrap func(func(...string) string, string)) {
	t, p := m.theme, m.pace
	switch {
	case p.simBusy || !p.simmed:
		add("  " + t.Muted.Render("replaying the claims"+t.Glyphs.Ellipsis))
		return
	case p.simErr != nil:
		wrap(t.Alarm.Render, "no curve: hyp pace simulate failed: "+p.simErr.Error())
		return
	}
	for _, sp := range p.sim.Pools {
		if sp.Pool != pp.Name {
			continue
		}
		for _, r := range sp.Modes {
			if r.Mode != mode || len(r.Curve) == 0 {
				continue
			}
			title := "replay of past claims under " + r.Mode
			if r.Mode != usage.ModeOff {
				title += " at " + paceWhole(r.Target)
			}
			add("  " + t.Group.Render(title))
			add("  " + t.Muted.Render(fmt.Sprintf("%s: %d allowed, %d refused; as it would have been (as read)", sp.Window, r.Allowed, r.Refused)))
			n := len(r.Curve)
			shown := min(n, paceCurveAt)
			for i := range shown {
				at := n - 1
				if shown > 1 {
					at = i * (n - 1) / (shown - 1)
				}
				pt := r.Curve[at]
				full := max(0, min(int(math.Round(pt.Simulated*20)), 20))
				add(fmt.Sprintf("  %s %s%s %s (%s)", pt.Time.Local().Format("Jan 02 15:04"),
					strings.Repeat("#", full), strings.Repeat(".", 20-full), paceWhole(pt.Simulated), paceWhole(pt.Actual)))
			}
			return
		}
	}
	add("  " + t.Muted.Render("no curve: no claims or readings to replay"))
}
