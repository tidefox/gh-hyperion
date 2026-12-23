//go:build unix

package foreman

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// A look at the lock (RunningForeman) holds it shared for an instant, so a foreman that starts
// tries a few times before it takes the lock for another's.
const (
	runLockTries = 50
	runLockPause = 2 * time.Millisecond
)

func flock(f *os.File, how int) (held bool, err error) {
	for {
		err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return true, nil
	}
	return false, err
}

// HoldRun takes the project's foreman lock and names the holder in it. It refuses while
// another foreman holds it, naming that one. The file is close-on-exec, so no lane inherits it.
func HoldRun(jr *journal.Journal, project string, info RunInfo) (release func(), err error) {
	path, err := runLockPath(jr, project)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for try := 1; ; try++ {
		held, err := flock(f, syscall.LOCK_EX)
		if err != nil {
			f.Close()
			return nil, err
		}
		if !held {
			break
		}
		if try == runLockTries {
			defer f.Close()
			return nil, runningError(readRunInfo(f), path)
		}
		time.Sleep(runLockPause)
	}
	if err := writeRunInfo(f, info); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil // closing frees the lock
}

// ReadRun is what the lock file says of the project's running foreman, or of the last one, and
// whether the lock is held. A project that never had one gives zero. It creates nothing.
func ReadRun(jr *journal.Journal, project string) (RunInfo, bool, error) {
	path, err := runLockPath(jr, project)
	if err != nil {
		return RunInfo{}, false, err
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return RunInfo{}, false, nil
	}
	if err != nil {
		return RunInfo{}, false, err
	}
	defer f.Close()
	held, err := flock(f, syscall.LOCK_SH)
	if err != nil {
		return RunInfo{}, false, err
	}
	return readRunInfo(f), held, nil
}
