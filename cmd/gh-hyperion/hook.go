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
	"github.com/tidefox/gh-hyperion/internal/conductor"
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
      lane each does nothing and exits 0. They never touch the board.
  gh-hyperion hook conductor-guard --hyp <path>
      The operator's conversation's PreToolUse hook (docs/adapter.md, "The conversation"):
      refuses every tool call but a file read or a named hyp read. Exit 2, which blocks the
      call, when it cannot judge it.`

// verifyRunner runs the verify command; tests replace it.
var verifyRunner hook.Runner = hook.ShellRunner

func hookCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage:\n"+hookUsage)
		return 2
	}
	switch args[0] {
	case "heartbeat", "no-wait", "verify":
	case "conductor-guard":
		return conductorGuard(args[1:], stdin, stdout, stderr)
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
	if socket := os.Getenv(hook.SocketEnv); socket != "" {
		askRunner(args[0], socket, in, stdout, stderr)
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
				fmt.Fprintln(stderr, hook.VerifyMark)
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
		fmt.Fprintln(stderr, hook.VerifyMark)
		ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
		defer cancel()
		stdout.Write(stopAnswer(ctx, jr, rec, in.SessionID, verifyRunner).JSON())
	}
	return 0
}

// stopAnswer is the Stop hook's work, done by the hook itself or by the lane's runner.
func stopAnswer(ctx context.Context, jr *journal.Journal, rec lanerec.Info, session string, run hook.Runner) hook.Answer {
	if msg := adapterSkew(rec); msg != "" {
		// Not the lane's fault, and not a verify try: nothing is journaled as a failure.
		hook.WriteBeat(jr, rec, hook.Beat{Event: "Stop", Session: session})
		return hook.Answer{Notice: msg}
	}
	return hook.Verify(ctx, jr, rec, session, run)
}

// askRunner is a lane hook where the runner serves a socket: the state directory is not the
// hook's to see, so it asks. no-wait needs nothing from it. A verify that cannot be asked
// for writes no verdict, which the runner takes as a failed turn.
func askRunner(name, socket string, in hook.Input, stdout, stderr io.Writer) {
	switch name {
	case "no-wait":
		if why := hook.NoWait(in.ToolName, in.ToolInput); why != "" {
			stdout.Write(hook.DenyJSON(why))
		}
	case "heartbeat":
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := hook.Ask(ctx, socket, hook.Request{
			Op: hook.OpHeartbeat, Event: in.Event, Session: in.SessionID, Tool: in.ToolName,
			NotificationType: in.NotificationType, Message: in.Message,
		})
		if err != nil {
			fmt.Fprintln(stderr, "hook heartbeat:", err)
		}
	case "verify":
		fmt.Fprintln(stderr, hook.VerifyMark)
		r, err := hook.Ask(context.Background(), socket, hook.Request{Op: hook.OpVerify, Session: in.SessionID})
		if err != nil {
			stdout.Write(hook.Answer{Notice: "hyperion: verify did not run: " + err.Error()}.JSON())
			return
		}
		stdout.Write(hook.Answer{Block: r.Block, Reason: r.Reason, Notice: r.Notice}.JSON())
	}
}

// reportToRunner is `hyp lane report` where the runner serves a socket.
func reportToRunner(ctx context.Context, socket, reason string) (needsYouResult, error) {
	r, err := hook.Ask(ctx, socket, hook.Request{Op: hook.OpReport, Reason: reason})
	var res needsYouResult
	if r.Report != nil {
		res = needsYouResult{Item: r.Report.Item, Line: r.Report.Line, Moved: r.Report.Moved, Commented: r.Report.Commented}
	}
	return res, err
}

// conductorGuard is the conversation's PreToolUse hook (internal/conductor). Unlike a lane's
// hooks it fails closed: exit 2 blocks the tool call when the hook cannot judge it.
func conductorGuard(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hook conductor-guard", flag.ContinueOnError)
	fs.SetOutput(stderr)
	hyp := fs.String("hyp", "", "the hyp binary the conversation may run")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *hyp == "" {
		fmt.Fprintln(stderr, "usage:\n"+hookUsage)
		return 2
	}
	in, err := hook.ReadInput(stdin)
	if err != nil || in.ToolName == "" {
		fmt.Fprintln(stderr, "hook conductor-guard: no tool call to judge, so it is refused")
		return 2
	}
	if why := conductor.Guard(*hyp, in.ToolName, in.ToolInput); why != "" {
		stdout.Write(hook.RefuseJSON(why))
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
