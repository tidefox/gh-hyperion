//go:build !unix

package lane

import "os/exec"

// Without sessions the runner is an ordinary child.
func detach(*exec.Cmd) {}
