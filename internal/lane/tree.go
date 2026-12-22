package lane

import "os/exec"

// OwnTree starts cmd so that the end of its context kills it with every process it started,
// and EndGroup kills what an ended cmd left in its group. They are a headless turn's, for the
// conversation's turns too (internal/conductor).
func OwnTree(cmd *exec.Cmd) { ownTree(cmd) }

// EndGroup is OwnTree's second half; call it after cmd.Wait.
func EndGroup(cmd *exec.Cmd) { endGroup(cmd) }
