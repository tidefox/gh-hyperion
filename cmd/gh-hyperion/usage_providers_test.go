package main

import (
	"strings"
	"testing"
	"time"

	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

// The risk: a quota nothing has read, or one since reset, shown as room left.
func TestUsageListsEveryProviderAndNeverGuesses(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	root := usageEnv(t, now)
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)

	code, out, errs := runUsage("")
	if code != 0 || errs != "" {
		t.Fatalf("usage = %d, %q", code, errs)
	}
	for _, want := range []string{"Claude Code", "Codex", "Antigravity", "OpenCode",
		"nothing has recorded it", "hyp has no quota source for Codex"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "% used") {
		t.Errorf("a figure with no reading:\n%s", out)
	}

	if err := quota.Write(root, "claude", map[string]quota.Window{
		"five_hour": {Used: 0.9, ResetsAt: now.Add(-time.Hour), SeenAt: now.Add(-2 * time.Hour), Source: quota.ClaudeSource},
	}); err != nil {
		t.Fatal(err)
	}
	_, out, _ = runUsage("")
	for _, want := range []string{"five_hour  unknown: the window has reset since it was read", "read 2h0m ago",
		"seven_day  unknown: no reading of this window"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "% used") {
		t.Errorf("a reset window's figure is shown:\n%s", out)
	}
}

func TestUsageListsAgyGroupsWithoutPacingThem(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	root := usageEnv(t, now)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	withFakeAgyCLI(t)
	if code, _, errs := runUsage("", "record", "--harness", "agy", "--model", "gemini-4-neon-high"); code != 0 {
		t.Fatalf("record = %d, %q", code, errs)
	}

	_, out, _ := runUsage("")
	for _, want := range []string{"not paced, group gemini-models", "27.5% used", "not paced, group claude-and-gpt-models", "15.0% used", "resets 2026-12-21T10:00:00Z"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	cfg, err := quota.LoadConfig("")
	if err != nil || len(cfg.Pools) != 0 {
		t.Fatalf("listing made pools: %+v, %v", cfg, err)
	}

	// A pool that names a group has that group's row, not a second one.
	cfg = quota.Config{Pools: map[string]quota.Pool{"neon": {Name: "neon", Harness: "agy", Group: "Gemini Models"}}}
	var rows []string
	for _, r := range quota.Providers(root, cfg) {
		if r.Harness == "agy" {
			rows = append(rows, r.Pool+"/"+r.Group)
		}
	}
	if got := strings.Join(rows, " "); got != "neon/gemini-models /claude-and-gpt-models" {
		t.Errorf("rows = %q", got)
	}
}

func TestUsageListRefusesDamagedPools(t *testing.T) {
	usageEnv(t, time.Now())
	writePoolsConfig(t, "[pools.main]\nharness = 3\n")
	code, _, errs := runUsage("")
	if code != 1 || !strings.Contains(errs, "pools.toml") {
		t.Errorf("usage = %d, %q; want 1 and the file named", code, errs)
	}
}
