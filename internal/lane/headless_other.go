//go:build !unix

package lane

import "os/exec"

// Without process groups a stopped turn kills claude alone, and two turns of one lane are the
// human's to avoid.
func turnLock(path string) (func(), error) { return Lock(path) }

func ownTree(*exec.Cmd) {}

func endGroup(*exec.Cmd) {}
