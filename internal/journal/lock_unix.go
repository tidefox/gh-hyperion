//go:build unix

package journal

import (
	"os"
	"syscall"
)

// lock holds an advisory lock on f until the returned func runs: exclusive for an append,
// shared for a read. A reader may otherwise see half of a concurrent append, and an
// appender may take that half for a torn tail.
func lock(f *os.File, exclusive bool) (func(), error) {
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }, nil
}
