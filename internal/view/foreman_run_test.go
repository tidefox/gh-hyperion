//go:build unix

package view

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

// The run is followed through its life by one Loader, as the UI follows it.
func TestLoaderFollowsTheForemansRun(t *testing.T) {
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const project = "acme-widgets"
	l := NewLoader(Options{Root: jr.Root, Project: project})
	load := func() ForemanRun {
		t.Helper()
		v, _, err := l.Reload()
		if err != nil {
			t.Fatal(err)
		}
		return v.Foreman.Run
	}
	if r := load(); r.State != ForemanStopped || !r.Since.IsZero() {
		t.Fatalf("never ran: %+v", r)
	}

	since := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	info := foreman.RunInfo{PID: 4242, Since: since, Model: "sonnet", Effort: "high", MaxLanes: 3}
	release, err := foreman.HoldRun(jr, project, info)
	if err != nil {
		t.Fatal(err)
	}
	r := load()
	if r.State != ForemanRunning || !r.Since.Equal(since) || r.PID != 4242 || r.Model != "sonnet" || r.Effort != "high" || r.MaxLanes != 3 {
		t.Fatalf("running: %+v", r)
	}
	// The process dies: the lock is freed and no file changes.
	release()
	if r := load(); r.State != ForemanEnded || !r.Since.Equal(since) || r.PID != 0 {
		t.Fatalf("ended: %+v", r)
	}
	stopped := since.Add(time.Hour)
	if err := foreman.MarkStopped(jr, project, info, stopped); err != nil {
		t.Fatal(err)
	}
	if r := load(); r.State != ForemanStopped || !r.Since.Equal(stopped) {
		t.Fatalf("stopped: %+v", r)
	}
}

func TestForemanRunHasTheLogAndWhyNothingWasClaimed(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "acme-widgets")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	build := func(log string) ForemanRun {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "foreman.log"), []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
		v, err := Build(Options{Root: root, Project: "acme-widgets"})
		if err != nil {
			t.Fatal(err)
		}
		return v.Foreman.Run
	}

	r := build("2026-12-20T09:00:00Z foreman: started: 0 lanes on the board\n" +
		"2026-12-20T09:01:00Z foreman: nothing claimed: no item is Ready\n" +
		"2026-12-20T09:02:00Z foreman: PVTI_w1 pushed\n")
	if len(r.Log) != 3 || r.NoClaim == nil || r.NoClaim.Reason != "nothing claimed: no item is Ready" ||
		!r.NoClaim.Time.Equal(time.Date(2026, 12, 20, 9, 1, 0, 0, time.UTC)) {
		t.Fatalf("log %q, no claim %+v", r.Log, r.NoClaim)
	}
	// An earlier run's reason is not this one's.
	r = build("2026-12-20T09:01:00Z foreman: not claiming: quota\n2026-12-20T10:00:00Z foreman: started: 0 lanes\n")
	if r.NoClaim != nil {
		t.Errorf("no claim of an earlier run: %+v", r.NoClaim)
	}

	long := ""
	for range 5000 {
		long += "2026-12-20T09:00:00Z foreman: a line of the log\n"
	}
	if r = build(long); len(r.Log) != foremanLogLines || r.Log[0] != "2026-12-20T09:00:00Z foreman: a line of the log" {
		t.Errorf("%d lines, first %q", len(r.Log), r.Log[0])
	}
}
