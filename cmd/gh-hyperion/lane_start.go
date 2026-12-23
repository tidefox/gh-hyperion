package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// started is what hyp lane start prints.
type started struct {
	Item     string `json:"item"`
	Ref      string `json:"ref,omitempty"`
	Branch   string `json:"branch"`
	Worktree string `json:"worktree"`
	Lane     string `json:"lane"`
	Harness  string `json:"harness"`
	lane.Runner
}

// laneStartCmd claims a headless lane and starts its runner, or with --reopen runs the next
// turn of a claimed one: what rex/lane.lua does for a headless lane, with no terminal.
func laneStartCmd(args []string, stdout, stderr io.Writer) int {
	var o claimOpts
	var reopen, fresh bool
	var prompt string
	fs := flag.NewFlagSet("lane start", flag.ContinueOnError)
	fs.SetOutput(stderr)
	claimFlags(fs, &o)
	fs.BoolVar(&reopen, "reopen", false, "run the next turn of a claimed lane")
	fs.StringVar(&prompt, "prompt", "", "with --reopen, what the turn is told (default: read the brief)")
	fs.BoolVar(&fresh, "fresh", false, "with --reopen, run the turn in a new session")
	rest, err := parseInterspersed(fs, args)
	bad := err != nil || len(rest) > 1 || reopen && len(rest) != 1
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "C", "reopen":
		case "prompt", "fresh":
			bad = bad || !reopen
		default:
			bad = bad || reopen // a claim's flag, and the lane is claimed already
		}
	})
	if bad {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	var res started
	if reopen {
		res, err = doLaneReopen(o.dir, rest[0], prompt, fresh)
	} else {
		claimDefaults(fs, &o, rest)
		res, err = doLaneStart(o, stderr)
	}
	if err != nil {
		fmt.Fprintln(stderr, "lane start:", err)
		return 1
	}
	return printJSON(stdout, stderr, "lane start", res)
}

func doLaneStart(o claimOpts, stderr io.Writer) (started, error) {
	if err := lane.CheckEffort(o.effort); err != nil {
		return started{}, err
	}
	// What could only give a lane this command cannot start is refused before the claim.
	if o.self {
		return started{}, errors.New("--self makes an operator-run lane: the session that claims it works it, so there is nothing to start")
	}
	a, _, err := loadProject(o.dir)
	if err != nil {
		return started{}, err
	}
	if a.Lab.LaneRunner != adapter.RunnerHeadless {
		return started{}, errors.New(`this project's lane would be a pane lane: set [lab] lane_runner = "headless", or open it with rex do rex/lane.lua`)
	}
	// With no harness installed the claim refuses, and says which it looked for.
	if h, err := lane.PickHarness(a.Harness.Order, lookPath); err == nil && !(harnessRunsHeadless(h) && harnessTakesToken(h)) {
		return started{}, fmt.Errorf("a %s lane is a pane lane: only a Claude Code lane runs headless", h)
	}
	ctx, cancel := context.WithTimeout(context.Background(), claimWait)
	defer cancel()
	info, err := doClaim(ctx, o, stderr)
	if err != nil {
		return started{}, err
	}
	jr, err := journal.New("")
	var r lane.Runner
	if err == nil {
		r, err = startRunner(jr, info, "", nil)
	}
	if err != nil {
		return started{}, fmt.Errorf("%s is claimed, but its runner did not start: %w\nreopen it with: hyp lane start -C %q --reopen %s", info.Item, err, info.Root, info.Item)
	}
	return startedLane(info, r), nil
}

func doLaneReopen(dir, ref, prompt string, fresh bool) (started, error) {
	a, _, err := loadProject(dir)
	if err != nil {
		return started{}, err
	}
	jr, err := journal.New("")
	if err != nil {
		return started{}, err
	}
	item, err := tailItemID(jr, a.Project.Name, ref)
	if err != nil {
		return started{}, err
	}
	// From the state directory, never the worktree, which the agent controls.
	rec, err := lane.ReadState(jr, a.Project.Name, item)
	if err != nil {
		return started{}, err
	}
	var prepare func() error
	if fresh {
		prepare = func() error {
			if err := foreman.RecordFreshSession(jr, rec.Project, rec.Item); err != nil {
				return err
			}
			rec, err = lane.ReadState(jr, rec.Project, rec.Item)
			return err
		}
	}
	r, err := startRunner(jr, rec, prompt, prepare)
	if err != nil {
		return started{}, err
	}
	return startedLane(rec, r), nil
}

// startRunner starts the runner of rec, refusing a lane that has none.
func startRunner(jr *journal.Journal, rec lane.Info, prompt string, prepare func() error) (lane.Runner, error) {
	switch {
	case rec.Operator():
		return lane.Runner{}, fmt.Errorf("%s is operator-run (hyp claim --self): the session that claimed it works it; nothing starts or reopens it", rec.Item)
	case rec.Runner != lanerec.RunnerHeadless:
		return lane.Runner{}, fmt.Errorf("%s is a pane lane: its session lives in a Rex pane; reopen it with rex do rex/lane.lua reopen=%s", rec.Item, rec.Item)
	}
	return lane.StartRunner(jr, rec, prompt, os.Environ(), prepare)
}

func startedLane(i lane.Info, r lane.Runner) started {
	return started{Item: i.Item, Ref: i.Ref, Branch: i.Branch, Worktree: i.Worktree, Lane: i.Lane, Harness: i.Harness, Runner: r}
}
