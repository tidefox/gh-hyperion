package main

import (
	"slices"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
)

// A bare hyp keeps the planner off when the last run on record had it off, and takes neither
// that run's limits nor its --attended. A project's first run is in bare_hyp_test.go.

func TestBareHypKeepsThePlannerOff(t *testing.T) {
	limited := foreman.RunInfo{Until: time.Now().Add(time.Hour), MaxClaims: 3, Claims: 1, ClaimOff: true, Interval: 90, Attended: true}
	off := limited
	off.PlanOff = true
	for name, c := range map[string]struct {
		last    foreman.RunInfo
		crashed bool
		want    []string
	}{
		"off, stopped":            {last: off, want: []string{"--plan=false"}},
		"off, ended without stop": {last: off, crashed: true, want: []string{"--plan=false"}},
		"on, stopped":             {last: limited},
		"on, ended without stop":  {last: limited, crashed: true},
	} {
		t.Run(name, func(t *testing.T) {
			e, starts, _ := bareEnv(t)
			c.last.PID, c.last.Since = 1, time.Now().Add(-time.Hour)
			if c.crashed {
				crashedForeman(t, e, c.last)
			} else {
				ranForeman(t, e, c.last)
			}
			bare(t)
			if len(*starts) != 1 || !slices.Equal((*starts)[0].args, c.want) {
				t.Fatalf("starts %+v, want %q", *starts, c.want)
			}
		})
	}
}
