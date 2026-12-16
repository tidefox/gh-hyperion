//go:build unix

package planner

import (
	"os/exec"
	"syscall"
)

// ownGroup starts cmd in its own process group and kills the whole group when its context
// ends, so a planner call that times out or is stopped leaves no child process behind.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
