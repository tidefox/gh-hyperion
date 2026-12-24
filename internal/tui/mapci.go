package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// An item's CI on its card (docs/ui-design.md, "Map"), from the snapshot's reading of its pull
// request and the lane's journal.

type ciState int

const (
	ciNone    ciState = iota // there is nothing to say of it
	ciUnknown                // pushed a while ago, and nobody has read its checks since
	ciQueued                 // no check has begun
	ciRuns
	ciPassed
	ciFailed
	ciStuck // it did not start, did not end in time or cannot run
)

// ciNow is the CI of the commit an item's lane pushed last.
type ciNow struct {
	state           ciState
	passed, counted int       // counted is 0 when no count is known
	failing         []string  // the names of the failed checks
	why             string    // what is wrong when it is stuck
	since           time.Time // the push, zero when not known
	seen            time.Time // when it was read, where that is too long ago to say that it runs now
}

// ciOf is the item's CI. While the lane works on its next commit there is none.
func (m Model) ciOf(it view.Item) ciNow {
	f, p := m.facts[it.ID], it.PR
	needsYou := it.Status == view.GroupNeedsYou
	switch {
	case !needsYou && it.Status != statusWorking && it.Status != statusInReview,
		f.pathKnown && f.step != stepCI && f.step != stepApproval,
		!f.pathKnown && (p == nil || f.inTurn || it.Status == statusWorking):
		return ciNow{}
	}
	c := ciNow{since: f.pushed}
	if p == nil || f.pathKnown && p.Head != f.head { // not read since the push
		switch {
		case f.pathKnown && f.step == stepCI && f.failed:
			c.state = ciFailed
		case needsYou || f.step != stepCI:
			return ciNow{}
		case !f.pushed.IsZero() && m.now().Sub(f.pushed) > view.DefaultStaleAfter:
			c.state = ciUnknown
		default:
			c.state = ciRuns
		}
		return c
	}
	n := p.Checks
	c.passed, c.counted, c.failing = n.Passed, n.Counted, n.Failing
	stuck := func(why string) { c.state, c.why = ciStuck, why }
	switch {
	case p.DidNotRun():
		stuck("CI did not run")
	case len(n.Failing) > 0:
		c.state = ciFailed
	case p.Verdict == verdictNoStart:
		stuck("CI never started")
	case p.Verdict == verdictDeadline:
		stuck("CI not done in time")
	case p.Verdict == verdictRed: // no check failed: the pull request itself is in the way
		why, _, _ := strings.Cut(clean(p.Reason), ";")
		stuck(orElse(why, "CI failed"))
	case p.Verdict == verdictGreen, n.Counted > 0 && n.Passed >= n.Counted:
		c.state = ciPassed
	case f.pathKnown && f.failed:
		c.state = ciFailed
	case n.Counted == 0, len(n.NotStarted) >= n.Counted:
		c.state = ciQueued
	default:
		c.state = ciRuns
	}
	if (c.state == ciRuns || c.state == ciQueued) && !p.Seen.IsZero() && m.now().Sub(p.Seen) > view.DefaultStaleAfter {
		c.seen = p.Seen
	}
	return c
}

// alone says whether CI is what the card is about: nobody works on the item or is asked.
func (c ciNow) alone(m Model, it view.Item) bool {
	f := m.facts[it.ID]
	return c.state != ciNone && m.needOf(it) == needNone && !f.inTurn && !f.parked && f.latest != verifyingNow
}

// goesOn says whether it runs now, as far as anyone knows.
func (c ciNow) goesOn() bool { return c.state == ciRuns && c.seen.IsZero() }

// share is the part of the checks that is done, -1 when it is not known or none runs.
func (c ciNow) share() float64 {
	if c.state != ciRuns || c.counted == 0 {
		return -1
	}
	return float64(c.passed) / float64(c.counted)
}

func (c ciNow) title() string {
	return [...]string{"", "CI not read yet", "CI not started yet", "CI running", "CI passed", "CI failed", c.why}[c.state]
}

// count is the checks passed of all, "" where that is not known or says nothing.
func (c ciNow) count() string {
	if c.counted == 0 || c.state == ciQueued || c.state == ciFailed || c.state == ciStuck && c.passed == 0 {
		return ""
	}
	return fmt.Sprintf("%d of %d", c.passed, c.counted)
}

// age is how long it has run since the push, or how old the reading is.
func (c ciNow) age(now time.Time) string {
	switch {
	case !c.seen.IsZero():
		return "seen " + formatAge(now.Sub(c.seen)) + " ago"
	case c.state == ciRuns && !c.since.IsZero():
		return formatAge(now.Sub(c.since))
	}
	return ""
}

// colour is a text in the colour of its state.
func (c ciNow) colour(t Theme, s string) seg {
	switch c.state {
	case ciRuns:
		return t.cloud(s)
	case ciPassed:
		return t.green(s)
	case ciFailed, ciStuck:
		return t.red(s)
	}
	return t.second(s)
}

// says is as much of it as n lines of w cells hold whole.
func (c ciNow) says(m Model, w, n int) seg {
	parts := func(s ...string) string {
		var out []string
		for _, p := range s {
			if p != "" {
				out = append(out, p)
			}
		}
		return strings.Join(out, "  ")
	}
	title, count, age := c.title(), c.count(), c.age(m.now())
	tries := []string{parts(title, count, age)}
	if c.seen.IsZero() && count != "" {
		tries = append(tries, parts(title, count), title+" "+count) // the narrowest card holds the last
	}
	tries = append(tries, parts(title, age)) // that a reading is old matters more than its count
	if len(c.failing) > 0 && c.state == ciFailed {
		first := clean(c.failing[0])
		tries = []string{parts(title, clean(strings.Join(c.failing, ", ")))}
		if more := len(c.failing) - 1; more > 0 {
			tries = append(tries, fmt.Sprintf("%s  %s +%d", title, first, more), fmt.Sprintf("%s  %d checks", title, more+1))
		}
	}
	if c.state == ciRuns { // short enough for one, and no line for its age alone
		n = 1
	}
	// The mark of the cloud stands before it, but where the words alone fill the room.
	for _, s := range tries {
		for _, s := range []seg{m.theme.placed(cloudCheck, c.colour(m.theme, s)), c.colour(m.theme, s)} {
			if len(wrapText(s.s, max(1, w))) <= n {
				return s
			}
		}
	}
	return c.colour(m.theme, title)
}

// mark is the mark of its state. Its disc is no other's, so that one line an item tells it from a
// lane at work.
func (c ciNow) mark(m Model) seg {
	t, g := m.theme, m.theme.Glyphs
	switch c.state {
	case ciRuns:
		discs := []rune("\u25d0\u25d3\u25d1\u25d2") // ◐◓◑◒
		if g.Name == "plain" {
			discs = []rune("%")
		}
		i := 0
		if m.moving() && c.goesOn() {
			i = m.beat(4*frameWork) % len(discs)
		}
		return t.cloud(string(discs[i]))
	case ciPassed:
		return t.green(g.cell(g.Pass))
	case ciFailed, ciStuck:
		return t.red(g.cell(g.Fail))
	}
	return t.dim(g.Open)
}

// step is it as a step of the lane's.
func (c ciNow) step(now time.Time) laneStep {
	s := laneStep{title: c.title(), note: c.count(), at: cloudCheck}
	switch c.state {
	case ciRuns:
		s.state = stepRuns
		if c.seen.IsZero() {
			s.began = c.since
		}
	case ciFailed, ciStuck:
		s.state = stepBroke
	case ciUnknown, ciQueued:
		s.state = stepWaits
	}
	if c.state == ciFailed {
		s.note = clean(strings.Join(c.failing, ", "))
	}
	if !c.seen.IsZero() {
		s.note = strings.TrimPrefix(s.note+", "+c.age(now), ", ")
	}
	return s
}

// footBar is the bar at a card's foot: the share it shows, -1 for a light that goes to and fro,
// and whether there is one. A full verify's comes first, by its time, then that of the checks,
// which stands there without motion too.
func (m Model) footBar(it view.Item) (share float64, ok bool) {
	now := workNone
	if m.moving() {
		now = m.workOn(it)
	}
	if now == workLane && m.facts[it.ID].latest == verifyingNow {
		return m.cardState(it).share, true
	}
	if share = m.ciOf(it).share(); share >= 0 {
		return share, true
	}
	if now == workLane {
		share = m.cardState(it).share
	}
	return share, now != workNone
}

// pushedLast is the commit the lane's latest run pushed last, and when the clock of its checks began.
func pushedLast(entries []journal.Entry) (head string, at time.Time) {
	for _, e := range foreman.Run(entries) {
		if e.Kind != lanerec.KindPush && e.Kind != lanerec.KindRebase && e.Kind != lanerec.KindCISeen {
			continue
		}
		if sha, _ := e.Fields["sha"].(string); sha != head {
			head, at = sha, e.Time
		}
	}
	return head, at
}
