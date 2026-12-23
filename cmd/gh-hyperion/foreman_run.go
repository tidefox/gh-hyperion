package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const (
	turnPoll    = 2 * time.Second
	minInterval = 5 // seconds
	opTimeout   = 10 * time.Minute
	longTimeout = 125 * time.Minute // a push, rebase or review runs the project's own commands
	stopRun     = "foreman_run"     // can-claim's stopped_by while `hyp foreman run` holds the project
)

// The loop's ties to the clock and to processes; tests replace them.
var (
	foremanSleep = func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}
	foremanHyp    = execHyp
	foremanReopen = func(dir, item, prompt string, fresh bool) error {
		_, err := doLaneReopen(dir, item, prompt, fresh)
		return err
	}
)

// execHyp runs this binary as a process group of its own, so that an interrupt or a time limit
// ends it with all it started. A headless runner leaves that group (it is a session of its
// own), so no lane is touched.
func execHyp(ctx context.Context, argv []string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	limit := opTimeout
	switch argv[0] {
	case "push", "rebase", "reviewer":
		limit = longTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, argv...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	if ctx.Err() != nil && cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // what did not end when asked
	}
	switch {
	case err == nil:
		return out.String(), nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", fmt.Errorf("timed out after %s", limit)
	}
	return "", opError(err, errb.String(), out.String())
}

// opError is what a failed command said: standard error, else standard output, else err.
func opError(err error, stderr, stdout string) error {
	for _, s := range []string{stderr, stdout} {
		if s = strings.TrimSpace(s); s != "" {
			return errors.New(s)
		}
	}
	return err
}

// foremanLog writes a line to standard output and to foreman.log, as rex/foreman.lua does. A
// file that cannot be written is said once and never stops the foreman.
type foremanLog struct {
	out  io.Writer
	file *os.File
}

func (l *foremanLog) line(s string) {
	line := clock().UTC().Format("2006-01-02T15:04:05Z") + " foreman: " + s
	fmt.Fprintln(l.out, line)
	if l.file == nil {
		return
	}
	if _, err := fmt.Fprintln(l.file, line); err != nil {
		l.file.Close()
		l.file = nil
		l.line("cannot write foreman.log (" + err.Error() + "); logging to standard output only")
	}
}

func (l *foremanLog) open(dir string) {
	err := os.MkdirAll(dir, 0o700)
	if err == nil {
		l.file, err = os.OpenFile(filepath.Join(dir, "foreman.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	}
	if err != nil {
		l.file = nil
		l.line("cannot write foreman.log (" + err.Error() + "); logging to standard output only")
	}
}

func foremanRunCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	var interval, maxLanes int
	var maxLanesSet, once, dry, logfile bool
	fs := flag.NewFlagSet("foreman run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.IntVar(&interval, "interval", 60, "seconds between ticks")
	fs.IntVar(&maxLanes, "max-lanes", 0, "effective lane width (1 to project.max_lanes; default $HYPERION_MAX_LANES, then project.max_lanes)")
	fs.BoolVar(&once, "once", false, "run one tick and stop")
	fs.BoolVar(&dry, "dry", false, "print what each tick would do and run nothing")
	fs.BoolVar(&logfile, "logfile", true, "also append the log to foreman.log in the state directory")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || interval < minInterval {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
	fs.Visit(func(f *flag.Flag) { maxLanesSet = maxLanesSet || f.Name == "max-lanes" })
	fail := func(err error) int {
		fmt.Fprintln(stderr, "foreman run:", err)
		return 1
	}
	a, adapterPath, err := loadProject(dir)
	if err != nil {
		return fail(err)
	}
	if _, err := lane.ResolveHostMaxLanes(maxLanes, maxLanesSet, os.Getenv(lane.MaxLanesEnv), a.Host.Lanes, a.Project.MaxLanes); err != nil {
		return fail(err)
	}
	root, err := filepath.Abs(filepath.Dir(adapterPath))
	if err != nil {
		return fail(err)
	}
	jr, err := journal.New("")
	if err != nil {
		return fail(err)
	}
	name := a.Project.Name
	// A dry run acts on nothing, so it may look beside a running foreman and holds nobody off.
	if !dry {
		release, err := foreman.HoldRun(jr, name, foreman.RunInfo{PID: os.Getpid(), Since: clock().UTC(), Dir: root})
		if err != nil {
			return fail(err)
		}
		defer release()
	}
	log := &foremanLog{out: stdout}
	if logfile {
		log.open(filepath.Join(jr.Root, name))
		defer func() {
			if log.file != nil {
				log.file.Close()
			}
		}()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	started := false
	loop := &foreman.Loop{
		Interval: time.Duration(interval) * time.Second, Poll: turnPoll, Once: once, Dry: dry,
		Now: clock, Sleep: foremanSleep, Log: log.line,
		Lanes: func(ctx context.Context) ([]foreman.LoopLane, error) {
			ctx, cancel := context.WithTimeout(ctx, foremanWait)
			defer cancel()
			// The status read also leaves the board snapshot; a dry run writes nothing.
			rep, err := doStatus(ctx, root, maxLanes, maxLanesSet, true, !dry, stderr)
			if err != nil {
				return nil, err
			}
			lanes := loopLanes(jr, name, rep.rows, log.line)
			if !started {
				started = true
				line := fmt.Sprintf("started: %d lanes on the board, %d claimed on this host; interval %ds, not claiming", len(rep.rows), len(lanes), interval)
				if dry {
					line += ", dry run"
				}
				if rep.halted != nil {
					line += ", " + foreman.FormatHalt(*rep.halted, rep.now)
				}
				log.line(line)
			}
			return lanes, nil
		},
		TurnRunning: func(item string) (bool, error) { return lane.TurnRunning(jr, name, item) },
		Plan: func(ctx context.Context, item string) (foreman.Step, error) {
			ctx, cancel := context.WithTimeout(ctx, foremanWait)
			defer cancel()
			return doTick(ctx, root, item, "", "", foreman.ClaimGateInput{}, stderr)
		},
		Hyp: func(ctx context.Context, argv []string) (string, error) { return foremanHyp(ctx, argv) },
		Reopen: func(_ context.Context, item, prompt string, fresh bool) error {
			return foremanReopen(root, item, prompt, fresh)
		},
		StopTurn: func(item string) error {
			release, _, err := lane.StopTurn(jr, name, item)
			if err == nil {
				release()
			}
			return err
		},
	}
	if err := loop.Run(ctx); err != nil {
		log.line("error: " + err.Error())
		return 1
	}
	if !once {
		log.line("stopped; lanes are untouched")
	}
	return 0
}

// loopLanes are the lanes of this host, with what the loop needs to know of each.
func loopLanes(jr *journal.Journal, project string, rows []statusRow, log func(string)) []foreman.LoopLane {
	var lanes []foreman.LoopLane
	for _, r := range rows {
		if r.Host != "local" {
			if r.Error != "" {
				log(r.Item + " cannot read the lane: " + r.Error)
			}
			continue
		}
		entries, err := jr.Read(project, r.Item)
		if err != nil {
			log(r.Item + " cannot read the lane: " + err.Error())
			continue
		}
		rec, err := lane.ReadState(jr, project, r.Item)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			log(r.Item + " cannot read the lane's record: " + err.Error())
			continue
		}
		headless := rec.Runner == lanerec.RunnerHeadless
		lanes = append(lanes, foreman.LoopLane{Item: r.Item, Ref: r.Ref, Headless: headless, Pane: !headless && !foreman.Operator(entries)})
	}
	return lanes
}

// runningForeman is the `hyp foreman run` that holds dir's project, if one does.
func runningForeman(dir string) (foreman.RunInfo, bool, error) {
	a, _, err := loadProject(dir)
	if err != nil {
		return foreman.RunInfo{}, false, err
	}
	jr, err := journal.New("")
	if err != nil {
		return foreman.RunInfo{}, false, err
	}
	return foreman.RunningForeman(jr, a.Project.Name)
}

// heldByRun is why rex/foreman.lua, which asks `hyp tick` and `hyp foreman can-claim`, does
// nothing while `hyp foreman run` holds the project: two foremen would wake one lane twice.
func heldByRun(info foreman.RunInfo) string {
	return fmt.Sprintf("hyp foreman run (pid %d) holds this project", info.PID)
}
