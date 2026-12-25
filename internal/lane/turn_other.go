//go:build !unix

package lane

import "github.com/tidefox/gh-hyperion/internal/journal"

// Without flock nothing says whether a turn runs, and without process groups a turn cannot be
// ended from outside: both are refused, never guessed.

type turnProc struct{ PID int }

type turnProcs struct {
	Runner, Harness turnProc
	Mark            string
}

func procOf(pid int) turnProc { return turnProc{PID: pid} }

func writeTurnProcs(string, turnProcs) error { return nil }

// No process is recorded here, so none is ever found left over.
func readTurnProcs(string) turnProcs { return turnProcs{} }

func endLeftover(turnProcs) ([]int, error) { return nil, nil }

// TurnRunning cannot tell on this system.
func TurnRunning(*journal.Journal, string, string) (bool, error) { return false, errNoTurnLock }

// StopTurn cannot end a turn on this system.
func StopTurn(*journal.Journal, string, string) (func(), bool, error) {
	return nil, false, errNoTurnLock
}
