package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const hookUsage = `  gh-hyperion hook heartbeat
  gh-hyperion hook no-wait
  gh-hyperion hook verify
      Lane hooks, run by the harness inside a lane's worktree with its hook JSON on
      standard input (Claude Code's contract; docs/adapter.md has the settings).
      heartbeat (PostToolUse, Notification) records the lane's last sign of life.
      no-wait (PreToolUse) refuses sleep loops, CI watch commands and scheduling tools:
      "end your turn; the foreman will wake you". verify (Stop) runs the adapter's
      commands.verify; the first failure blocks the stop and hands the agent the output,
      the second ends the turn as failed. Outside a lane (no .hyperion/lane.json above
      the harness's directory) each does nothing and exits 0. They never touch the board.`

// verifyRunner runs the verify command; tests replace it.
var verifyRunner hook.Runner = hook.ShellRunner

func hookCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+hookUsage)
		return 2
	}
	switch args[0] {
	case "heartbeat", "no-wait", "verify":
	default:
		fmt.Fprintln(stderr, "usage:\n"+hookUsage)
		return 2
	}
	in, err := hook.ReadInput(stdin)
	if err != nil {
		// A hook that cannot read its input must not stop the agent.
		fmt.Fprintln(stderr, "hook "+args[0]+":", err)
		return 0
	}
	dir := in.Cwd
	if dir == "" {
		dir, _ = os.Getwd()
	}
	rec, err := lanerec.FindRecord(dir)
	if errors.Is(err, lanerec.ErrNoLane) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "hook "+args[0]+":", err)
		return 0
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "hook "+args[0]+":", err)
		return 0
	}
	switch args[0] {
	case "heartbeat":
		if err := hook.Heartbeat(jr, rec, in); err != nil {
			fmt.Fprintln(stderr, "hook heartbeat:", err)
		}
	case "no-wait":
		if why := hook.NoWait(in.ToolName, in.ToolInput); why != "" {
			stdout.Write(hook.DenyJSON(why))
		}
	case "verify":
		ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
		defer cancel()
		stdout.Write(hook.Verify(ctx, jr, rec, in.SessionID, verifyRunner).JSON())
	}
	return 0
}
