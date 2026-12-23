//go:build unix

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func TestForemanRunResumesAParkedHeadlessLane(t *testing.T) {
	r := newRunEnv(t)
	reset := r.now.Add(time.Hour).Truncate(time.Second)
	if code, _, errb := hyp("lane", "park", "-C", r.root, "--pool", "claude", "--reset-at", reset.Format(time.RFC3339), holdItem); code != 0 {
		t.Fatalf("park: code %d, stderr %q", code, errb)
	}

	r.foreman(t, "--once")
	if len(r.ops)+len(r.reopens) != 0 {
		t.Fatalf("before the reset: ops %v, reopens %v", r.ops, r.reopens)
	}

	r.now = reset.Add(time.Minute)
	out := r.foreman(t, "--once")
	if len(r.reopens) != 1 || r.reopens[0] != foreman.ResumeText() {
		t.Fatalf("after the reset: reopens %q, out:\n%s", r.reopens, out)
	}
	es, err := r.jr.Read("acme-widgets", holdItem)
	if err != nil {
		t.Fatal(err)
	}
	if countKind(es, lanerec.KindResumed) != 1 || countKind(es, lanerec.KindWake) != 0 || !strings.Contains(out, " resume ") {
		t.Errorf("resumed %d, wakes %d, out:\n%s", countKind(es, lanerec.KindResumed), countKind(es, lanerec.KindWake), out)
	}
}
