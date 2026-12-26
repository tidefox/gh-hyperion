package sandbox

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// watchEvery is how often a run's processes are counted.
const watchEvery = 100 * time.Millisecond

// oomScore makes the kernel end a lane's processes before the foreman or the operator's own,
// should the host run out before the watch acts.
const oomScore = "500"

// proc is one process as /proc/<pid>/stat has it.
type proc struct {
	pid, ppid, pgrp, threads int
	start                    string // with the pid, names this process and no later one
}

// Watch holds the run whose first process is root, the leader of its own process group, to l
// until stop is called. A run that reaches the process limit or passes the memory limit is
// killed whole. stop returns the limit it was ended at, or "".
func Watch(root int, l Limits) (stop func() string) {
	l = l.Resolve()
	done, result := make(chan struct{}), make(chan string, 1)
	go func() {
		// members are the processes seen to be of the run. One stays a member after its parent
		// has gone and it was handed to another.
		members := map[int]string{}
		if p, ok := readProc(root); ok {
			members[root] = p.start
		}
		tick := time.NewTicker(watchEvery)
		defer tick.Stop()
		for {
			select {
			case <-done:
				result <- ""
				return
			case <-tick.C:
			}
			run := sample(root, members)
			reason := over(run, l)
			if reason == "" {
				continue
			}
			kill(root, members)
			result <- reason
			return
		}
	}()
	return func() string {
		close(done)
		return <-result
	}
}

// over is the limit run is at, or "".
func over(run []proc, l Limits) string {
	tasks := 0
	for _, p := range run {
		tasks += max(p.threads, 1) // a zombie counts too
	}
	if tasks >= l.Processes {
		return fmt.Sprintf("it reached host.lane_processes (%d processes and threads) and was stopped", l.Processes)
	}
	limit := l.MemoryMB * 1024
	rss := 0
	for _, p := range run {
		rss += kbOf(p.pid, "status", "VmRSS:", "VmSwap:")
	}
	if rss <= limit {
		return ""
	}
	// The sum of resident sizes counts a shared page once for each process that maps it, so it
	// only says whether the dearer count, each page shared out, is worth taking.
	used := 0
	for _, p := range run {
		n := kbOf(p.pid, "smaps_rollup", "Pss:", "SwapPss:")
		if n == 0 {
			n = kbOf(p.pid, "status", "VmRSS:", "VmSwap:")
		}
		used += n
	}
	if used <= limit {
		return ""
	}
	return fmt.Sprintf("it passed host.lane_memory_mb (%d MiB) and was stopped", l.MemoryMB)
}

// sample is the processes of the run that are there now: the members, root's process group, and
// all below either. It adds those it finds to members.
func sample(root int, members map[int]string) []proc {
	dir, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	all := map[int]proc{}
	children := map[int][]int{}
	for _, d := range dir {
		pid, err := strconv.Atoi(d.Name())
		if err != nil || pid <= 1 || pid == os.Getpid() {
			continue
		}
		if p, ok := readProc(pid); ok {
			all[pid] = p
			children[p.ppid] = append(children[p.ppid], pid)
		}
	}
	var next []int
	for pid, p := range all {
		if p.pgrp == root || members[pid] == p.start {
			next = append(next, pid)
		}
	}
	var run []proc
	listed := map[int]bool{}
	for len(next) > 0 {
		pid := next[len(next)-1]
		next = next[:len(next)-1]
		p, ok := all[pid]
		if !ok || listed[pid] {
			continue
		}
		listed[pid] = true
		if members[pid] != p.start {
			members[pid] = p.start
			// What it starts from here on inherits this.
			_ = os.WriteFile("/proc/"+strconv.Itoa(pid)+"/oom_score_adj", []byte(oomScore), 0)
		}
		run = append(run, p)
		next = append(next, children[pid]...)
	}
	return run
}

// kill ends the run. All are stopped before any is killed, so that none starts another or loses
// its parent, which is what leads to it, while the rest are looked for.
func kill(root int, members map[int]string) {
	stopped := map[proc]bool{}
	var run []proc
	for deadline := time.Now().Add(5 * time.Second); ; {
		run = sample(root, members)
		grew := false
		for _, p := range run {
			key := proc{pid: p.pid, start: p.start}
			if !stopped[key] {
				stopped[key], grew = true, true
				syscall.Kill(p.pid, syscall.SIGSTOP)
			}
		}
		if !grew || time.Now().After(deadline) {
			break
		}
	}
	for _, p := range run {
		syscall.Kill(p.pid, syscall.SIGKILL)
	}
}

func readProc(pid int) (proc, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return proc{}, false
	}
	// The command's name, in brackets, may hold spaces. The state is the first field after it,
	// then ppid and pgrp; num_threads is the 18th and starttime the 20th.
	f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	if len(f) < 20 {
		return proc{}, false
	}
	p := proc{pid: pid, start: f[19]}
	p.ppid, _ = strconv.Atoi(f[1])
	p.pgrp, _ = strconv.Atoi(f[2])
	p.threads, _ = strconv.Atoi(f[17])
	return p, true
}

// kbOf is the sum of the named lines of /proc/<pid>/<file>, each in kB, or 0.
func kbOf(pid int, file string, names ...string) int {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/" + file)
	if err != nil {
		return 0
	}
	sum := 0
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		for _, name := range names {
			if f[0] == name {
				n, _ := strconv.Atoi(f[1])
				sum += n
			}
		}
	}
	return sum
}

// hostMemoryMB is the host's physical memory, or 0 when it cannot be told.
func hostMemoryMB() int {
	var s syscall.Sysinfo_t
	if syscall.Sysinfo(&s) != nil {
		return 0
	}
	return int(uint64(s.Totalram) * uint64(s.Unit) >> 20)
}

// countsPerNamespace says whether the kernel counts RLIMIT_NPROC for each user namespace, as it
// does from Linux 5.14. Before that the count is all the user's processes, and a limit set in
// one lane's sandbox would be used up by the other lanes.
func countsPerNamespace() bool {
	b, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return false
	}
	var major, minor int
	if _, err := fmt.Sscanf(string(b), "%d.%d", &major, &minor); err != nil {
		return false
	}
	return major > 5 || major == 5 && minor >= 14
}
