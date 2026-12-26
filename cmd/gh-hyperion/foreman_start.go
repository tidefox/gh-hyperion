package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
	"github.com/tidefox/gh-hyperion/internal/settings"
)

// hyp foreman start, stop and show: a foreman with no terminal. The run lock is all they go
// by, so a foreman run by hand is found and stopped as a started one is.

// foremanOutFile takes what a started foreman writes to standard error, in the state directory.
const foremanOutFile = "foreman.out"

const foremanPoll = 20 * time.Millisecond

// How long a start waits for the lock, and a stop for it to be free. A stopping foreman ends
// its pushes and its plan first.
var (
	foremanStartWait = time.Minute
	foremanStopWait  = 5 * time.Minute
)

// mainCheckoutDir is dir, or, when dir is in a linked worktree, the same place in the
// repository's main checkout: a lane's worktree is removed when the lane is done. A bare
// repository has no main checkout, and outside git there is none to find: dir stays. A lane
// clone counts as a lane's worktree does.
func mainCheckoutDir(dir string) string {
	ctx := context.Background()
	if source, ok := clonedir.Source(dir); ok {
		prefix, err := lane.Git(ctx, dir, "rev-parse", "--show-prefix")
		if err != nil {
			return dir
		}
		return filepath.Join(source, prefix)
	}
	out, err := lane.Git(ctx, dir, "rev-parse", "--show-prefix", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return dir
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 3 || lines[1] == lines[2] { // not a linked worktree
		return dir
	}
	list, err := lane.Git(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return dir
	}
	first, _, _ := strings.Cut(list, "\n\n") // the main worktree is listed first
	main, ok := strings.CutPrefix(first, "worktree ")
	if !ok || slices.Contains(strings.Split(first, "\n"), "bare") {
		return dir
	}
	main, _, _ = strings.Cut(main, "\n")
	return filepath.Join(main, lines[0])
}

// foremanProject is the root, name and journal of dir's project, as its main checkout has it.
func foremanProject(dir string) (root, name string, jr *journal.Journal, err error) {
	a, adapterPath, err := loadProject(mainCheckoutDir(dir))
	if err != nil {
		return "", "", nil, err
	}
	if root, err = filepath.Abs(filepath.Dir(adapterPath)); err != nil {
		return "", "", nil, err
	}
	jr, err = journal.New("")
	return root, a.Project.Name, jr, err
}

func foremanStartCmd(args []string, stdout, stderr io.Writer) int {
	_, f, ok := parseRunFlags(args, stderr)
	if !ok {
		return 2
	}
	if f.dry {
		fmt.Fprintln(stderr, "foreman start: a dry run takes no lock, so there is nothing to start: use hyp foreman run --dry")
		return 2
	}
	pid, out, err := startForeman(f, args, nil)
	if err != nil {
		fmt.Fprintln(stderr, "foreman start:", err)
		return 1
	}
	fmt.Fprintf(stdout, "foreman: started (pid %d); errors go to %s\n", pid, out)
	return 0
}

// startForeman starts hyp foreman run with args in a session of its own and returns once it
// has held the run lock, or with why it did not. env is its environment; nil is this one.
func startForeman(f *runFlags, args, env []string) (pid int, outPath string, err error) {
	// The main checkout's adapter, which the foreman takes.
	if err := requireTrust(mainCheckoutDir(f.dir)); err != nil {
		return 0, "", err
	}
	root, name, jr, err := foremanProject(f.dir)
	if err != nil {
		return 0, "", err
	}
	prior, held, err := foreman.ReadRun(jr, name)
	if err != nil {
		return 0, "", err
	}
	if held {
		return 0, "", foreman.RunningError(jr, name, prior)
	}
	state := filepath.Join(jr.Root, name)
	if err := os.MkdirAll(state, 0o700); err != nil {
		return 0, "", err
	}
	outPath = filepath.Join(state, foremanOutFile)
	out, err := os.OpenFile(outPath, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return 0, "", err
	}
	defer out.Close()
	st, err := out.Stat()
	if err != nil {
		return 0, "", err
	}
	bin, err := hypBinary()
	if err != nil {
		return 0, "", err
	}
	// The project's root is given last, so it wins: the foreman must not depend on a directory
	// that may be removed, such as a lane's worktree.
	cmd := exec.Command(bin, append(append([]string{"foreman", "run"}, args...), "-C", root)...)
	cmd.Dir, cmd.Env = root, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // no terminal, and not its starter's group
	cmd.Stderr = out
	if !f.logfile {
		cmd.Stdout = out // the log has nowhere else to go; else it is in foreman.log
	}
	if err := cmd.Start(); err != nil {
		return 0, "", err
	}
	pid = cmd.Process.Pid
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	// Its own record, not the one of an earlier foreman that had the same pid.
	ran := func() bool {
		info, _, err := foreman.ReadRun(jr, name)
		return err == nil && info.PID == pid && !info.Since.Equal(prior.Since)
	}
	deadline := time.After(foremanStartWait)
	for {
		if ran() {
			return pid, outPath, nil
		}
		select {
		case err := <-exited:
			if ran() { // --once may be over already
				return pid, outPath, nil
			}
			said, _ := io.ReadAll(io.NewSectionReader(out, st.Size(), 8192))
			if why := strings.TrimSpace(string(said)); why != "" {
				return 0, "", errors.New("it did not start: " + why)
			}
			return 0, "", fmt.Errorf("it did not start: %v (see %s)", err, outPath)
		case <-deadline:
			syscall.Kill(-pid, syscall.SIGKILL)
			<-exited
			return 0, "", fmt.Errorf("it did not take the run lock within %s (see %s)", foremanStartWait, outPath)
		case <-time.After(foremanPoll):
		}
	}
}

const bareUsage = `  gh-hyperion
      With no arguments, in a project and on a terminal: starts the foreman as hyp foreman
      start does, unless one runs, then opens the UI as hyp ui does (docs/adr/0036-bare-hyp.md).
      A repository not yet trusted is asked about first, as hyp ui does; without a yes nothing
      starts (docs/adr/0037-open-as-an-app.md).
      The foreman takes the model, effort and lane width from the environment, else from
      hyp settings, else from the project's last foreman run, never that run's end time; with
      none of them, the defaults of hyp foreman start. A last run with --plan=false gives a
      foreman with --plan=false. A project's first run starts paused
      until hyp foreman resume. A pause or a halt stays set. If the foreman cannot start, the
      UI opens and its foreman panel says why.
      While that UI is open, a foreman that ends without a stop is started again the same way,
      at most 3 times, unless its end time has passed (docs/adr/0037-open-as-an-app.md).
      In a linked worktree the foreman is rooted at the main checkout and takes its adapter.
      On a terminal, in a git repository with no .hyperion.toml, it says so and offers to
      write a starter one, as hyp init does; only y writes it, and nothing is started.
      With no terminal, or outside a git repository, it prints this usage and does nothing.`

// bareStart starts the foreman for a bare hyp; tests replace it.
var bareStart = startForeman

// bareCmd is hyp with no arguments.
func bareCmd(stdout, stderr io.Writer) int {
	noUsage := func() int {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if !uiTerminal() {
		return noUsage()
	}
	if _, err := adapter.Find(mainCheckoutDir(".")); err != nil {
		// An adapter that only this worktree's branch has is not offered a second time.
		if _, err := adapter.Find("."); err == nil {
			return noUsage()
		}
		root, ok, err := repoRoot(".")
		if err != nil || !ok {
			return noUsage()
		}
		return offerStarter(root, stdout, stderr)
	}
	// Before anything starts: the main checkout's adapter, which the foreman takes, and this
	// directory's, which the UI takes. In one repository that is one question.
	for _, dir := range []string{mainCheckoutDir("."), "."} {
		if _, err := adapter.Find(dir); err != nil {
			continue // the UI says so
		}
		a, adapterPath, err := loadProject(dir)
		if err != nil {
			fmt.Fprintln(stderr, "hyp:", err)
			return 1
		}
		if !trusted(a, adapterPath, stdout, stderr) {
			return 1
		}
	}
	why := ""
	if err := ensureForeman("."); err != nil {
		why = "foreman start: " + err.Error()
	}
	return openUI(nil, why, true, stdout, stderr)
}

// firstRunPause is why a project's first foreman starts paused (ADR 0037).
const firstRunPause = "first run of this project's foreman: nothing is claimed or planned until you resume"

// pauseFirstRun pauses a project before its first foreman starts, so that trusting a folder
// spends no quota by itself. A pause the operator set already is left as it is.
func pauseFirstRun(jr *journal.Journal, project string) error {
	p, err := foreman.ReadPause(jr, project)
	if err != nil || p != nil {
		return err
	}
	_, err = foreman.SetPause(jr, project, firstRunPause, clock())
	return err
}

// holdFirstPlan has loop start no plan while the first-run pause stands: the planner calls a
// model. Each tick reads the pause before it would start one, and an unreadable one holds too.
func holdFirstPlan(loop *foreman.Loop, jr *journal.Journal, project string, argv []string) {
	lanes := loop.Lanes
	loop.Lanes = func(ctx context.Context) ([]foreman.LoopLane, error) {
		loop.PlanArgv = argv
		if p, err := foreman.ReadPause(jr, project); err != nil || p != nil && p.Reason == firstRunPause {
			loop.PlanArgv = nil
		}
		return lanes(ctx)
	}
}

// ensureForeman starts the foreman of dir's project unless one runs, with what the last one
// was started with; a project's first one starts paused. more are flags for this start alone.
func ensureForeman(dir string, more ...string) error {
	a, _, err := loadProject(mainCheckoutDir(dir))
	if err != nil {
		return err
	}
	jr, err := journal.New("")
	if err != nil {
		return err
	}
	last, held, err := foreman.ReadRun(jr, a.Project.Name)
	if err != nil || held {
		return err
	}
	set, _, err := settings.ReadForeman(a.Project.Name)
	if err != nil {
		return err
	}
	args := append(lastRunArgs(last, set, a.Host.Lanes, a.Project.MaxLanes), more...)
	_, f, ok := parseRunFlags(append([]string{"-C", dir}, args...), io.Discard)
	if !ok {
		return fmt.Errorf("the last run's settings are not usable: %s", strings.Join(args, " "))
	}
	if last.Since.IsZero() { // none on record
		if err := pauseFirstRun(jr, a.Project.Name); err != nil {
			return fmt.Errorf("cannot pause the first run: %w", err)
		}
	}
	if _, _, err = bareStart(f, args, os.Environ()); err != nil {
		// Another may have started one since the look above: then there is nothing to say.
		if _, held, _ := foreman.ReadRun(jr, a.Project.Name); held {
			return nil
		}
	}
	return err
}

// lastRunArgs are the flags that give a foreman what last, the record of an earlier run or
// zero, had of the model, effort and lane width, and of the planner being off. The first
// three only when neither the environment nor the settings give them, since both win over the
// last run; neither has a say on the planner. hostLanes is the overlay's
// host.lanes, 0 when not set; maxLanes is project.max_lanes, which may be lower than it was
// then. A last model or effort of "" is the harness's default, which no flag says.
func lastRunArgs(last foreman.RunInfo, set settings.Foreman, hostLanes, maxLanes int) (args []string) {
	if last.Since.IsZero() {
		return nil
	}
	for _, v := range []struct{ flag, variable, set, last string }{
		{"--model", "HYPERION_MODEL", set.Model, last.Model},
		{"--effort", "HYPERION_EFFORT", set.Effort, last.Effort},
	} {
		if strings.TrimSpace(os.Getenv(v.variable)) == "" && v.set == "" && v.last != "" {
			args = append(args, v.flag, v.last)
		}
	}
	if strings.TrimSpace(os.Getenv(lane.MaxLanesEnv)) == "" && hostLanes == 0 && last.MaxLanes > 0 {
		args = append(args, "--max-lanes", strconv.Itoa(min(last.MaxLanes, maxLanes)))
	}
	// The planner moves Inbox items to Ready, and so to a claim: no start turns it on again.
	if last.PlanOff {
		args = append(args, "--plan=false")
	}
	return args
}

// limitArgs are the flags that keep a run's limits in the one that replaces it: the end time,
// and the claims left of its limit. With none left it claims nothing and watches its lanes.
// Only the UI's restart takes them.
func limitArgs(last foreman.RunInfo, until time.Time) (args []string) {
	if !until.IsZero() {
		args = append(args, "--until", until.UTC().Format(time.RFC3339Nano))
	}
	switch left := last.MaxClaims - last.Claims; {
	case last.ClaimOff || last.MaxClaims > 0 && left <= 0:
		args = append(args, "--claim=false")
	case last.MaxClaims > 0:
		args = append(args, "--max-claims", strconv.Itoa(left))
	}
	return args
}

// modeArgs are the flags that keep how a run was asked to work in the one that replaces it:
// the tick interval. The planner being off is kept by every start (lastRunArgs). --attended is
// never kept: nothing says that the person is still there. Only the UI's restart takes them.
func modeArgs(last foreman.RunInfo) (args []string) {
	if last.Interval > 0 {
		args = append(args, "--interval", strconv.Itoa(last.Interval))
	}
	return args
}

func foremanStopCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	fs := flag.NewFlagSet("foreman stop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
	pid, err := stopForeman(dir)
	switch {
	case err != nil:
		fmt.Fprintln(stderr, "foreman stop:", err)
		return 1
	case pid == 0:
		fmt.Fprintln(stdout, "foreman: not running")
	default:
		fmt.Fprintf(stdout, "foreman: stopped (pid %d); lanes are untouched\n", pid)
	}
	return 0
}

// stopForeman interrupts the holder of the run lock, that process alone, and waits until it
// has let go. It returns 0 when none ran.
func stopForeman(dir string) (int, error) {
	_, name, jr, err := foremanProject(dir)
	if err != nil {
		return 0, err
	}
	var told foreman.RunInfo
	for deadline := time.Now().Add(foremanStopWait); ; time.Sleep(foremanPoll) {
		info, held, err := foreman.ReadRun(jr, name)
		if err != nil {
			return 0, err
		}
		// Another's record means the one told to stop has let go, whoever holds the lock now.
		if !held || told.PID != 0 && (info.PID != told.PID || !info.Since.Equal(told.Since)) && info.PID != 0 {
			return told.PID, nil
		}
		// A holder that has not written its record yet is waited for.
		if told.PID == 0 && info.PID > 0 && info.Stopped.IsZero() {
			if err := syscall.Kill(info.PID, syscall.SIGINT); err != nil && !errors.Is(err, syscall.ESRCH) {
				return 0, fmt.Errorf("cannot interrupt the foreman (pid %d): %w", info.PID, err)
			}
			told = info
		}
		if time.Now().After(deadline) {
			return 0, fmt.Errorf("the foreman (pid %d) still holds the lock after %s", info.PID, foremanStopWait)
		}
	}
}

// What hyp foreman show says the foreman is.
const (
	foremanRunning = "running"
	foremanStopped = "stopped"
	foremanEnded   = "ended_without_stop"
)

// foremanState is what hyp foreman show prints. Since is when a running foreman started, when
// a stopped one was stopped, and when one that ended without a stop had started: nothing says
// when it ended.
type foremanState struct {
	State    string     `json:"state"`
	Since    *time.Time `json:"since,omitempty"` // none when no foreman ever ran
	PID      int        `json:"pid,omitempty"`   // while it runs
	Model    string     `json:"model"`           // "" is the harness's default
	Effort   string     `json:"effort"`
	MaxLanes int        `json:"max_lanes,omitempty"`
	// The run's limits.
	Until     *time.Time `json:"until,omitempty"`
	MaxClaims int        `json:"max_claims,omitempty"`
	Claims    int        `json:"claims,omitempty"` // made against max_claims
	ClaimOff  bool       `json:"claim_off,omitempty"`
}

func showState(info foreman.RunInfo, held bool) foremanState {
	s := foremanState{State: foremanStopped, Model: info.Model, Effort: info.Effort, MaxLanes: info.MaxLanes,
		MaxClaims: info.MaxClaims, Claims: info.Claims, ClaimOff: info.ClaimOff}
	if !info.Until.IsZero() {
		until := info.Until.UTC()
		s.Until = &until
	}
	since := info.Stopped
	switch {
	case held:
		s.State, s.PID, since = foremanRunning, info.PID, info.Since
	case since.IsZero() && !info.Since.IsZero():
		s.State, since = foremanEnded, info.Since
	}
	if !since.IsZero() {
		since = since.UTC()
		s.Since = &since
	}
	return s
}

func foremanShowCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	var asJSON bool
	fs := flag.NewFlagSet("foreman show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+foremanUsage)
		return 2
	}
	_, name, jr, err := foremanProject(dir)
	var info foreman.RunInfo
	var held bool
	if err == nil {
		info, held, err = foreman.ReadRun(jr, name)
	}
	if err != nil {
		fmt.Fprintln(stderr, "foreman show:", err)
		return 1
	}
	s := showState(info, held)
	if asJSON {
		return printJSON(stdout, stderr, "foreman show", s)
	}
	line := "foreman: " + strings.ReplaceAll(s.State, "_", " ")
	if s.PID > 0 {
		line += fmt.Sprintf(" (pid %d)", s.PID)
	}
	if s.Since != nil {
		word := "since"
		if s.State == foremanEnded {
			word = "started"
		}
		model, effort := s.Model, s.Effort
		if model == "" {
			model = "default"
		}
		if effort == "" {
			effort = "default"
		}
		line += fmt.Sprintf(", %s %s, model %s, effort %s, %d lanes wide", word, s.Since.Format(time.RFC3339), model, effort, s.MaxLanes)
		if s.Until != nil {
			line += ", until " + s.Until.Format(time.RFC3339)
		}
		if s.MaxClaims > 0 {
			line += fmt.Sprintf(", max %d claims (%d used)", s.MaxClaims, s.Claims)
		}
		if s.ClaimOff {
			line += ", not claiming"
		}
	}
	fmt.Fprintln(stdout, line)
	return 0
}
