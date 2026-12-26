//go:build unix

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
)

// A run's end time and claim limit are kept in its lock, for hyp foreman show and the UI's
// restart.

func TestTheRunLockKeepsTheLimits(t *testing.T) {
	r := newClaimRunEnv(t, headlessAdapter, noLanes)
	out := r.run(t, 1, "--max-claims", "3", "--until", "2026-12-24T09:00:00Z")
	info, _, err := foreman.ReadRun(r.jr, "acme-widgets")
	if err != nil {
		t.Fatal(err)
	}
	until := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	if !info.Until.Equal(until) || info.MaxClaims != 3 || info.Claims != 2 || info.ClaimOff {
		t.Fatalf("lock %+v:\n%s", info, out)
	}

	code, out, errb := hyp("foreman", "show", "-C", r.root)
	if code != 0 || !strings.Contains(out, ", until 2026-12-24T09:00:00Z, max 3 claims (2 used)") {
		t.Errorf("show: code %d, out %q, err %q", code, out, errb)
	}
	code, out, errb = hyp("foreman", "show", "-C", r.root, "--json")
	var s foremanState
	if code != 0 || json.Unmarshal([]byte(out), &s) != nil {
		t.Fatalf("show --json: code %d, out %q, err %q", code, out, errb)
	}
	if s.Until == nil || !s.Until.Equal(until) || s.MaxClaims != 3 || s.Claims != 2 {
		t.Errorf("show --json: %s", out)
	}

	r.run(t, 1, "--claim=false")
	_, out, _ = hyp("foreman", "show", "-C", r.root)
	if !strings.Contains(out, ", not claiming") || strings.Contains(out, "until") || strings.Contains(out, "max ") {
		t.Errorf("show of a run that claims nothing: %q", out)
	}
}

func TestARestartKeepsTheLimits(t *testing.T) {
	since := time.Now().Add(-time.Hour)
	end := time.Now().Add(time.Hour).UTC()
	stamp := end.Format(time.RFC3339Nano)
	for name, c := range map[string]struct {
		last foreman.RunInfo
		want []string
	}{
		"end time":      {foreman.RunInfo{Until: end}, []string{"--until", stamp}},
		"claims left":   {foreman.RunInfo{MaxClaims: 5, Claims: 2}, []string{"--max-claims", "3"}},
		"claims used":   {foreman.RunInfo{MaxClaims: 2, Claims: 2, Until: end}, []string{"--until", stamp, "--claim=false"}},
		"not claiming":  {foreman.RunInfo{ClaimOff: true}, []string{"--claim=false"}},
		"no limit, old": {foreman.RunInfo{}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			e, starts, _ := bareEnv(t)
			c.last.PID, c.last.Since = 1, since
			crashedForeman(t, e, c.last)
			if err := (&foremanRestarter{dir: "."}).Restart(); err != nil {
				t.Fatal(err)
			}
			if len(*starts) != 1 || !slices.Equal((*starts)[0].args, c.want) {
				t.Fatalf("starts %+v, want %q", *starts, c.want)
			}
		})
	}
}

func TestNoRestartPastTheLocksEndTime(t *testing.T) {
	e, starts, _ := bareEnv(t)
	crashedForeman(t, e, foreman.RunInfo{PID: 1, Since: time.Now().Add(-2 * time.Hour), Until: time.Now().Add(-time.Hour)})
	err := (&foremanRestarter{dir: "."}).Restart()
	if err == nil || !strings.Contains(err.Error(), "has passed") || len(*starts) != 0 {
		t.Errorf("err %v, starts %d", err, len(*starts))
	}
}

// Bare hyp is not the UI's restart: it starts a run with no limits (ADR 0036).
func TestBareHypTakesNoLimits(t *testing.T) {
	e, starts, _ := bareEnv(t)
	ranForeman(t, e, foreman.RunInfo{PID: 1, Since: time.Now().Add(-time.Hour), Until: time.Now().Add(time.Hour), MaxClaims: 2, ClaimOff: true})
	bare(t)
	if len(*starts) != 1 || len((*starts)[0].args) != 0 {
		t.Fatalf("starts %+v", *starts)
	}
}

func TestAnOlderLockStillReads(t *testing.T) {
	e, _, _ := bareEnv(t)
	crashedForeman(t, e, foreman.RunInfo{PID: 1, Since: time.Now()})
	old := `{"pid":7,"since":"2026-12-20T10:00:00Z","dir":"/src/acme-widgets","max_lanes":2}` + "\n"
	if err := os.WriteFile(filepath.Join(e.jr.Root, "acme-widgets", "foreman"+foreman.RunLockExt), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	info, _, err := foreman.ReadRun(e.jr, "acme-widgets")
	if err != nil || info.PID != 7 || info.MaxLanes != 2 || !info.Until.IsZero() || info.MaxClaims != 0 || info.ClaimOff {
		t.Fatalf("info %+v, err %v", info, err)
	}
}
