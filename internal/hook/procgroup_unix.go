//go:build unix

package hook

import (
	"os/exec"
	"syscall"
)

// ownGroup starts cmd in its own process group and kills the whole group when its context
// ends, so a verify command that ran out of time leaves no make or test process behind.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
