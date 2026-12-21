package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const hookUsage = `  gh-hyperion hook heartbeat [--project p --item i]
  gh-hyperion hook no-wait [--project p --item i]
  gh-hyperion hook verify [--project p --item i]
      Lane hooks, run by the harness inside a lane's worktree with its hook JSON on
      standard input (Claude Code's contract; docs/adapter.md has the settings).
      The lane's settings file names its project and item with --project and --item; the hook
      reads the lane's record from the state directory, never from the worktree, and a verify
      that cannot read it fails the lane.
      heartbeat (PostToolUse, Notification) records the lane's last sign of life.
      no-wait (PreToolUse) refuses sleep loops, CI watch commands and scheduling tools:
      "end your turn; the foreman will wake you". verify (Stop) runs the adapter's
      commands.verify; the first failure blocks the stop and hands the agent the output,
      the second ends the turn as failed. Without --project and --item, a hook finds its
      lane by the harness's directory among the records in the state directory; outside a
      lane each does nothing and exits 0. They never touch the board.`

// verifyRunner runs the verify command; tests replace it.
var verifyRunner hook.Runner = hook.ShellRunner

func hookCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage:\n"+hookUsage)
		return 2
	}
	switch args[0] {
	case "heartbeat", "no-wait", "verify":
	default:
		fmt.Fprintln(stderr, "usage:\n"+hookUsage)
		return 2
	}
	var project, item string
	fs := flag.NewFlagSet("hook "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&project, "project", "", "the lane's project (the adapter's project.name)")
	fs.StringVar(&item, "item", "", "the lane's board item ID")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 || (project == "") != (item == "") {
		fmt.Fprintln(stderr, "usage:\n"+hookUsage)
		return 2
	}
	in, err := hook.ReadInput(stdin)
	if err != nil {
		// A hook that cannot read its input must not stop the agent.
		fmt.Fprintln(stderr, "hook "+args[0]+":", err)
		return 0
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "hook "+args[0]+":", err)
		return 0
	}
	var rec lanerec.Info
	if project != "" {
		// The settings file, which the agent cannot reach, named the lane: the record is the
		// one in the state directory. no-wait needs no record, so it works without one.
		if rec, err = lanerec.ReadState(jr, project, item); err != nil && args[0] != "no-wait" {
			if args[0] == "verify" {
				stdout.Write(hook.NoRecord(jr, project, item, err).JSON())
				return 0
			}
			fmt.Fprintln(stderr, "hook "+args[0]+":", err)
			return 0
		}
	} else {
		dir := in.Cwd
		if dir == "" {
			dir, _ = os.Getwd()
		}
		if rec, err = lanerec.FindState(jr, dir); errors.Is(err, lanerec.ErrNoLane) {
			return 0
		} else if err != nil {
			fmt.Fprintln(stderr, "hook "+args[0]+":", err)
			return 0
		}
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
		if msg := adapterSkew(rec); msg != "" {
			// Not the lane's fault, and not a verify try: nothing is journaled as a failure.
			hook.WriteBeat(jr, rec, hook.Beat{Event: "Stop", Session: in.SessionID})
			stdout.Write(hook.Answer{Notice: msg}.JSON())
			return 0
		}
		ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
		defer cancel()
		stdout.Write(hook.Verify(ctx, jr, rec, in.SessionID, verifyRunner).JSON())
	}
	return 0
}

// skewMessage is what the foreman and the lane hooks say when main's adapter does not load:
// the usual cause is an adapter merged for a newer hyp than the one running.
const skewMessage = "the adapter on main is newer than this hyp, rebuild it"

// adapterSkew loads the adapter from the lane's project root, as verify does, and returns the
// notice for an adapter this hyp cannot read (an unknown key or a value it rejects): verify did
// not run, and the lane's tries are untouched. It returns "" when the adapter loads, and when
// it cannot be found at all, which verify reports as it always has.
func adapterSkew(rec lanerec.Info) string {
	if rec.Root == "" {
		return ""
	}
	_, _, err := adapter.Load(rec.Root)
	var bad *adapter.Errors
	if !errors.As(err, &bad) {
		return ""
	}
	return "hyperion: verify did not run: " + skewMessage + " (this does not count against the lane's tries; end your turn and the operator will rebuild hyp):\n" + bad.Error()
}
