package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

const paceTestPools = "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.70\nwindow_reserve = 0.20\nmax_age = \"3h\"\n"

// paceEnv gives a state directory, a host config with one pool and a fixed clock, and returns
// the state root.
func paceEnv(t *testing.T, now time.Time) string {
	t.Helper()
	root := usageEnv(t, now)
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if err := os.MkdirAll(filepath.Join(cfg, "hyperion"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "hyperion", "pools.toml"), []byte(paceTestPools), 0o600); err != nil {
		t.Fatal(err)
	}
	old := paceNow
	paceNow = func() time.Time { return now }
	t.Cleanup(func() { paceNow = old })
	return root
}

func paceSnapshot(t *testing.T, root string, now time.Time) {
	t.Helper()
	seen := now.Add(-time.Minute)
	if err := quota.Write(root, "claude", map[string]quota.Window{
		"seven_day": {Used: 0.1, ResetsAt: now.Add(84 * time.Hour), SeenAt: seen, Source: quota.ClaudeSource},
		"five_hour": {Used: 0.1, ResetsAt: now.Add(3 * time.Hour), SeenAt: seen, Source: quota.ClaudeSource},
	}); err != nil {
		t.Fatal(err)
	}
}

func runPace(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := runWith(append([]string{"pace"}, args...), strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

func TestPaceSetsAnOverrideAndJournalsIt(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	root := paceEnv(t, now)
	// Flags may follow the positional words.
	code, out, errs := runPace("claude", "race", "--to", "90", "--window", "short", "--for", "2h")
	if code != 0 || errs != "" || !strings.Contains(out, "mode race until 2026-12-17T12:00:00Z") {
		t.Fatalf("pace = %d, %q, %q", code, out, errs)
	}
	o, ok, err := quota.ReadOverride(root, "claude")
	if err != nil || !ok || o.Mode != "race" || o.Target != 0.9 || o.Window != "short" || !o.Until.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("override = %+v, %v, %v", o, ok, err)
	}
	es, err := (&journal.Journal{Root: root}).Read(quota.ShadowHostProject, quota.ShadowHostItem)
	if err != nil || len(es) != 1 || es[0].Kind != quota.KindOverrideSet || es[0].Fields["pool"] != "claude" {
		t.Fatalf("journal = %+v, %v", es, err)
	}
	// The default length is an hour.
	if code, out, _ := runPace("--for", "", "claude", "off"); code != 2 {
		t.Fatalf("an empty --for must be bad usage, got %d %q", code, out)
	}
	if code, _, errs := runPace("claude", "off"); code != 0 {
		t.Fatalf("pace off = %d, %q", code, errs)
	}
	if o, _, _ := quota.ReadOverride(root, "claude"); o.Mode != "off" || !o.Until.Equal(now.Add(time.Hour)) {
		t.Fatalf("default length: %+v", o)
	}
}

func TestPaceRefusesWhatItCannotHonour(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	root := paceEnv(t, now)
	for name, args := range map[string][]string{
		"unknown mode":    {"claude", "burst"},
		"over 24h":        {"claude", "off", "--for", "25h"},
		"negative length": {"claude", "off", "--for", "-1h"},
		"open ended":      {"claude", "off", "--for", "0"},
		"target over 100": {"claude", "race", "--to", "150"},
		"target zero":     {"claude", "race", "--to", "0"},
		"target with off": {"claude", "off", "--to", "50"},
		"unknown window":  {"claude", "race", "--window", "daily"},
		"no mode":         {"claude"},
		"clear plus mode": {"claude", "off", "--clear"},
		"clear plus flag": {"claude", "--clear", "--for", "1h"},
	} {
		if code, _, _ := runPace(args...); code != 2 {
			t.Errorf("%s: exit %d, want 2", name, code)
		}
	}
	// A pool that pools.toml does not name is a typo, not an override that does nothing.
	if code, _, errs := runPace("claud", "off"); code != 1 || !strings.Contains(errs, "not in pools.toml") {
		t.Errorf("unknown pool = %d, %q", code, errs)
	}
	if _, ok, _ := quota.ReadOverride(root, "claude"); ok {
		t.Error("a refused command left an override")
	}
	if _, err := os.Stat(filepath.Join(root, "pace-claud.json")); err == nil {
		t.Error("a refused command wrote a file")
	}
}

func TestPaceClearAndUsageShowSource(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	root := paceEnv(t, now)
	paceSnapshot(t, root, now)
	show := func() string {
		t.Helper()
		code, out, errs := runUsage("", "show")
		if code != 0 || errs != "" {
			t.Fatalf("show = %d, %q", code, errs)
		}
		return out
	}
	if out := show(); !strings.Contains(out, "mode: gradual, target 70% of the weekly window, source pools.toml") {
		t.Fatalf("show before:\n%s", out)
	}
	if code, _, errs := runPace("claude", "race", "--for", "30m"); code != 0 {
		t.Fatalf("pace = %d %q", code, errs)
	}
	out := show()
	for _, want := range []string{"mode: race", "source override until 2026-12-17T10:30:00Z", "pools.toml has gradual"} {
		if !strings.Contains(out, want) {
			t.Errorf("show during override lacks %q:\n%s", want, out)
		}
	}
	// After the override lapses the configured mode is back, without anyone clearing it.
	usageNow = func() time.Time { return now.Add(31 * time.Minute) }
	if out := show(); !strings.Contains(out, "mode: gradual") || !strings.Contains(out, "source pools.toml") {
		t.Fatalf("show after lapse:\n%s", out)
	}
	usageNow = func() time.Time { return now }

	code, out, errs := runPace("claude", "--clear")
	if code != 0 || errs != "" || !strings.Contains(out, "override cleared") {
		t.Fatalf("clear = %d, %q, %q", code, out, errs)
	}
	if _, ok, _ := quota.ReadOverride(root, "claude"); ok {
		t.Fatal("override survived --clear")
	}
	if out := show(); !strings.Contains(out, "source pools.toml") {
		t.Fatalf("show after clear:\n%s", out)
	}
	if code, out, _ := runPace("claude", "--clear"); code != 0 || !strings.Contains(out, "no override to clear") {
		t.Fatalf("second clear = %d, %q", code, out)
	}
}

// A damaged override file is shown as unknown, not as the pools.toml mode: the gate refuses on
// it, and the operator must not read plenty.
func TestUsageShowDoesNotHideADamagedOverride(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	root := paceEnv(t, now)
	paceSnapshot(t, root, now)
	if err := os.WriteFile(filepath.Join(root, "pace-claude.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, out, _ := runUsage("", "show")
	if !strings.Contains(out, "mode: unknown") || !strings.Contains(out, "claims are refused") {
		t.Fatalf("show:\n%s", out)
	}
}
