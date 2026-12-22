//go:build unix

package lane

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// LockWait is how long Lock waits for another claim or plan to finish before refusing.
// Tests may shorten it.
var LockWait = 60 * time.Second

// lockPoll is the base interval between flock attempts while waiting.
const lockPoll = 500 * time.Millisecond

// Lock takes an exclusive lock on the file at path, creating it, and returns what releases
// it. If another process holds it, Lock waits up to LockWait (polling with jitter and
// noting once on stderr) before refusing: two claims at the same moment on one host would
// otherwise pick the same item. The lock is the kernel's, so a crashed holder frees it.
func Lock(path string) (release func(), err error) {
	return lockWait(path, LockWait, lockPoll, os.Stderr)
}

// TryLock takes the exclusive lock on the file at path, creating it, without waiting. ok is
// false when another holder has it. Like Lock's, the lock is the kernel's, so a holder that
// dies frees it.
func TryLock(path string) (release func(), ok bool, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, false, nil
		}
		return nil, false, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
			f.Close()
		})
	}, true, nil
}

func lockWait(path string, limit, poll time.Duration, notice io.Writer) (release func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	deadline := start.Add(limit)
	announced := false
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			var once sync.Once
			return func() {
				once.Do(func() {
					syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
					f.Close()
				})
			}, nil
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			f.Close()
			return nil, err
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			waited := time.Since(start)
			f.Close()
			return nil, fmt.Errorf("another claim or plan is running for this project (lock %s) after waiting %s", path, formatLockWait(waited))
		}
		if !announced {
			if notice != nil {
				fmt.Fprintf(notice, "waiting for another claim or plan (lock %s)\n", path)
			}
			announced = true
		}
		sleep := jitteredPoll(poll)
		if sleep > rem {
			sleep = rem
		}
		time.Sleep(sleep)
	}
}

// jitteredPoll returns poll +/- 20% (floored at 1ms) so concurrent waiters do not wake in
// lockstep.
func jitteredPoll(poll time.Duration) time.Duration {
	if poll <= 0 {
		return time.Millisecond
	}
	span := poll / 5
	if span <= 0 {
		return poll
	}
	delta := time.Duration(rand.Int64N(2*int64(span)+1) - int64(span))
	d := poll + delta
	if d < time.Millisecond {
		return time.Millisecond
	}
	return d
}

func formatLockWait(d time.Duration) string {
	if d >= time.Second {
		return d.Round(time.Second).String()
	}
	if d >= time.Millisecond {
		return d.Round(time.Millisecond).String()
	}
	return d.String()
}
