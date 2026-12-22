package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/usage"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// The path line (docs/ui-design.md, "Lanes"): where a lane is on its way to the base branch,
// from its journal and the snapshot.

type pathStep int

const (
	stepClaimed pathStep = iota
	stepBuilding
	stepVerify
	stepPush
	stepCI
	stepApproval
	stepMerged
)

var stepNames = [...]string{"Claimed", "Building", "Verify", "Push", "CI", "Approval", "Merged"}

// The snapshot's verdicts; the UI does not import the watcher (imports_test.go). The board's
// statuses are in board.go.
const (
	verdictGreen    = "green"
	verdictRed      = "red"
	verdictNoStart  = "no-start"
	verdictDeadline = "deadline"
)

// lanePath is the step the lane is on and whether that step failed. working says the lane has
// given a sign of work, for one whose turns are not journaled. It says false when the journal
// holds no claim: then where the lane is is not known.
func lanePath(entries []journal.Entry, it view.Item, working bool) (step pathStep, failed, ok bool) {
	at := foreman.LastClaim(entries)
	if at < 0 {
		return 0, false, false
	}
	pushed := ""
	str := func(e journal.Entry, k string) string { s, _ := e.Fields[k].(string); return s }
	to := func(s pathStep, f bool) { step, failed = s, f }
	for _, e := range entries[at+1:] {
		switch e.Kind {
		case lanerec.KindClaimAborted:
			return 0, false, false
		case usage.KindHeadlessTurn, lanerec.KindWake, lanerec.KindReviewWake, lanerec.KindResumed, lanerec.KindEscalate:
			to(stepBuilding, false)
		case lanerec.KindVerifyFailed:
			to(stepVerify, true)
		case lanerec.KindFailure:
			// With a failure kind or a head it is CI's, which the snapshot says.
			if str(e, "failure_kind") == "" && str(e, "head") == "" {
				to(stepVerify, true)
			}
		case lanerec.KindVerifyPassed:
			// The same commit verified again after its push does not go back.
			if pushed == "" || str(e, "sha") != pushed {
				to(stepPush, false)
			}
		case lanerec.KindPrePRFailed, lanerec.KindPushFailed:
			to(stepPush, true)
		case lanerec.KindPush, lanerec.KindRebase, lanerec.KindCISeen:
			pushed = str(e, "sha")
			to(stepCI, false)
		case lanerec.KindReview:
			to(stepApproval, false)
		case lanerec.KindClose:
			if str(e, "status") == statusDone {
				to(stepMerged, false)
			}
		}
	}
	if step == stepClaimed && working {
		step = stepBuilding
	}
	// The snapshot's checks count only when they are of the commit last pushed.
	if p := it.PR; p != nil && p.Head != "" && p.Head == pushed && (step == stepCI || step == stepApproval) {
		switch p.Verdict {
		case verdictGreen:
			to(stepApproval, false)
		case verdictRed, verdictNoStart, verdictDeadline:
			to(stepCI, true)
		}
	}
	if it.Status == statusDone {
		to(stepMerged, false)
	}
	return step, failed, true
}

// viewItem is the View's item with the id.
func (m Model) viewItem(id string) view.Item {
	for _, g := range m.v.Groups {
		for _, it := range g.Items {
			if it.ID == id {
				return it
			}
		}
	}
	for _, c := range m.v.Columns {
		for _, it := range c.Items {
			if it.ID == id {
				return it
			}
		}
	}
	return view.Item{ID: id}
}

// pathLine is the open lane's path in w cells, "" when not known. Each step passed and the one
// the lane is on has a mark, so none depends on its colour. Where the whole path does not fit,
// only the step it is on is named.
func (m Model) pathLine(w int) string {
	if m.pane.log == nil || !m.pane.read {
		return ""
	}
	it := m.viewItem(m.pane.log.item)
	working := m.pane.out.Beat != nil || m.pane.out.Headless && len(m.pane.out.Blocks) > 0
	step, failed, ok := lanePath(m.pane.out.Journal, it, working)
	if !ok {
		return ""
	}
	t := m.theme
	pick := func(mark, ascii string) string {
		if t.Glyphs.Name == "plain" {
			return ascii
		}
		return mark
	}
	draw := func(s pathStep) string {
		name := stepNames[s]
		switch {
		case s < step || step == stepMerged:
			return t.Good.Render(pick(t.Glyphs.Pass, "+") + " " + name)
		case s > step:
			return t.Muted.Render(name)
		case it.Status == view.GroupNeedsYou:
			return t.NeedsYou.Render(t.Glyphs.NeedsYou + " " + name)
		case failed:
			return t.Alarm.Render(pick(t.Glyphs.Fail, "x") + " " + name)
		}
		return t.Title.Render(m.workingMark() + " " + name)
	}
	parts := make([]string, len(stepNames))
	for i := range parts {
		parts[i] = draw(pathStep(i))
	}
	for _, sep := range []string{" " + pick("\u203a", ">") + " ", " "} {
		if s := " " + strings.Join(parts, t.Muted.Render(sep)); ansi.StringWidth(s) <= w {
			return s
		}
	}
	return ansi.Truncate(" "+draw(step), w, t.Glyphs.Ellipsis)
}
