package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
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

// foremanProject is the root, name and journal of dir's project.
func foremanProject(dir string) (root, name string, jr *journal.Journal, err error) {
	a, adapterPath, err := loadProject(dir)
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
	pid, out, err := startForeman(f, args)
	if err != nil {
		fmt.Fprintln(stderr, "foreman start:", err)
		return 1
	}
	fmt.Fprintf(stdout, "foreman: started (pid %d); errors go to %s\n", pid, out)
	return 0
}

// startForeman starts hyp foreman run with args in a session of its own and returns once it
// has held the run lock, or with why it did not.
func startForeman(f *runFlags, args []string) (pid int, outPath string, err error) {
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
	cmd.Dir = root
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
}

func showState(info foreman.RunInfo, held bool) foremanState {
	s := foremanState{State: foremanStopped, Model: info.Model, Effort: info.Effort, MaxLanes: info.MaxLanes}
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
	}
	fmt.Fprintln(stdout, line)
	return 0
}
