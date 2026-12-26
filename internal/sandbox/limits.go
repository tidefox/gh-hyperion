package sandbox

// The limits on the processes and memory of one run of a lane: a turn, a verify or a pre_pr
// (docs/adr/0042-lane-resource-limits.md). Watch holds both, sandbox or not; in a sandbox the
// kernel also refuses processes past a ceiling above the limit.

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
)

// Limits is what one run of a lane may use. A zero field is the default.
type Limits struct {
	Processes int // processes and threads together, as the kernel counts them
	MemoryMB  int // resident and swapped memory, in MiB
}

const (
	// DefaultProcesses is the process limit of a host that sets none.
	DefaultProcesses = 4096
	// DefaultMemoryMB is the memory limit of a host that sets none, where the host has at
	// least twice as much; a smaller one gets half of what it has.
	DefaultMemoryMB = 8192
)

// Resolve is l with the defaults filled in.
func (l Limits) Resolve() Limits {
	if l.Processes <= 0 {
		l.Processes = DefaultProcesses
	}
	if l.MemoryMB <= 0 {
		l.MemoryMB = DefaultMemoryMB
		if half := hostMemoryMB() / 2; half > 0 && half < l.MemoryMB {
			l.MemoryMB = half
		}
	}
	return l
}

// Watched says whether this system has limits at all: Watch holds nothing but on Linux.
func Watched() bool { return runtime.GOOS == "linux" }

// KernelHolds says whether the kernel too holds the process limit of a sandboxed run here:
// from Linux 5.14, and never for root.
func KernelHolds() bool { return countsPerNamespace() && os.Geteuid() != 0 }

// HostMemoryMB is the host's physical memory, or 0 when it cannot be told.
func HostMemoryMB() int { return hostMemoryMB() }

// ceiling is where the kernel refuses another process. It is above the limit, so that a run
// which starts processes without end is seen past the limit, and ended with its name, and does
// not only meet a failing fork.
func (l Limits) ceiling() int { return l.Processes + max(l.Processes/4, 64) }

type limitsKey struct{}

// WithLimits is ctx carrying l, for a command whose runner takes no limits of its own.
func WithLimits(ctx context.Context, l Limits) context.Context {
	return context.WithValue(ctx, limitsKey{}, l)
}

// LimitsFrom is the limits ctx carries, or the defaults.
func LimitsFrom(ctx context.Context) Limits {
	l, _ := ctx.Value(limitsKey{}).(Limits)
	return l.Resolve()
}

// limitLine opens the last line of the output of a command that was ended at a limit.
const limitLine = "hyperion: stopped at a resource limit: "

// LimitOutput is output with a last line that names the limit reason gives.
func LimitOutput(output, reason string) string {
	return fmt.Sprintf("%s\n%s%s", strings.TrimRight(output, "\n"), limitLine, reason)
}

// LimitIn is the reason LimitOutput put at the end of output, or "".
func LimitIn(output string) string {
	last := output[strings.LastIndexByte(output, '\n')+1:]
	reason, ok := strings.CutPrefix(last, limitLine)
	if !ok {
		return ""
	}
	return reason
}
