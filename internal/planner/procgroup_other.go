//go:build !unix

package planner

import "os/exec"

func ownGroup(cmd *exec.Cmd) {}
