package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/sandbox"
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

// laneStartCmd claims a lane and starts its runner, or with --reopen runs the next turn of a
// claimed one, with no terminal.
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
	if err := requireTrust(o.dir); err != nil {
		fmt.Fprintln(stderr, "lane start:", err)
		return 1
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

// startRunner starts the runner of rec, refusing a lane that has none, and on a host that
// sandboxes its lanes one that cannot run in the sandbox.
func startRunner(jr *journal.Journal, rec lane.Info, prompt string, prepare func() error) (lane.Runner, error) {
	switch {
	case rec.Operator():
		return lane.Runner{}, fmt.Errorf("%s is operator-run (hyp claim --self): the session that claimed it works it; nothing starts or reopens it", rec.Item)
	case rec.Runner != lanerec.RunnerHeadless:
		return lane.Runner{}, fmt.Errorf("%s is %s", rec.Item, paneLaneLeft)
	}
	return lane.StartRunner(jr, rec, prompt, os.Environ(), func() error {
		// First, so that a refusal changes nothing of the lane. A project that cannot be
		// loaded is the runner's to report.
		if a, _, err := loadProject(rec.Root); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), sandboxWait)
			defer cancel()
			if err := checkSandbox(ctx, a, rec); err != nil {
				return err
			}
		}
		if prepare != nil {
			return prepare()
		}
		return nil
	})
}

// sandboxWait bounds the trial runs and the move to Needs you when they fail.
const sandboxWait = 2 * time.Minute

// sandboxOf is the sandbox the host overlay asks for around a's lanes, or nil (ADR 0038).
func sandboxOf(a *adapter.Adapter) *lane.Box {
	if a.Host.Sandbox != sandbox.Bubblewrap {
		return nil
	}
	return &lane.Box{ReadOnly: a.Host.SandboxReadOnly, Verify: a.Commands.Verify, Worktree: a.Project.Worktree, Limits: a.Host.Limits()}
}

// checkSandbox refuses a turn of rec on a host that sandboxes its lanes when it cannot run in
// the sandbox, and hands the item to Needs you: nothing runs unsandboxed instead.
func checkSandbox(ctx context.Context, a *adapter.Adapter, rec lane.Info) error {
	box := sandboxOf(a)
	if box == nil {
		return nil
	}
	claude := ""
	if d, err := driver.Get(rec.Harness); err == nil {
		claude, _ = exec.LookPath(d.Binary())
	}
	if err := box.Trial(ctx, rec, claude); err != nil {
		return needsSandbox(ctx, rec, err)
	}
	return nil
}

// needsSandbox hands the item of a lane that cannot run in the sandbox to Needs you, and
// returns why it cannot.
func needsSandbox(ctx context.Context, rec lane.Info, err error) error {
	err = fmt.Errorf("%s cannot run in the sandbox this host asks for: %w", rec.Item, err)
	// The line is on the issue, so it holds none of the host's paths.
	reason := "this host sandboxes its lanes and this one cannot run in the sandbox; hyp doctor and the foreman's log say why"
	if errors.Is(err, lane.ErrNotClone) {
		reason = lane.ErrNotClone.Error()
	}
	if _, nerr := doNeedsYou(ctx, rec.Root, rec.Item, "blocked", reason, "", io.Discard); nerr != nil {
		return fmt.Errorf("%w (and it could not be handed to Needs you: %v)", err, nerr)
	}
	return fmt.Errorf("%w (the item is in Needs you)", err)
}

func startedLane(i lane.Info, r lane.Runner) started {
	return started{Item: i.Item, Ref: i.Ref, Branch: i.Branch, Worktree: i.Worktree, Lane: i.Lane, Harness: i.Harness, Runner: r}
}
