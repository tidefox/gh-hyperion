package tui

import (
	"slices"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

const (
	pausedWords    = "Paused. Nothing is being spent while this waits."
	finishingWords = "Its turn has not ended yet."
)

// A lane that asks in the middle of a turn goes on with it: it is paused once the turn ended.
func TestALaneThatAsksIsPausedOnlyWhenItsTurnEnded(t *testing.T) {
	asked := append(slices.Clip(claimedTurn), entryAt(5*time.Minute, lanerec.KindNeedsYou, "failure_kind", "blocked", "reason", "Which cache?"))
	stream := []string{lineTurn, sayLine(290, "I ask, and go on.")}
	for name, c := range map[string]struct {
		journal []journal.Entry
		stream  []string
		paused  bool
	}{
		"a call runs":        {asked, append(slices.Clip(stream), hookLine("hook_started", 60, nil)), false},
		"between two calls":  {asked, stream, false},
		"the turn ended":     {asked, append(slices.Clip(stream), lineResult), true},
		"its use is counted": {append(slices.Clip(asked), entryAt(time.Minute, "headless_usage")), stream, true},
		"it was cut short":   {append(slices.Clip(asked), entryAt(time.Minute, "failure", "reason", "claude -p did not end cleanly: exit status 1")), stream, true},
		"no turn began":      {append(claimedTurn[:1:1], asked[2]), nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			s := plain(look{journal: c.journal, stream: c.stream, item: view.Item{Status: view.GroupNeedsYou}}.open(t, 100, 40))
			if c.paused {
				has(t, s, []string{pausedWords}, []string{finishingWords})
			} else {
				has(t, s, []string{finishingWords}, []string{"Paused"})
			}
		})
	}
}

func TestThePathShowsAFailedVerifyOnlyWhileNothingComesAfterIt(t *testing.T) {
	const building, verifying, failing = "* Building", "* Verify", "x Verify"
	failed := append(slices.Clip(claimedTurn), entryAt(100*time.Second, lanerec.KindVerifyFailed, "try", 1, "output", "FAIL"))
	stream := []string{lineTurn, hookLine("hook_started", 200, nil),
		hookLine("hook_response", 99, map[string]any{"output": `{"decision":"block","reason":"verify failed (try 1 of 2)"}`})}
	fixing := append(slices.Clip(stream), sayLine(80, "I fix it."))
	for name, c := range map[string]struct {
		journal []journal.Entry
		stream  []string
		want    string
	}{
		"just failed":     {failed, stream, failing},
		"the lane fixes":  {failed, fixing, building},
		"the next runs":   {failed, append(slices.Clip(fixing), bash(20, "v", lookVerify)), verifying},
		"the second fail": {append(slices.Clip(failed), entryAt(10*time.Second, lanerec.KindVerifyFailed, "try", 2), entryAt(10*time.Second, "failure", "reason", "verify failed 2 times")), append(slices.Clip(fixing), lineResult), failing},
		// The harness gave up, not the verify.
		"claude ended":          {append(slices.Clip(claimedTurn), entryAt(10*time.Second, "failure", "reason", "claude -p did not end cleanly: exit status 1")), []string{lineTurn}, "x Building"},
		"claude ended in a fix": {append(slices.Clip(failed), entryAt(10*time.Second, "failure", "reason", "claude -p did not end cleanly: exit status 1")), fixing, "x Building"},
	} {
		t.Run(name, func(t *testing.T) {
			has(t, plain(look{journal: c.journal, stream: c.stream}.open(t, 100, 30)), []string{c.want}, nil)
		})
	}
}
