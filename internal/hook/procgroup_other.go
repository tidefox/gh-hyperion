//go:build !unix

package hook

import "os/exec"

func ownGroup(cmd *exec.Cmd) {}
