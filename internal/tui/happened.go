package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/opbrief"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The events of "What just happened", each a mark and a sentence.

// eventWords says what the event at i of the View's was.
func (m Model) eventWords(i int) (seg, string) {
	t, e := m.theme, m.v.Events[i]
	work, blocked, review := t.blue(t.Glyphs.Pending), t.needMark(needBlocked), t.needMark(needReview)
	good, bad := t.green(t.Glyphs.Pass), t.red(t.Glyphs.Fail)
	if t.Glyphs.Name == "plain" { // one cell each
		work.s, good.s, bad.s = "*", "+", "x"
	}
	verify := work
	verify.fg = t.Colours.Local
	because := func(s string) string {
		if d := clean(e.Detail); d != "" {
			return s + ": " + d
		}
		return s
	}
	switch e.Kind {
	case opbrief.Claimed:
		return work, "claimed by " + m.claimedBy(i)
	case view.EventVerifyStarted:
		return verify, "started the local verify"
	case view.EventVerifyPassed:
		return good, "passed the local verify"
	case view.EventVerifyFailed:
		return bad, "failed the local verify"
	case view.EventCommitted:
		return good, "committed"
	case view.EventPushed:
		if e.PR > 0 {
			return good, fmt.Sprintf("pushed to PR #%d", e.PR)
		}
		return good, "pushed"
	case view.EventWoken:
		return bad, wakeCause(clean(e.Detail)) + ", woken " + times(e.Wake)
	case view.EventReviewWoken:
		return work, "woken for the changes " + orElse(clean(e.Detail), "a reviewer") + " asked for"
	case view.EventAsked:
		return blocked, "blocked: asked you a question"
	case view.EventReady:
		return review, "is ready to review"
	case opbrief.NeedsYou:
		return blocked, because("blocked")
	case view.EventRuled:
		return good, because("has your answer")
	case view.EventOverridden:
		return good, because("sent on by you")
	case view.EventParked:
		return work, "parked at a usage limit"
	case view.EventResumed:
		return work, "went on after the usage limit"
	case opbrief.InReview:
		return good, "passed CI, now in review"
	case view.EventMerged:
		return good, "merged"
	case opbrief.Closed:
		return good, "closed"
	case view.EventStopped:
		if to := clean(e.Detail); to != "" {
			return bad, "stopped by you, back to " + to
		}
		return bad, "stopped by you"
	case opbrief.Failed:
		return bad, because("failed")
	}
	return t.dim("-"), because(strings.ReplaceAll(clean(e.Kind), "-", " "))
}

// claimedBy names the lane of the claim at i. The event does not say it: the board does, for an
// item's latest claim while its lane runs.
func (m Model) claimedBy(i int) string {
	e := m.v.Events[i]
	if e.Detail == "operator-run" {
		return "you"
	}
	later := slices.ContainsFunc(m.v.Events[:i], func(o view.Event) bool { return o.Item == e.Item && o.Kind == opbrief.Claimed })
	if l := slices.IndexFunc(m.v.Lanes, func(l view.Lane) bool { return l.Item == e.Item }); l >= 0 && !later && m.v.Lanes[l].Slot != "" {
		return "lane " + clean(m.v.Lanes[l].Slot)
	}
	return "a lane"
}

// wakeCause is a failure kind (internal/watch, internal/foreman) as what went wrong.
func wakeCause(kind string) string {
	switch kind {
	case "ci_failed", verdictRed:
		return "failed CI"
	case "conflict":
		return "conflicts with its base"
	case "verify_failed":
		return "failed the local verify"
	case "choked":
		return "went silent"
	case "":
		return "stopped short"
	}
	return "had " + strings.ReplaceAll(kind, "_", " ")
}

// times is a count of wakes, of which an event is at least one.
func times(n int) string {
	switch {
	case n <= 1:
		return "once"
	case n == 2:
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}
