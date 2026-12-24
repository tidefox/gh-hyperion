package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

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

var stepNames = [...]string{"Claimed", "Building", "Verify", "Push", "CI", "Review", "Merged"}

// place is where the step's check runs, of one that is a check.
func (s pathStep) place() checkPlace {
	switch s {
	case stepVerify:
		return localCheck
	case stepCI:
		return cloudCheck
	}
	return noCheck
}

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
	pushed, tries := "", 0
	str := func(e journal.Entry, k string) string { s, _ := e.Fields[k].(string); return s }
	to := func(s pathStep, f bool) { step, failed = s, f }
	for _, e := range entries[at+1:] {
		switch e.Kind {
		case lanerec.KindClaimAborted:
			return 0, false, false
		case usage.KindHeadlessTurn, lanerec.KindWake, lanerec.KindReviewWake, lanerec.KindResumed, lanerec.KindEscalate:
			to(stepBuilding, false)
			tries = 0
		case lanerec.KindVerifyFailed:
			to(stepVerify, true)
			n, _ := e.Fields["try"].(float64)
			tries = int(n)
		case lanerec.KindFailure:
			// With a failure kind or a head it is CI's, which the snapshot says. After the last try
			// it is the verify's, whose step it leaves as it is. Any other says that the turn broke off.
			if endsTurn(e) && tries < lanerec.MaxVerifyTries {
				to(stepBuilding, true)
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

// lanePathNow is the open lane's step, and whether it failed; ok is false when that is not known.
func (m Model) lanePathNow() (step pathStep, failed, ok bool) {
	if m.pane.log == nil || !m.pane.read {
		return 0, false, false
	}
	return pathNow(m.pane.out, m.viewItem(m.pane.log.item), m.runs(m.isVerify))
}

// pathNow is the step of a lane with this output; verifying says that the full verify runs now.
func pathNow(o LaneOutput, it view.Item, verifying bool) (step pathStep, failed, ok bool) {
	working := o.Beat != nil || o.Headless && len(o.Blocks) > 0
	step, failed, ok = lanePath(o.Journal, it, working)
	switch {
	case !ok || step > stepVerify:
	case verifying:
		step, failed = stepVerify, false // the journal has it only once it ends
	case step == stepVerify && failed && o.wentOn():
		step, failed = stepBuilding, false // the first failure hands the turn back to the lane
	}
	return step, failed, ok
}

// endsTurn says whether a journal entry is of a turn that ended as failed: the Stop hook's, or the
// headless runner's. One with a failure kind or a head is of CI.
func endsTurn(e journal.Entry) bool {
	kind, _ := e.Fields["failure_kind"].(string)
	head, _ := e.Fields["head"].(string)
	return e.Kind == lanerec.KindFailure && kind == "" && head == ""
}

// inTurn says whether the lane's turn goes on. A headless lane's has ended with its card, or as
// the journal says; a pane lane's, as its heartbeat says: at a permission prompt it waits.
func (m Model) inTurn() bool { return m.pane.out.inTurn() }

func (o LaneOutput) inTurn() bool {
	if !o.Headless {
		return o.Beat != nil && o.Beat.Event != "Stop" && o.Beat.NotificationType != "permission_prompt"
	}
	if n := len(o.Blocks); n > 0 && o.Blocks[n-1].Kind == BlockCard {
		return false
	}
	for _, e := range slices.Backward(o.Journal) {
		switch {
		case e.Kind == usage.KindHeadlessTurn:
			return true
		case e.Kind == usage.KindTurnUsage, e.Kind == lanerec.KindClaim, endsTurn(e):
			return false
		}
	}
	return false
}

// wentOn says whether the lane's turn went on after the verify that failed last.
func (o LaneOutput) wentOn() bool {
	var failed time.Time
	for _, e := range o.Journal {
		if e.Kind == lanerec.KindVerifyFailed {
			failed = e.Time
		}
	}
	if !o.inTurn() {
		return false
	}
	if !o.Headless {
		return o.Beat.Time.After(failed)
	}
	n := len(o.Blocks)
	return n > 0 && !o.Blocks[n-1].hook && o.Blocks[n-1].at.After(failed)
}

// runs says whether a call that is as told runs now.
func (m Model) runs(as func(LaneBlock) bool) bool {
	return slices.ContainsFunc(m.pane.out.Blocks[m.lastTurn():], func(b LaneBlock) bool {
		return b.Kind == BlockTool && b.Status == ToolRunning && as(b)
	})
}

// pathLine is the open lane's path in w cells, "" when not known. Every step has a mark, so none
// depends on its colour. Where the conversation has the screen to itself, or the whole path does
// not fit, only the step the lane is on is named, and what is done of the item stands at the end.
func (m Model) pathLine(w int) string {
	step, failed, ok := m.lanePathNow()
	if !ok {
		return ""
	}
	t, g, on := m.theme, m.theme.Glyphs, m.theme.Colours.Background
	it := m.viewItem(m.pane.log.item)
	mark := m.stepMark(it, step, failed)
	if m.sideBySide() {
		var whole []seg
		for i, s := range m.pathSteps(it, step, failed) {
			if i > 0 {
				whole = append(whole, t.border(" "+g.Line+" "))
			}
			whole = append(whole, s...)
		}
		if segsWidth(whole) <= w {
			return t.line(w, on, whole, nil)
		}
	}
	name := mark
	name.s = " " + stepNames[step]
	left := []seg{t.green(strings.Repeat(g.cell(g.Pass), int(step))), t.text(" "), mark.strong(), name.strong(),
		t.dim(" " + strings.Repeat(g.Open, len(stepNames)-1-int(step)))}
	if step == 0 {
		left = left[2:]
	}
	var right []seg
	if len(it.Checks) > 0 {
		right = []seg{t.second(checksMet(it.Checks) + " done")}
	}
	return t.line(w, on, left, right)
}

// checksMet is how many of the checks are met, of how many.
func checksMet(checks []view.Check) string {
	met := 0
	for _, c := range checks {
		if c.State == view.CheckMet {
			met++
		}
	}
	return fmt.Sprintf("%d of %d", met, len(checks))
}

// stepMark is the mark of the step a lane is on.
func (m Model) stepMark(it view.Item, step pathStep, failed bool) seg {
	t, g := m.theme, m.theme.Glyphs
	switch {
	case step == stepMerged:
		return t.green(g.cell(g.Pass))
	case m.needOf(it) != needNone:
		return t.needMark(m.needOf(it))
	case failed:
		return t.red(g.cell(g.Fail))
	}
	return t.ran(step.place(), g.cell(g.Pending))
}

// pathSteps is every step of a lane's path with its mark: passed, the one it is on, or ahead.
func (m Model) pathSteps(it view.Item, step pathStep, failed bool) [][]seg {
	t, g := m.theme, m.theme.Glyphs
	out := make([][]seg, len(stepNames))
	for i, name := range stepNames {
		s := pathStep(i)
		switch {
		case s == step:
			out[i] = []seg{m.stepMark(it, step, failed), t.text(" ")}
		case s < step:
			out[i] = []seg{t.green(g.cell(g.Pass)), t.text(" ")}
		default:
			out[i] = []seg{t.dim(g.Open + " ")}
		}
		if mark := t.placeMark(s.place()); mark.s != "" {
			out[i] = append(out[i], mark, t.text(" "))
		}
		switch {
		case s == step:
			out[i] = append(out[i], t.bold(name))
		case s < step:
			out[i] = append(out[i], t.second(name))
		default:
			out[i] = append(out[i], t.dim(name))
		}
	}
	return out
}

// closing is what an idle lane waits for, with its mark; "" while it works, and where the journal
// does not say. It is the last line of the conversation.
func (m Model) closing() (mark seg, words string) {
	t, g, now := m.theme, m.theme.Glyphs, m.now()
	mark = t.dim(g.Open)
	if m.pane.log == nil || !m.pane.read {
		return mark, ""
	}
	entries := m.pane.out.Journal
	// What the operator's own session spends meanwhile is not known here.
	idle := " Nothing is being spent while this waits."
	if foreman.Operator(entries) {
		idle = ""
	}
	it := m.viewItem(m.pane.log.item)
	if it.Status == view.GroupNeedsYou {
		if m.choice.answer != "" {
			return mark, ""
		}
		if m.inTurn() {
			return t.blue(g.cell(g.Pending)), "Its turn has not ended yet."
		}
		return mark, "Paused." + idle
	}
	if m.runs(func(LaneBlock) bool { return true }) {
		return mark, ""
	}
	if p, ok := foreman.ActivePark(entries); ok {
		words = "Parked at a usage limit."
		if p.ResetAt.After(now) {
			words += " It goes on after the reset, " + localTime(p.ResetAt, now) + "."
		}
		return mark, words
	}
	if foreman.Held(entries) {
		return mark, "Held by you, until you release it."
	}
	step, failed, ok := m.lanePathNow()
	switch {
	case !ok:
	case step == stepMerged:
		return t.green(g.Pass), "Merged."
	case step == stepApproval:
		return t.needMark(needReview), "Waiting for your review, on GitHub." + idle
	case step == stepCI && failed:
		return t.red(g.Fail + " " + g.Cloud), "CI failed. The foreman takes it from here."
	case step == stepCI:
		if p := it.PR; p != nil && p.Head != "" && p.Head == foreman.Pushed(entries) && p.Checks.Counted > 0 {
			return t.cloud(g.Cloud), fmt.Sprintf("Waiting for CI, %d of %d checks passed.%s", p.Checks.Passed, p.Checks.Counted, idle)
		}
		return t.cloud(g.Cloud), "Waiting for CI." + idle
	case step == stepPush && !failed:
		return mark, "Verified. The push comes next."
	}
	return mark, ""
}

// lastTurn is the first block of the latest turn.
func (m Model) lastTurn() int {
	for i := len(m.pane.out.Blocks) - 1; i >= 0; i-- {
		if m.pane.out.Blocks[i].Kind == BlockTurn {
			return i
		}
	}
	return 0
}

// localTime is a time as the operator's clock has it, with its date when that is another day.
func localTime(at, now time.Time) string {
	at, now = at.Local(), now.Local()
	if at.YearDay() != now.YearDay() || at.Year() != now.Year() {
		return at.Format("Jan 2 15:04")
	}
	return at.Format("15:04")
}
