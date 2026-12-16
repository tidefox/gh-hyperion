package main

import (
	"fmt"
	"os"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// leftInSourceTree reports a lane's .hyperion directory in the working directory, which under
// `go test` is this package's directory in the checkout. A test that saves a lane record
// without a worktree writes one there; `hyp lane sweep` then keeps the real worktree.
func leftInSourceTree() error {
	if _, err := os.Stat(lanerec.Dir); err == nil {
		return fmt.Errorf("a test left %s in the source tree: give the lane record a t.TempDir() worktree", lanerec.Dir)
	}
	return nil
}
