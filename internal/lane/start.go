package lane

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// RunnerLogExt is the output of a headless lane's runner when no pane shows it.
const RunnerLogExt = ".runner.log"

// startWait is how long StartRunner waits for the runner to begin its turn: longer than the
// runner waits for a turn lock before it gives up.
const startWait = 30 * time.Second

// errNoTurnLock is what TurnRunning and StopTurn answer on a system with no turn lock.
var errNoTurnLock = errors.New("this system has no turn lock: a headless turn cannot be seen or stopped")

// Runner is a headless lane's runner that StartRunner started.
type Runner struct {
	PID int    `json:"pid"`
	Log string `json:"log"`
}

// StartRunner starts the runner of a headless lane (rec.Launch) as a process of its own,
// which goes on when the caller ends, and returns once it has begun its turn. It refuses while
// a turn of the lane is running. prepare, when not nil, runs after that check and before the
// start, while no other StartRunner can start one.
//
// The runner's environment is environ as the launch changes it. It reads the Claude Code token
// itself, so none is passed to it.
func StartRunner(jr *journal.Journal, rec Info, prompt string, environ []string, prepare func() error) (Runner, error) {
	var none Runner
	if len(rec.Launch.Argv) == 0 {
		return none, errors.New("the lane has no launch command")
	}
	file := func(ext string) (string, error) { return jr.File(rec.Project, rec.Item, ext) }
	startPath, err := file(".start.lock")
	if err != nil {
		return none, err
	}
	release, ok, err := TryLock(startPath)
	if err != nil {
		return none, err
	}
	if !ok {
		return none, fmt.Errorf("another start of %s is under way", rec.Item)
	}
	defer release()
	// Not TryLock: a tick or status that looks at this moment must not read as a turn.
	running, err := TurnRunning(jr, rec.Project, rec.Item)
	if err != nil && !errors.Is(err, errNoTurnLock) {
		return none, err
	}
	if running {
		return none, fmt.Errorf("a headless turn of %s is already running", rec.Item)
	}
	if prepare != nil {
		if err := prepare(); err != nil {
			return none, err
		}
	}

	before, err := jr.Read(rec.Project, rec.Item)
	if err != nil {
		return none, err
	}
	logPath, err := file(RunnerLogExt)
	if err != nil {
		return none, err
	}
	log, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return none, err
	}
	defer log.Close()
	from, err := log.Seek(0, io.SeekEnd)
	if err != nil {
		return none, err
	}
	argv := append([]string(nil), rec.Launch.Argv...)
	if prompt != "" {
		argv = append(argv, "--prompt", prompt)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = rec.Worktree
	cmd.Env = launchEnv(environ, rec.Launch.Env, rec.Launch.Drop)
	cmd.Stdout, cmd.Stderr = log, log // a file, not pipes: nothing ties the runner to this process
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return none, err
	}
	r := Runner{PID: cmd.Process.Pid, Log: logPath}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	begun := func() (bool, error) {
		entries, err := jr.Read(rec.Project, rec.Item)
		if err != nil {
			return false, err
		}
		for _, e := range entries[min(len(before), len(entries)):] {
			if e.Kind == KindTurn {
				return true, nil
			}
		}
		return false, nil
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(startWait)
	for {
		select {
		case werr := <-exited:
			// A short turn may be over already.
			if ok, err := begun(); err != nil || ok {
				return r, err
			}
			said := make([]byte, stderrTail)
			n, _ := log.ReadAt(said, from)
			return none, fmt.Errorf("the runner ended before its turn began (%v; %s): %s", werr, logPath, strings.TrimSpace(string(said[:n])))
		case <-timeout:
			return none, fmt.Errorf("the runner (pid %d) has not begun its turn after %s; see %s", r.PID, startWait, logPath)
		case <-tick.C:
			if ok, err := begun(); err != nil || ok {
				return r, err
			}
		}
	}
}
