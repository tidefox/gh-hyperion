package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

// simClaim journals a claim of the claude pool at at, carrying the reading it saw: the week
// half over at 2026-12-17 10:00 UTC, so the 70% share's pace line is 35%.
func simClaim(t *testing.T, root, item string, at time.Time, weeklyUsed float64) {
	t.Helper()
	seen := at.Add(-time.Minute)
	snap := quota.Snapshot{Pool: "claude", Windows: map[string]quota.Window{
		"seven_day": {Used: weeklyUsed, ResetsAt: time.Date(2026, 12, 20, 22, 0, 0, 0, time.UTC), SeenAt: seen, Source: quota.ClaudeSource},
		"five_hour": {Used: 0.1, ResetsAt: time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC), SeenAt: seen, Source: quota.ClaudeSource},
	}}
	jr := &journal.Journal{Root: root, Now: func() time.Time { return at }}
	if _, err := jr.Append("acme-widgets", item, lanerec.KindClaim, map[string]any{"harness": "claude", "usage": snap}); err != nil {
		t.Fatal(err)
	}
}

func runPaceSimulate(args ...string) (int, string, string) {
	return runPace(append([]string{"simulate"}, args...)...)
}

func TestPaceSimulatePrintsEachModesDecisions(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	root := paceEnv(t, now)
	simClaim(t, root, "i1", now.Add(-2*time.Hour), 0.20)
	simClaim(t, root, "i2", now.Add(-time.Hour), 0.30)
	before := dirListing(t, root)

	code, out, errs := runPaceSimulate("--pool", "claude", "--since", "2d")
	if code != 0 || errs != "" {
		t.Fatalf("pace simulate = %d, %q, %q", code, out, errs)
	}
	for _, want := range []string{
		"pace simulate: 2026-12-15T12:00:00Z to 2026-12-17T12:00:00Z",
		"pool claude (claude), governed window seven_day: 2 claims",
		"mode gradual at 70%: 1 allowed, 1 refused",
		"mode race at 70%: 2 allowed, 0 refused",
		"mode off: 0 allowed, 2 refused",
		"acme-widgets/i2",
		"curve (seven_day",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if after := dirListing(t, root); after != before {
		t.Fatalf("pace simulate wrote to the state directory:\n%s\n--\n%s", before, after)
	}
	if _, ok, _ := quota.ReadOverride(root, "claude"); ok {
		t.Fatal("pace simulate set an override")
	}
}

func dirListing(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		out = append(out, p+" "+info.ModTime().String())
		if !info.IsDir() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out = append(out, string(b))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

func TestPaceSimulateJSON(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	root := paceEnv(t, now)
	simClaim(t, root, "i1", now.Add(-2*time.Hour), 0.20)
	simClaim(t, root, "i2", now.Add(-time.Hour), 0.30)

	code, out, errs := runPaceSimulate("--json", "--to", "50", "--since", "2026-12-16")
	if code != 0 || errs != "" {
		t.Fatalf("pace simulate --json = %d, %q", code, errs)
	}
	var rep quota.SimReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if len(rep.Pools) != 1 || rep.Pools[0].Pool != "claude" || len(rep.Pools[0].Modes) != 3 {
		t.Fatalf("report = %+v", rep)
	}
	for _, m := range rep.Pools[0].Modes {
		if len(m.Decisions) != 2 {
			t.Errorf("mode %s decisions = %+v", m.Mode, m.Decisions)
		}
		if m.Mode == quota.ModeRace && m.Target != 0.5 {
			t.Errorf("race target = %v, want 0.5", m.Target)
		}
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"since", "until", "pools"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("JSON lacks %q: %s", k, out)
		}
	}
}

func TestPaceSimulateWithNoClaimsOrNoPools(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	paceEnv(t, now)
	code, out, _ := runPaceSimulate()
	if code != 0 || !strings.Contains(out, "no claims in the period") {
		t.Fatalf("no claims = %d, %q", code, out)
	}
	code, out, _ = runPaceSimulate("--json")
	if code != 0 || !strings.Contains(out, `"pools": []`) {
		t.Fatalf("no claims JSON = %d, %q", code, out)
	}
	// No pools.toml at all: claims run unpaced.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	code, out, _ = runPaceSimulate()
	if code != 0 || !strings.Contains(out, "no pool in pools.toml") {
		t.Fatalf("no pools = %d, %q", code, out)
	}
}

func TestPaceSimulateRefusesBadInput(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	paceEnv(t, now)
	for name, args := range map[string][]string{
		"positional":  {"claude"},
		"to zero":     {"--to", "0"},
		"to over 100": {"--to", "101"},
		"window":      {"--window", "daily"},
		"since":       {"--since", "soon"},
		"unknown":     {"--bogus"},
	} {
		if code, _, errs := runPaceSimulate(args...); code != 2 || errs == "" {
			t.Errorf("%s: code %d, stderr %q", name, code, errs)
		}
	}
	code, _, errs := runPaceSimulate("--pool", "nope")
	if code != 1 || !strings.Contains(errs, `pool "nope" is not in pools.toml`) || !strings.Contains(errs, "claude") {
		t.Fatalf("unknown pool = %d, %q", code, errs)
	}
}

func TestPaceStillSetsAnOverride(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	root := paceEnv(t, now)
	if code, _, errs := runPace("claude", "off"); code != 0 {
		t.Fatalf("pace claude off = %d, %q", code, errs)
	}
	if o, ok, _ := quota.ReadOverride(root, "claude"); !ok || o.Mode != "off" {
		t.Fatalf("override = %+v, %v", o, ok)
	}
}
