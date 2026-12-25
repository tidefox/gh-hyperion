//go:build unix

package lane

import (
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// turnLockWait is how long a turn waits for the one before it: a runner that was just told to
// stop may still be killing its processes.
const turnLockWait = 10 * time.Second

// turnLock holds off a second turn of one lane: two sessions in one worktree would undo each
// other's work.
func turnLock(path string) (func(), error) {
	return lockWait(path, turnLockWait, 100*time.Millisecond, io.Discard)
}

// ownTree starts cmd in its own process group and, when its context ends, kills it with every
// process it started.
func ownTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { killTree(cmd.Process.Pid); return nil }
}

// endGroup kills what is left of an ended cmd's process group.
func endGroup(cmd *exec.Cmd) { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

// killTree kills root and its descendants. A harness starts its tools' shells in groups of
// their own, so killing root's group is not enough. The tree is stopped before it is killed,
// so it cannot grow or lose its parents while it is read.
func killTree(root int) {
	seen := map[int]bool{root: true}
	syscall.Kill(root, syscall.SIGSTOP)
	for range 5 {
		grew := false
		for _, p := range descendants(root) {
			if !seen[p] {
				seen[p], grew = true, true
				syscall.Kill(p, syscall.SIGSTOP)
			}
		}
		if !grew {
			break
		}
	}
	own := syscall.Getpgrp()
	groups := map[int]bool{root: true}
	for p := range seen {
		if g, err := syscall.Getpgid(p); err == nil && g > 1 && g != own {
			groups[g] = true
		}
	}
	for g := range groups {
		syscall.Kill(-g, syscall.SIGKILL)
	}
	for p := range seen {
		syscall.Kill(p, syscall.SIGKILL)
	}
}

// descendants lists the processes below the roots, as ps reports their parents (Linux and macOS
// take these flags). Without ps it lists none, and killTree kills only the root's group.
func descendants(roots ...int) []int {
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=").Output()
	if err != nil {
		return nil
	}
	children := map[int][]int{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 == nil && err2 == nil && pid > 1 {
			children[ppid] = append(children[ppid], pid)
		}
	}
	var all []int
	for queue := slices.Clone(roots); len(queue) > 0; queue = queue[1:] {
		all = append(all, children[queue[0]]...)
		queue = append(queue, children[queue[0]]...)
	}
	return all
}
