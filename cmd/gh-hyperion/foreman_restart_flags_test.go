//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
)

// The UI's restart keeps --plan=false and --interval, and drops --attended, saying so.

func TestTheRunLockKeepsTheFlags(t *testing.T) {
	r := newClaimRunEnv(t, headlessAdapter, noLanes)
	// A run with the planner on starts it as a process of its own, which here would be this test
	// binary: a stand-in answers instead.
	old := foremanHyp
	t.Cleanup(func() { foremanHyp = old })
	foremanHyp = func(context.Context, []string) (string, error) { return `{"source":"cache"}`, nil }
	for name, c := range map[string]struct {
		args     []string
		planOff  bool
		interval int
		attended bool
	}{
		"none set":         {[]string{"--plan"}, false, 0, false},
		"all set":          {[]string{"--plan=false", "--interval", "90", "--attended"}, true, 90, true},
		"default interval": {[]string{"--interval", "60", "--plan"}, false, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			out := r.run(t, 1, append([]string{"--claim=false"}, c.args...)...)
			info, _, err := foreman.ReadRun(r.jr, "acme-widgets")
			if err != nil {
				t.Fatal(err)
			}
			if info.PlanOff != c.planOff || info.Interval != c.interval || info.Attended != c.attended {
				t.Fatalf("lock %+v:\n%s", info, out)
			}
		})
	}
}

func TestARestartKeepsTheFlags(t *testing.T) {
	for name, c := range map[string]struct {
		last foreman.RunInfo
		want []string
	}{
		"planner off":  {foreman.RunInfo{PlanOff: true}, []string{"--plan=false"}},
		"interval":     {foreman.RunInfo{Interval: 90}, []string{"--interval", "90"}},
		"both":         {foreman.RunInfo{PlanOff: true, Interval: 90}, []string{"--plan=false", "--interval", "90"}},
		"neither":      {foreman.RunInfo{}, nil},
		"attended":     {foreman.RunInfo{Attended: true}, nil},
		"attended too": {foreman.RunInfo{Attended: true, PlanOff: true}, []string{"--plan=false"}},
	} {
		t.Run(name, func(t *testing.T) {
			e, starts, _ := bareEnv(t)
			c.last.PID, c.last.Since = 1, time.Now().Add(-time.Hour)
			crashedForeman(t, e, c.last)
			r := &foremanRestarter{dir: "."}
			if err := r.Restart(); err != nil {
				t.Fatal(err)
			}
			if len(*starts) != 1 || !slices.Equal((*starts)[0].args, c.want) {
				t.Fatalf("starts %+v, want %q", *starts, c.want)
			}
			out, err := os.ReadFile(filepath.Join(e.jr.Root, "acme-widgets", "foreman.log"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if said := strings.Contains(string(out), "--attended was dropped"); said != c.last.Attended {
				t.Errorf("foreman.log says --attended was dropped: %v, want %v:\n%s", said, c.last.Attended, out)
			}
		})
	}
}

func TestAnOlderLockGivesTheDefaultFlags(t *testing.T) {
	e, starts, _ := bareEnv(t)
	crashedForeman(t, e, foreman.RunInfo{PID: 1, Since: time.Now()})
	old := `{"pid":7,"since":"2026-12-20T10:00:00Z","dir":"/src/acme-widgets"}` + "\n"
	if err := os.WriteFile(filepath.Join(e.jr.Root, "acme-widgets", "foreman"+foreman.RunLockExt), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&foremanRestarter{dir: "."}).Restart(); err != nil {
		t.Fatal(err)
	}
	if len(*starts) != 1 || len((*starts)[0].args) != 0 {
		t.Fatalf("starts %+v", *starts)
	}
}
