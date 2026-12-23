//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// A pool parked at a usage limit holds claims until its reset.
func TestForemanRunHoldsClaimsWhileAPoolIsParked(t *testing.T) {
	r := newClaimRunEnv(t, headlessAdapter, noLanes)
	reset := r.now.Add(150 * time.Second)
	r.jr.Now = clock
	if _, err := r.jr.Append("acme-widgets", "PVTI_other", lanerec.KindParked, map[string]any{"pool": "claude", "reset_at": reset.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	held := -1
	r.at[2] = func() { held = len(r.claims) }
	out := r.run(t, 5)
	if held != 0 || len(r.claims) == 0 {
		t.Errorf("claims: %d while parked, %d in all:\n%s", held, len(r.claims), out)
	}
	wantCount(t, out, "not claiming: claude parked until "+reset.Format(time.RFC3339), 1)
	wantCount(t, out, "quota gates open; claiming resumed", 1)
}

// The use of a pool drifts from tick to tick; a gate that stays closed is said once.
func TestForemanRunSaysAClosedQuotaGateOnceWhileItsUseDrifts(t *testing.T) {
	r := newClaimRunEnv(t, headlessAdapter, noLanes)
	writeClaudeUse(t, r, 0.9)
	r.at[2] = func() { writeClaudeUse(t, r, 0.95) }
	out := r.run(t, 5)
	wantCount(t, out, "not claiming: ", 1)
}

func TestForemanRunGoesOnWithoutItsLogFile(t *testing.T) {
	r := newRunEnv(t)
	log := filepath.Join(r.jr.Root, "acme-widgets", "foreman.log")

	r.foreman(t, "--once", "--logfile=false")
	if _, err := os.Stat(log); err == nil {
		t.Fatal("--logfile=false wrote foreman.log")
	}

	if err := os.MkdirAll(log, 0o700); err != nil { // a directory cannot be appended to
		t.Fatal(err)
	}
	out := r.foreman(t, "--once")
	if strings.Count(out, "cannot write foreman.log") != 1 || !strings.Contains(out, "started: ") {
		t.Errorf("out:\n%s", out)
	}
}
