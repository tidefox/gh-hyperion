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
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

// laneHeadlessCmd runs one turn of a headless lane in its pane. Closing the pane (lane stop,
// the foreman) signals this process, which then stops claude with all it started: claude runs
// in a process group of its own and would not hear the terminal.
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
	if cfgDir, err := configDir(); err == nil {
		if cfg, err := quota.LoadConfig(cfgDir); err == nil {
			if pools := harnessPools(cfg, rec.Harness); len(pools) > 0 {
				pool = pools[0]
			}
		}
	}
	return lane.RunTurn(ctx, lane.Turn{
		Rec: rec, Prompt: prompt, Limit: time.Duration(a.Deadlines.LaneTurnMinutes) * time.Minute,
		Token: readClaudeToken, Allow: lane.AllowPrefixes(lane.HeadlessAllow(commands...), a.Commands.LaneAllow),
		Journal: jr, Out: out, Environ: os.Environ(), Pool: pool,
	})
}
