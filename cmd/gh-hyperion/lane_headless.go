package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/sandbox"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

// laneHeadlessCmd runs one turn of a headless lane. lane stop and the foreman signal this
// process, which then stops claude with all it started: claude runs in a process group of its
// own and would not hear a signal to this one.
func laneHeadlessCmd(args []string, stdout, stderr io.Writer) int {
	var dir, prompt string
	fs := flag.NewFlagSet("lane headless", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&prompt, "prompt", "", "what the turn is told (default: read the brief)")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	res, err := doLaneHeadless(ctx, dir, rest[0], prompt, stdout)
	if err != nil {
		fmt.Fprintln(stderr, "lane headless:", err)
		return 1
	}
	if !res.Passed {
		return 1
	}
	return 0
}

// runnerHandlers is what the runner does for its lane over the socket. The project and item
// are rec's, which the runner read from the state directory. env is what a verify sees.
func runnerHandlers(jr *journal.Journal, rec lanerec.Info, env []string, out io.Writer) *hook.Handlers {
	run := func(ctx context.Context, dir, command string, timeout time.Duration) (string, int, bool) {
		return hook.ShellEnv(ctx, dir, command, env, timeout)
	}
	return &hook.Handlers{
		Heartbeat: func(in hook.Input) error { return hook.Heartbeat(jr, rec, in) },
		Verify: func(ctx context.Context, session string) hook.Answer {
			return stopAnswer(ctx, jr, rec, session, run)
		},
		Report: func(ctx context.Context, reason string) (hook.Reported, error) {
			ctx, cancel := context.WithTimeout(ctx, reportWait)
			defer cancel()
			// The adapter is the main checkout's: the lane can edit its worktree's.
			res, err := fileReport(ctx, jr, rec, rec.Root, oneLine(reason, reportReasonMax), out)
			return hook.Reported{Item: res.Item, Line: res.Line, Moved: res.Moved, Commented: res.Commented}, err
		},
	}
}

// doLaneHeadless runs a turn from the lane's record in the state directory and the adapter of
// the project's main checkout, never from the worktree.
func doLaneHeadless(ctx context.Context, dir, item, prompt string, out io.Writer) (lane.TurnResult, error) {
	a, _, err := loadProject(dir)
	if err != nil {
		return lane.TurnResult{}, err
	}
	jr, err := journal.New("")
	if err != nil {
		return lane.TurnResult{}, err
	}
	rec, err := lane.ReadState(jr, a.Project.Name, item)
	if err != nil {
		return lane.TurnResult{}, err
	}
	if rec.Runner != lanerec.RunnerHeadless {
		return lane.TurnResult{}, fmt.Errorf("%s is not a headless lane", item)
	}
	// -C may name any directory of the project, a lane's worktree too, and the lane can edit
	// what is there: what the turn may run is the main checkout's to say.
	if a, _, err = loadProject(rec.Root); err != nil {
		return lane.TurnResult{}, err
	}
	var commands []string
	for _, c := range []string{a.Commands.Verify, a.Commands.PrePR} {
		expanded, err := adapter.ExpandRoot(c, rec.Root)
		if err != nil {
			return lane.TurnResult{}, err
		}
		commands = append(commands, expanded)
	}
	// The park is filed under the pool the claim gates look at.
	pool := rec.Harness
	if cfgDir, err := quota.DefaultConfigDir(); err == nil {
		if cfg, err := quota.LoadConfig(cfgDir); err == nil {
			if pools := harnessPools(cfg, rec.Harness); len(pools) > 0 {
				pool = pools[0]
			}
		}
	}
	// Only a host that opted in to the sandbox has the runner write for its lanes (ADR 0038).
	var serve *hook.Handlers
	if a.Host.Sandbox == sandbox.Bubblewrap {
		serve = runnerHandlers(jr, rec, lane.VerifyEnv(os.Environ(), rec), out)
	}
	return lane.RunTurn(ctx, lane.Turn{
		Serve: serve,
		Rec:   rec, Prompt: prompt, Limit: time.Duration(a.Deadlines.LaneTurnMinutes) * time.Minute,
		Token: readClaudeToken, Allow: lane.AllowPrefixes(lane.HeadlessAllow(commands...), a.Commands.LaneAllow),
		Journal: jr, Out: out, Environ: os.Environ(), Pool: pool,
	})
}
