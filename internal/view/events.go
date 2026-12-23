package view

import (
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/opbrief"
)

// The kinds of event a View lists beside opbrief's. The brief does not have them.
const (
	// These two are the stream's, so only the latest run of a headless lane has them.
	EventVerifyStarted = "verify-started" // the lane or its Stop hook began the full verify
	EventCommitted     = "committed"      // the lane's git commit succeeded

	EventWoken        = "woken"         // the foreman woke the lane: Detail is the kind of failure, Wake which wake for it this is
	EventReviewWoken  = "review-woken"  // ...for a reviewer's requested changes: Detail is the reviewer, Wake the round
	EventVerifyPassed = "verify-passed" // Detail is empty for the Stop hook's run, else pre_pr or rebase
	EventVerifyFailed = "verify-failed" // the Stop hook's run; the lane has another try, or a failed event follows
	EventPushed       = "pushed"        // a commit reached the pull request
	EventAsked        = "asked"         // the item went to Needs you with a question for the operator, in Detail
	EventReady        = "ready"         // CI is green and a human gate holds the item, as Detail says
	EventRuled        = "ruled"         // the operator answered: Detail is the answer
	EventOverridden   = "overridden"    // the operator lifted a Needs you: Detail is the reason
	EventParked       = "parked"        // the lane hit a usage limit: Detail is the pool
	EventResumed      = "resumed"       // ...and went on
	EventMerged       = "merged"        // the lane was closed on its merged pull request (any other close is opbrief.Closed)
	EventStopped      = "stopped"       // the operator ended the lane: Detail is the status its item went to
)

// eventOf names the journal entries a View lists that the brief leaves out or says less of.
func eventOf(e journal.Entry) (opbrief.Event, bool) {
	str := func(k string) string { s, _ := e.Fields[k].(string); return s }
	num := func(k string) int { n, _ := e.Fields[k].(float64); return int(n) }
	named := func(kind, detail string) (opbrief.Event, bool) {
		return opbrief.Event{Kind: kind, Detail: detail}, true
	}
	switch e.Kind {
	case lanerec.KindWake:
		return opbrief.Event{Kind: EventWoken, Detail: str("failure_kind"), Wake: num("n")}, true
	case lanerec.KindReviewWake:
		return opbrief.Event{Kind: EventReviewWoken, Detail: str("author"), Wake: num("round")}, true
	case lanerec.KindVerifyPassed:
		return named(EventVerifyPassed, str("source"))
	case lanerec.KindVerifyFailed:
		return named(EventVerifyFailed, "")
	case lanerec.KindPush:
		return named(EventPushed, "")
	case lanerec.KindRuling:
		return named(EventRuled, str("answer"))
	case lanerec.KindOverride:
		return named(EventOverridden, str("reason"))
	case lanerec.KindParked:
		return named(EventParked, str("pool"))
	case lanerec.KindResumed:
		return named(EventResumed, str("pool"))
	case lanerec.KindNeedsYou:
		switch str("failure_kind") {
		case foreman.KindRuling:
			return named(EventAsked, str("reason"))
		case foreman.KindGate:
			return named(EventReady, str("reason"))
		}
	case lanerec.KindClose:
		if stopped, _ := e.Fields["stopped"].(bool); stopped {
			return named(EventStopped, str("to"))
		}
		if closedMerged(e) {
			return named(EventMerged, "")
		}
	}
	return opbrief.Event{}, false
}

// streamEvents are the events the items' streams show, up to the time of the build.
func (b builder) streamEvents(v *View) []opbrief.Event {
	var out []opbrief.Event
	for _, c := range v.Columns {
		for _, it := range c.Items {
			if it.Telemetry == nil {
				continue
			}
			for _, m := range it.Telemetry.marks {
				if !m.at.After(b.now) {
					out = append(out, opbrief.Event{Time: m.at, Item: it.ID, Kind: m.kind})
				}
			}
		}
	}
	return out
}
