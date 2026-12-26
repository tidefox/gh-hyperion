package main

import (
	"runtime"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
)

func TestDoctorShowsTheDefaultLimitsOnAHostWithNoSandbox(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limits are Linux only")
	}
	lane, _, _, _ := doctorHost(t)
	code, out := doctor(t, lane)
	for _, want := range []string{
		"info  lane process limit: 4096 processes and threads (default); only hyp's watch holds it",
		"info  lane memory limit: ",
		" MiB (default",
	} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("code %d, want %q\n%s", code, want, out)
		}
	}
}

func TestDoctorNotesLanesThatOutgrowTheHostsMemory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the limits are Linux only")
	}
	lane, _, _, _ := doctorHost(t)
	// The most the overlay takes, 4 TiB, is more than any host that runs this test has.
	overlayFor(t, lane, "[host]\nlane_processes = 500\nlane_memory_mb = 4194304\n")
	code, out := doctor(t, lane)
	for _, want := range []string{
		"info  lane process limit: 500 processes and threads (set in the host overlay)",
		"info  lane memory limit: 4194304 MiB (set in the host overlay)\n",
		"info  this host's lanes (",
	} {
		if code != 0 || strings.Contains(out, "FAIL") || !strings.Contains(out, want) {
			t.Fatalf("code %d, want %q\n%s", code, want, out)
		}
	}
}

func TestLimitLines(t *testing.T) {
	linux := limitHost{watched: true, kernel: true, memoryMB: 16384, lanes: 2}
	boxed := adapter.Host{Sandbox: "bubblewrap", LaneMemoryMB: 8192}
	for name, c := range map[string]struct {
		h    adapter.Host
		s    limitHost
		n    int
		want string
	}{
		"the kernel holds a sandbox's": {boxed, linux, 2, "the kernel does too, a quarter"},
		"an older kernel":              {boxed, limitHost{watched: true, memoryMB: 16384, lanes: 2}, 2, "only hyp's watch"},
		"no sandbox":                   {adapter.Host{LaneMemoryMB: 8192}, linux, 2, "only hyp's watch"},
		"more lanes than memory":       {boxed, limitHost{watched: true, memoryMB: 16383, lanes: 2}, 3, "come to 16384 MiB"},
		"memory that cannot be told":   {boxed, limitHost{watched: true, lanes: 99}, 2, "8192 MiB"},
		"no limits":                    {boxed, limitHost{memoryMB: 1, lanes: 2}, 1, "no process or memory limit"},
	} {
		got := limitLines(c.h, c.s)
		if len(got) != c.n || !strings.Contains(strings.Join(got, "\n"), c.want) {
			t.Errorf("%s: want %d lines with %q, got %q", name, c.n, c.want, got)
		}
	}
}
