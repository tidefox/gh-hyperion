package tui

import (
	"slices"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

var claimedTurn = []journal.Entry{entryAt(20*time.Minute, "claim"), entryAt(20*time.Minute, "headless_turn")}

// ownHook is a Stop hook's line with an id and what it wrote on standard error.
func ownHook(subtype string, ago int, id, stderr string) string {
	return hookLine(subtype, ago, map[string]any{"hook_id": id, "output": stderr, "stderr": stderr})
}

func TestTheOperatorsOwnStopHookIsNotDrawnAsTheVerify(t *testing.T) {
	const passed = "ok = Local verify   passed"
	stream := []string{lineTurn, ownHook("hook_started", 90, "bell", ""), ownHook("hook_started", 90, "ours", ""), ownHook("hook_response", 89, "bell", "")}
	open := func(more ...string) string {
		return plain(look{journal: claimedTurn, stream: append(slices.Clip(stream), more...)}.open(t, 100, 30))
	}
	has(t, open(), []string{"running = Local verify   before the turn ends", "1:30"}, []string{passed})
	has(t, open(ownHook("hook_response", 10, "ours", hook.VerifyMark+"\n")), []string{passed, "1m 20s"}, []string{"running = Local verify"})
	// Without its sign the two cannot be told apart.
	has(t, open(ownHook("hook_response", 10, "ours", "")), []string{"- = Local verify   no result"}, []string{passed})
	// A bell so short that it ended before ours began.
	stream = []string{lineTurn, ownHook("hook_started", 90, "bell", ""), ownHook("hook_response", 89, "bell", ""), ownHook("hook_started", 89, "ours", "")}
	has(t, open(), []string{"running = Local verify"}, []string{passed})
}
