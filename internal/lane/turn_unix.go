//go:build unix

package lane

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// The turn lock says whether a headless lane runs, with no terminal to ask: the runner holds it
// for as long as its turn lasts, and the kernel frees it if the runner dies. The lock file also
// names the turn's processes, for StopTurn and for the next turn.
//
// A process id is not enough to find them: claude can be gone while what it started runs on, and
// a runner can die before it records the id. So each turn has a mark, a random value that is in
// the lock file before claude starts and in claude's environment (turnMarkEnv), which all it
// starts inherits.

// stopWait is how long StopTurn waits for a runner it asked to end before it kills it.
var stopWait = 15 * time.Second

// turnProc names a process. A process id is used again once its process is gone, so the id is
// only ever trusted together with the time that process started.
type turnProc struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
}

type turnProcs struct {
	Runner  turnProc `json:"runner"`
	Harness turnProc `json:"harness"` // zero until claude has started
	Mark    string   `json:"mark,omitempty"`
}

func procOf(pid int) turnProc { return turnProc{PID: pid, Start: processStart(pid)} }

// alive says whether the very process p names still runs.
func (p turnProc) alive() bool {
	return p.PID > 1 && p.Start != "" && processStart(p.PID) == p.Start
}

// processStart is when the process started, or "" when it does not run (a zombie does not) or
// that cannot be told. Linux says it in /proc; elsewhere ps does.
func processStart(pid int) string {
	if _, err := os.Stat("/proc/self/stat"); err == nil {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return ""
		}
		// The fields after the command's name, which may hold spaces: state is the first and
		// starttime, in ticks since the boot, the twentieth.
		f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
		if len(f) < 20 || f[0] == "Z" {
			return ""
		}
		boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
		return strings.TrimSpace(string(boot)) + " " + f[19]
	}
	out, err := exec.Command("ps", "-o", "stat=,lstart=", "-p", strconv.Itoa(pid)).Output()
	s := strings.TrimSpace(string(out))
	if err != nil || strings.HasPrefix(s, "Z") {
		return ""
	}
	_, start, _ := strings.Cut(s, " ")
	return strings.TrimSpace(start)
}

// writeTurnProcs records the turn's processes in the lock file. It writes into the file and
// does not replace it: the lock belongs to that file. Nor does it empty the file first, since a
// runner killed between the two would take the mark with it: one write covers all of the old
// content, with spaces where the new is shorter.
func writeTurnProcs(path string, p turnProcs) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if pad := int(fi.Size()) - len(b) - 1; pad > 0 {
		b = append(b, strings.Repeat(" ", pad)...)
	}
	if _, err := f.WriteAt(append(b, '\n'), 0); err != nil {
		return err
	}
	return f.Close()
}

// readTurnProcs is what the lock file says, zero when it says nothing that can be read.
func readTurnProcs(path string) turnProcs {
	var p turnProcs
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &p) != nil {
		return turnProcs{}
	}
	return p
}

// TurnRunning says whether a turn of the lane runs: its turn lock is held. It creates nothing.
// The lock is taken shared, so that two looks at once do not read each other as a turn.
func TurnRunning(jr *journal.Journal, project, item string) (bool, error) {
	path, err := jr.File(project, item, ".turn")
	if err != nil {
		return false, err
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close() // closing frees the lock
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return true, nil
	}
	return false, err
}

// StopTurn ends the lane's turn with every process of it and returns holding the turn lock, so
// that no other turn starts until release is called. ended says whether there was anything to
// end. A process is signalled only if it is still the one the lock file names; a turn that
// cannot be ended is an error, and then the lock is not held.
func StopTurn(jr *journal.Journal, project, item string) (release func(), ended bool, err error) {
	path, err := jr.File(project, item, ".turn")
	if err != nil {
		return nil, false, err
	}
	// The wait outlasts a TurnRunning that looks at this moment.
	release, err = lockWait(path, time.Second, 50*time.Millisecond, io.Discard)
	if err != nil {
		p := readTurnProcs(path)
		if !p.Runner.alive() {
			return nil, false, fmt.Errorf("a turn of %s holds the lock %s, but the process it names (pid %d) is gone or is another's: nothing was signalled; end the turn by hand", item, path, p.Runner.PID)
		}
		ended = true
		// The runner stops claude with all it started, then ends and so frees the lock.
		if err := syscall.Kill(p.Runner.PID, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return nil, false, fmt.Errorf("the runner (pid %d) cannot be signalled: %w", p.Runner.PID, err)
		}
		release, err = lockWait(path, stopWait, 100*time.Millisecond, io.Discard)
		if err != nil {
			p = readTurnProcs(path)
			if p.Harness.alive() {
				killTree(p.Harness.PID)
			}
			if p.Runner.alive() {
				syscall.Kill(p.Runner.PID, syscall.SIGKILL)
			}
			if release, err = lockWait(path, stopWait, 100*time.Millisecond, io.Discard); err != nil {
				return nil, false, fmt.Errorf("the turn of %s did not end: its lock %s is still held", item, path)
			}
		}
	}
	// A runner that was killed leaves claude running, with the lock free, and a claude that has
	// ended can leave what it started.
	found, err := endLeftover(readTurnProcs(path))
	if err != nil {
		release()
		return nil, false, fmt.Errorf("%s: %w", item, err)
	}
	return release, ended || len(found) > 0, nil
}

// killLeftover kills one process, unless a test stands in for one that cannot be ended.
var killLeftover = func(pid int) { syscall.Kill(pid, syscall.SIGKILL) }

// endLeftover ends what still runs of the turn p names: claude, the processes that have the
// turn's mark, and all below either. found is their ids, claude's first when it was among them.
// Each is signalled by its own id, never by its group, which others may share.
func endLeftover(p turnProcs) (found []int, err error) {
	seen := map[turnProc]bool{}
	for deadline := time.Now().Add(stopWait); ; {
		left := turnLeftovers(p)
		if len(left) == 0 {
			return found, nil
		}
		if time.Now().After(deadline) {
			return found, fmt.Errorf("a process (pid %d) of an earlier turn did not end", left[0].PID)
		}
		grew := false
		for _, q := range left {
			if !seen[q] && q.alive() {
				seen[q], grew = true, true
				found = append(found, q.PID)
				syscall.Kill(q.PID, syscall.SIGSTOP)
			}
		}
		// All are stopped before any is killed, so that none loses its parent, which is what
		// leads to one that dropped the mark, before it is found.
		if grew {
			continue
		}
		for _, q := range left {
			if q.alive() {
				killLeftover(q.PID)
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// turnLeftovers is the processes of the turn p names that run now, claude first. This process
// is never one of them.
func turnLeftovers(p turnProcs) []turnProc {
	var roots []int
	if p.Harness.alive() {
		roots = append(roots, p.Harness.PID)
	}
	if p.Mark != "" {
		roots = append(roots, marked(turnMarkEnv+"="+p.Mark)...)
	}
	if len(roots) == 0 {
		return nil
	}
	var left []turnProc
	listed := map[int]bool{os.Getpid(): true}
	for _, pid := range append(roots, descendants(roots...)...) {
		if listed[pid] {
			continue
		}
		listed[pid] = true
		if q := procOf(pid); q.Start != "" {
			left = append(left, q)
		}
	}
	return left
}

// marked lists the processes whose environment holds the entry kv. Linux says it in /proc, for
// the user's own processes; elsewhere ps appends the environment to the command, where the
// system lets it be read.
func marked(kv string) []int {
	var pids []int
	if _, err := os.Stat("/proc/self/environ"); err == nil {
		dir, err := os.ReadDir("/proc")
		if err != nil {
			return nil
		}
		for _, d := range dir {
			pid, err := strconv.Atoi(d.Name())
			if err != nil || pid <= 1 {
				continue
			}
			b, err := os.ReadFile("/proc/" + d.Name() + "/environ")
			if err == nil && slices.Contains(strings.Split(string(b), "\x00"), kv) {
				pids = append(pids, pid)
			}
		}
		return pids
	}
	out, err := exec.Command("ps", "-A", "-E", "-ww", "-o", "pid=,command=").Output()
	if err != nil {
		return nil
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || !slices.Contains(f[1:], kv) {
			continue
		}
		if pid, err := strconv.Atoi(f[0]); err == nil && pid > 1 {
			pids = append(pids, pid)
		}
	}
	return pids
}
