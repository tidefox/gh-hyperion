//go:build unix

package lane

import (
	"os/exec"
	"syscall"
)

// detach starts cmd in a session of its own: it has no controlling terminal, and neither the
// end of its starter nor of the starter's terminal signals it.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
