//go:build unix

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
)

// pauseAtStart makes bare hyp's foreman start record the pause that stands when it is called,
// which is what that foreman's first claim would meet.
func pauseAtStart(t *testing.T, e *claimEnv) *[]*foreman.Pause {
	t.Helper()
	seen := &[]*foreman.Pause{}
	bareStart = func(*runFlags, []string, []string) (int, string, error) {
		p, err := foreman.ReadPause(e.jr, "acme-widgets")
		if err != nil {
			t.Fatal(err)
		}
		*seen = append(*seen, p)
		return 1, "", nil
	}
	return seen
}

func TestBareHypStartsAProjectsFirstForemanPaused(t *testing.T) {
	e, _, _ := bareEnv(t)
	seen := pauseAtStart(t, e)
	bare(t)
	if len(*seen) != 1 || (*seen)[0] == nil {
		t.Fatalf("the foreman was not started paused: %v", *seen)
	}
	if why := (*seen)[0].Reason; !strings.Contains(why, "first run") {
		t.Errorf("reason %q does not say it is the first run", why)
	}
}

func TestBareHypPausesNoLaterRun(t *testing.T) {
	e, _, _ := bareEnv(t)
	ranForeman(t, e, foreman.RunInfo{PID: 1, Since: time.Now().Add(-24 * time.Hour)})
	seen := pauseAtStart(t, e)
	bare(t)
	if len(*seen) != 1 || (*seen)[0] != nil {
		t.Fatalf("a later run is paused: %+v", *seen)
	}
}

func TestBareHypKeepsTheOperatorsPauseOnAFirstRun(t *testing.T) {
	e, _, _ := bareEnv(t)
	if code, _, errb := hyp("foreman", "pause", "-C", e.root, "--reason", "acme"); code != 0 {
		t.Fatalf("pause: %d %q", code, errb)
	}
	seen := pauseAtStart(t, e)
	bare(t)
	if len(*seen) != 1 || (*seen)[0] == nil || (*seen)[0].Reason != "acme" {
		t.Fatalf("the operator's pause is not kept: %+v", *seen)
	}
}

// The planner calls a model, so it waits out the first-run pause. A pause of the operator's
// own leaves it running, as before.
func TestForemanRunAsksNoPlannerUnderTheFirstRunPause(t *testing.T) {
	for name, c := range map[string]struct {
		reason string
		plans  int
	}{
		"the first run's":   {firstRunPause, 0},
		"the operator's":    {"acme", 1},
		"none, all resumed": {"", 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRunEnv(t)
			if c.reason != "" {
				if _, err := foreman.SetPause(r.jr, "acme-widgets", c.reason, r.now); err != nil {
					t.Fatal(err)
				}
			}
			plans := 0
			foremanHyp = func(_ context.Context, argv []string) (string, error) {
				if argv[0] == "plan" {
					plans++
					return `{"up_to_date":true}`, nil
				}
				return "", nil
			}
			out := r.foreman(t, "--once", "--claim=false", "--plan")
			if plans != c.plans {
				t.Errorf("plans %d, want %d:\n%s", plans, c.plans, out)
			}
		})
	}
}
