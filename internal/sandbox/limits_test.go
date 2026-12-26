package sandbox

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/sandbox/sandboxtest"
)

// hogEnv makes the test binary hold that much memory and wait.
const hogEnv = "HYP_TEST_HOG"

func init() {
	if os.Getenv(hogEnv) == "" {
		return
	}
	b := make([]byte, 200<<20)
	for i := 0; i < len(b); i += 4096 {
		b[i] = 1
	}
	time.Sleep(30 * time.Second)
	runtime.KeepAlive(b)
	os.Exit(0)
}

// runaway starts far more processes than any limit of these tests, but not without end: a watch
// that fails must not take the host with it.
const runaway = `i=0; while [ $i -lt 400 ]; do sleep 20 & i=$((i+1)); done; wait`

// watched runs cmd under l and returns the limit it was ended at.
func watched(t *testing.T, cmd *exec.Cmd, l Limits) string {
	t.Helper()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := Watch(cmd.Process.Pid, l)
	start := time.Now()
	_ = cmd.Wait()
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("the run was not ended: it took %s", took)
	}
	return stop()
}

func TestWatchEndsARunThatKeepsStartingProcesses(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limits are Linux only")
	}
	for name, script := range map[string]string{
		"children": runaway,
		// The starter is gone before the watch ends the rest, which keep its group.
		"orphans": `(` + runaway + `) & sleep 20`,
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("sh", "-c", script)
			got := watched(t, cmd, Limits{Processes: 100, MemoryMB: 4096})
			if !strings.Contains(got, "host.lane_processes (100 ") {
				t.Fatalf("limit = %q", got)
			}
			if err := exec.Command("true").Run(); err != nil {
				t.Errorf("a process outside the run cannot start another: %v", err)
			}
			// Nothing of the run's group is left, but for what has yet to be reaped.
			for deadline := time.Now().Add(5 * time.Second); syscall.Kill(-cmd.Process.Pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("processes of the run are left")
				}
			}
		})
	}
}

func TestWatchEndsARunThatPassesTheMemoryLimit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limits are Linux only")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), hogEnv+"=1")
	if got := watched(t, cmd, Limits{MemoryMB: 100}); !strings.Contains(got, "host.lane_memory_mb (100 MiB)") {
		t.Fatalf("limit = %q", got)
	}
}

func TestWatchLeavesARunInsideItsLimits(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 0.5 & sleep 0.5; wait")
	if got := watched(t, cmd, Limits{}); got != "" {
		t.Fatalf("limit = %q", got)
	}
}

func TestLimitsDefaults(t *testing.T) {
	l := Limits{}.Resolve()
	if l.Processes != DefaultProcesses || l.MemoryMB <= 0 || l.MemoryMB > DefaultMemoryMB {
		t.Errorf("defaults = %+v", l)
	}
	if set := (Limits{Processes: 70, MemoryMB: 300}); set.Resolve() != set {
		t.Errorf("a set limit changed: %+v", set.Resolve())
	}
}

func TestLimitLine(t *testing.T) {
	if got := LimitIn(LimitOutput("ran\n", "it reached x")); got != "it reached x" {
		t.Errorf("LimitIn = %q", got)
	}
	if got := LimitIn("ran"); got != "" {
		t.Errorf("LimitIn = %q", got)
	}
}

func TestUlimitScriptSetsTheLimitAndRunsTheCommand(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limits are Linux only")
	}
	out, err := exec.Command("/bin/sh", "-c", ulimitScript, "hyp-limits", "500",
		"/bin/sh", "-c", `ulimit -u 2>/dev/null || ulimit -p; echo "$1"`, "sh", "a b").CombinedOutput()
	if err != nil || string(out) != "500\na b\n" {
		t.Fatalf("output = %q, %v", out, err)
	}
}

func TestSandboxRefusesProcessesPastItsCeiling(t *testing.T) {
	if runtime.GOOS != "linux" || !countsPerNamespace() {
		sandboxtest.Skipf(t, "needs Linux 5.14")
	}
	if os.Geteuid() == 0 {
		sandboxtest.Skipf(t, "the kernel holds root to no process limit")
	}
	dir, err := os.MkdirTemp("/var/tmp", "hyp-limits-*")
	if err != nil {
		sandboxtest.Skipf(t, "no /var/tmp: %v", err)
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := Spec{LaneDir: dir, Limits: Limits{Processes: 100}}
	if _, err := Trial(ctx, s); err != nil {
		sandboxtest.Skipf(t, "skipped, no working bwrap on this host, so the kernel's limit is NOT tested here: %v", err)
	}
	// No watch: the kernel alone stops the 400.
	cmd, err := Command(ctx, s, "sh", "-c", runaway)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("400 processes started under a ceiling of 164: %s", out)
	}
	if err := exec.Command("true").Run(); err != nil {
		t.Errorf("a process outside the sandbox cannot start another: %v", err)
	}
}
