package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// A card of the board: its number, priority and size, its title, its state and its facts, one
// line each. What is not known is left out.

const cardPad = 2 // the empty cells at a card's sides

// workState is what an item is doing or waits on. A share of zero or more has a bar beside it.
type workState struct {
	text  seg
	share float64
}

// cardHeight is the lines the item's card takes.
func (m Model) cardHeight(it view.Item) int {
	n := 3
	if len(m.cardFacts(it)) > 0 {
		n++
	}
	if m.cardFilled() {
		n += 2
	}
	return n
}

// cardFilled says whether a card has an empty line above and below its text. Without surfaces
// they would only be more space between the cards.
func (m Model) cardFilled() bool { return m.roomy() && m.theme.Colours.Raised != "" }

// cardOn is a card's surface.
func (m Model) cardOn(it view.Item, sel bool) Colour {
	c := m.theme.Colours
	switch {
	case sel:
		return c.Selected
	case it.Status == view.GroupNeedsYou:
		return c.NeedsYouSurface
	case it.Status == statusInbox || it.Status == statusDone:
		return c.Panel
	}
	return c.Raised
}

// card is one item as lines of w cells. Where nothing is filled, the selected one has the
// cursor at its side.
func (m Model) card(it view.Item, w int, sel bool) []string {
	t, on := m.theme, m.cardOn(it, sel)
	room := max(1, w-2*cardPad)
	var out []string
	add := func(left, right []seg) {
		lead := t.fill(cardPad, on)
		if sel && on == "" {
			lead = t.blue(t.Glyphs.Cursor).draw(on) + t.fill(cardPad-1, on)
		}
		out = append(out, t.pad(lead+t.line(room, on, left, right)+t.fill(cardPad, on), w, on))
	}
	if m.cardFilled() {
		out = append(out, t.fill(w, on))
	}
	var rank []string
	for _, s := range []string{it.Priority, it.Size} {
		if s = clean(s); s != "" {
			rank = append(rank, s)
		}
	}
	add([]seg{t.dim(cardNumber(it))}, []seg{t.dim(strings.Join(rank, "  "))})
	title := t.bold(clean(it.Title))
	if it.Status == statusDone && !sel {
		title.fg = t.Colours.Secondary
	}
	add([]seg{title}, nil)
	st := m.cardState(it)
	state := []seg{st.text}
	if cells := room - st.text.width() - 2; st.share >= 0 && cells >= 4 {
		state = append(append(state, t.text("  ")), t.meter(cells, st.share, t.Colours.Blue, -1)...)
	}
	add(state, nil)
	if facts := m.cardFacts(it); len(facts) > 0 {
		// As many as fit whole: they are in the order they matter.
		line := facts[0]
		for _, f := range facts[1:] {
			if t.dim(line+"   "+f).width() > room {
				break
			}
			line += "   " + f
		}
		add([]seg{t.dim(line)}, nil)
	}
	if m.cardFilled() {
		out = append(out, t.fill(w, on))
	}
	return out
}

// cardNumber is an item's number, or draft when it has none yet.
func cardNumber(it view.Item) string {
	if i := strings.LastIndex(it.Ref, "#"); i >= 0 {
		return clean(it.Ref[i:])
	}
	return "draft"
}

// cardFacts are a card's lane or pull request, lines changed, cost and time, those that are
// known. The time is how long it has waited for the operator, else how long its lane has run.
// A Done card says them in its state.
func (m Model) cardFacts(it view.Item) []string {
	t, r := m.theme, it.Telemetry
	if it.Status == statusDone {
		return nil
	}
	var out []string
	if p := it.PR; p != nil && p.PR > 0 {
		out = append(out, fmt.Sprintf("PR #%d", p.PR))
		if n := p.Checks.Counted; n > 0 {
			s := fmt.Sprintf("%d of %d", p.Checks.Passed, n)
			if p.Checks.Passed >= n {
				s += " " + t.Glyphs.Pass
			}
			out = append(out, s)
		}
	} else if it.Lane != "" {
		out = append(out, "lane "+clean(it.Lane))
	}
	if d := m.facts[it.ID].diff; d != nil && d.added+d.removed > 0 {
		out = append(out, fmt.Sprintf("+%d %s%d", d.added, t.Glyphs.Minus, d.removed))
	}
	running := it.Lane != "" && r != nil && r.Closed.IsZero()
	if (running || it.Status == view.GroupNeedsYou) && r != nil && r.CostUSD > 0 {
		out = append(out, fmt.Sprintf("$%.2f", r.CostUSD))
	}
	switch news := m.facts[it.ID].news; {
	case it.Status == view.GroupNeedsYou && !news.IsZero():
		out = append(out, formatAge(m.now().Sub(news)))
	case it.Status != view.GroupNeedsYou && running && !r.Claimed.IsZero():
		out = append(out, formatAge(m.now().Sub(r.Claimed)))
	}
	return out
}

// cardState is the item's state in a few words, with a mark where it is under way or waits for
// the operator.
func (m Model) cardState(it view.Item) workState {
	t, g := m.theme, m.theme.Glyphs
	if g.Name == "plain" {
		g.Pending = "*"
	}
	plain := func(s seg) workState { return workState{text: s, share: -1} }
	switch it.Status {
	case view.GroupNeedsYou:
		return plain(t.orange(g.NeedsYou + " " + needWords(it.Waits)))
	case statusInbox:
		return plain(t.dim(inboxWords(it)))
	case statusReady:
		if len(it.WaitsOn) > 0 {
			return plain(t.dim("waits on " + clean(strings.Join(it.WaitsOn, ", "))))
		}
		if m.v.Foreman.Halted != nil || m.v.Foreman.Paused != nil {
			return plain(t.dim("waits for the foreman"))
		}
		return plain(t.dim("next free lane"))
	case statusDone:
		var out []string
		if r := it.Telemetry; r != nil {
			if r.CostUSD > 0 {
				out = append(out, fmt.Sprintf("$%.2f", r.CostUSD))
			}
			if r.Closed.After(r.Claimed) && !r.Claimed.IsZero() {
				out = append(out, formatAge(r.Closed.Sub(r.Claimed)))
			}
		}
		return plain(t.dim(g.Pass + " " + orElse(strings.Join(out, "   "), "done")))
	}

	var l view.Lane
	if i := slices.IndexFunc(m.v.Lanes, func(l view.Lane) bool { return l.Item == it.ID }); i >= 0 {
		l = m.v.Lanes[i]
	}
	if l.Parked != nil {
		return plain(t.second(g.Stale + " Parked at a usage limit"))
	}
	what, since := m.laneWork(it)
	if what == "" {
		if p := it.PR; p != nil {
			return plain(m.checksWords(p))
		}
		if l.Heartbeat != nil {
			return plain(t.blue(g.Pending + " Working"))
		}
		return plain(t.dim("no sign of work yet"))
	}
	st := plain(t.blue(g.Pending + " " + what))
	if !since.IsZero() {
		// A bar needs a whole to measure against; without one the time stands alone.
		if took := m.v.VerifyTook; took > 0 {
			st.share = min(1, float64(m.now().Sub(since))/float64(took))
		} else {
			st.text.s += "  " + formatAge(m.now().Sub(since))
		}
	}
	return st
}

// needWords says what an item in Needs you waits for, from the kind and reason of its wait.
func needWords(waits string) string {
	kind, reason, ok := strings.Cut(clean(waits), ": ")
	switch {
	case kind == foreman.KindRuling:
		return "Needs your answer"
	case kind == foreman.KindGate:
		return "Waits for your approval"
	case ok:
		return "Needs you: " + reason
	case kind != "":
		return "Needs you: " + strings.ReplaceAll(kind, "_", " ")
	}
	return "Needs you"
}

// inboxWords is what an Inbox item lacks for the Ready contract, as far as the snapshot tells:
// it does not hold the class, which `hyp board apply` checks.
func inboxWords(it view.Item) string {
	c := it.Contract
	if c == nil {
		return "idea"
	}
	missing := lane.ReadyContractMissing(lane.Spec{Acceptance: c.Acceptance, Paths: c.Paths, DoneWhen: c.DoneWhen, Class: lane.ClassRoutine}, it.Size)
	if len(missing) == 0 {
		return "ready to promote"
	}
	return "missing " + strings.ReplaceAll(strings.Join(missing, ", "), "_", " ")
}

// checksWords is the state of a pull request that no lane is working on now.
func (m Model) checksWords(p *foreman.SnapshotPR) seg {
	t, g := m.theme, m.theme.Glyphs
	if g.Name == "plain" {
		g.Pending = "*"
	}
	switch c := p.Checks; {
	case len(c.Failing) > 0:
		return t.red(g.Fail + " Failed " + clean(strings.Join(c.Failing, ", ")))
	case p.Verdict == verdictNoStart:
		return t.red(g.Fail + " CI never started")
	case c.Counted > 0 && c.Passed >= c.Counted:
		return t.green(g.Pass + " Checks passed")
	case c.Counted > 0 && len(c.NotStarted) >= c.Counted:
		return t.dim("Checks not started yet")
	case c.Counted > 0:
		return t.blue(g.Pending + " Checks running")
	}
	return t.dim(orElse(clean(p.Reason), "in review"))
}

// laneWork is what the item's lane is doing by the latest thing its stream shows, "" when it
// shows no turn under way; since is the start of a full verify, zero for anything else.
func (m Model) laneWork(it view.Item) (what string, since time.Time) {
	b := m.facts[it.ID].doing
	if b.Kind == BlockCard { // the turn is over: only its Stop hook may still run the verify
		for _, e := range m.v.Events { // newest first
			if e.Item == it.ID {
				if e.Kind == view.EventVerifyStarted {
					return "Full verify", e.Time
				}
				break
			}
		}
		return "", since
	}
	if b.Kind != BlockTool || b.Status != ToolRunning {
		if b.at.IsZero() && b.Text == "" {
			return "", since // nothing read
		}
		return "Working", since
	}
	switch toolClass(b.Tool) {
	case classRead, classSearch:
		return "Reading", since
	case classEdit:
		return "Editing", since
	}
	if runsWhole(b.Text, m.verify) {
		return "Full verify", b.Started
	}
	if r := it.Telemetry; r != nil && len(r.Work) == len(r.Calls) {
		for i := len(r.Calls) - 1; i >= 0; i-- {
			if !r.Calls[i].Equal(b.Started) {
				continue
			}
			switch r.Work[i] {
			case view.WorkRead:
				return "Reading", since
			case view.WorkTest:
				return "Testing", since
			}
			break
		}
	}
	if b.Tool == "Bash" {
		return "Running a command", since
	}
	return "Running " + clean(b.Tool), since
}

// runsWhole says whether a call's one line runs the project's verify command as it is written,
// alone or among other commands. With more arguments it is another command.
func runsWhole(line, verify string) bool {
	verify = oneLineText(verify)
	if cut, ok := strings.CutSuffix(line, "..."); ok && len(cut) > summaryMax-10 && strings.HasPrefix(verify, cut) {
		return true // longer than a call's line is kept
	}
	i := strings.Index(line, verify)
	if verify == "" || i < 0 {
		return false
	}
	before, after := strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+len(verify):])
	starts := before == "" || strings.HasSuffix(before, "&&") || strings.HasSuffix(before, ";") || strings.HasSuffix(before, "(")
	return starts && (after == "" || strings.ContainsAny(after[:1], "&|;)>") || strings.HasPrefix(after, "2>"))
}
