package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lane"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

func withFakeAgyCLI(t *testing.T) (logPath string) {
	t.Helper()
	fakeDir, err := filepath.Abs(filepath.Join("..", "..", "testdata", "usage", "agy"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	logPath = filepath.Join(t.TempDir(), "agy.log")
	t.Setenv("FAKE_AGY_LOG", logPath)
	t.Setenv("FAKE_AGY_EXIT", "")
	t.Setenv("FAKE_AGY_STDERR", "")
	t.Setenv("FAKE_AGY_BODY", "")
	t.Setenv("FAKE_AGY_FILE", "")
	return logPath
}

func agyClaimAdapter() string {
	return claimAdapter + "\n[harness]\norder = [\"agy\"]\n"
}

// claimAgy claims as an operator working an agy lane: hyp launches none (ADR 0035).
func claimAgy(e *claimEnv, args ...string) (int, string, string) {
	return hyp(append([]string{"claim", "-C", e.root, "--self", "--harness", "agy"}, args...)...)
}

func TestUsageRecordAgyWritesGroupForModelAndShowReadsIt(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	root := usageEnv(t, now)
	logPath := withFakeAgyCLI(t)
	t.Setenv("HYPERION_MODEL", "")

	code, out, errs := runUsage("", "record", "--harness", "agy", "--model", "gemini-4-neon-high")
	if code != 0 || out != "" || errs != "" {
		t.Fatalf("record = %d, %q, %q; want 0 and silence", code, out, errs)
	}
	s, err := quota.Read(root, "agy")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Windows) != 2 || math.Abs(s.Windows["seven_day"].Used-0.275) > 1e-9 || math.Abs(s.Windows["five_hour"].Used-0.10) > 1e-9 {
		t.Fatalf("snapshot = %+v", s)
	}
	if s.Windows["seven_day"].Source != quota.AgySource || s.Windows["five_hour"].Source != quota.AgySource {
		t.Errorf("source = %+v, want %q", s.Windows, quota.AgySource)
	}
	if b, err := os.ReadFile(logPath); err != nil || strings.TrimSpace(string(b)) != "usage --json" {
		t.Errorf("fake agy args = %q (%v)", string(b), err)
	}

	// Default --model comes from $HYPERION_MODEL and selects the other group.
	t.Setenv("HYPERION_MODEL", "claude-sonnet-5-5-high")
	code, out, errs = runUsage("", "record", "--harness", "agy", "--pool", "agy-3p")
	if code != 0 || out != "" || errs != "" {
		t.Fatalf("record 3p = %d, %q, %q", code, out, errs)
	}
	s3p, err := quota.Read(root, "agy-3p")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(s3p.Windows["seven_day"].Used-0.15) > 1e-9 || math.Abs(s3p.Windows["five_hour"].Used-0.40) > 1e-9 {
		t.Fatalf("3p snapshot = %+v", s3p)
	}

	usageNow = func() time.Time { return now.Add(90 * time.Second) }
	code, out, errs = runUsage("", "show", "--pool", "agy")
	if code != 0 || errs != "" {
		t.Fatalf("show = %d, %q", code, errs)
	}
	for _, want := range []string{"pool agy: newest reading 2m ago", "seven_day", "27.5% used", "five_hour", "10.0% used", "source agy-usage"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output lacks %q:\n%s", want, out)
		}
	}
}

func TestUsageRecordAgyFailureWritesNothing(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

	t.Run("non-zero exit writes nothing", func(t *testing.T) {
		root := usageEnv(t, now)
		withFakeAgyCLI(t)
		t.Setenv("FAKE_AGY_EXIT", "1")
		t.Setenv("FAKE_AGY_STDERR", "not signed in")
		code, out, errs := runUsage("", "record", "--harness", "agy", "--model", "gemini-4-neon-high")
		if code != 1 || out != "" || !strings.Contains(errs, "not signed in") {
			t.Fatalf("record = %d, %q, %q; want 1 with stderr", code, out, errs)
		}
		if _, err := os.Stat(root); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("state dir created on failed poll: %v", err)
		}
	})

	t.Run("unparseable JSON writes nothing and keeps prior snapshot", func(t *testing.T) {
		root := usageEnv(t, now)
		withFakeAgyCLI(t)
		prior := map[string]quota.Window{
			"seven_day": {Used: 0.11, ResetsAt: now.Add(84 * time.Hour), SeenAt: now.Add(-20 * time.Minute), Source: quota.AgySource},
			"five_hour": {Used: 0.05, ResetsAt: now.Add(2 * time.Hour), SeenAt: now.Add(-20 * time.Minute), Source: quota.AgySource},
		}
		if err := quota.Write(root, "agy", prior); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FAKE_AGY_BODY", "not json")
		code, _, errs := runUsage("", "record", "--harness", "agy", "--model", "gemini-4-neon-high")
		if code != 1 || !strings.Contains(errs, "usage record:") {
			t.Fatalf("record = %d, %q; want 1", code, errs)
		}
		got, err := quota.Read(root, "agy")
		if err != nil || got.Windows["seven_day"].Used != 0.11 {
			t.Fatalf("prior snapshot was disturbed: %+v, %v", got, err)
		}
	})

	t.Run("bad flag combinations return 2", func(t *testing.T) {
		usageEnv(t, now)
		for _, args := range [][]string{
			{"record", "--harness", "claude", "--model", "claude-sonnet-5-5"},
			{"show", "--model", "gemini-4-neon-high"},
		} {
			if code, _, _ := runUsage("{}", args...); code != 2 {
				t.Errorf("hyp usage %v = %d, want 2", args, code)
			}
		}
	})
}

func TestClaimPollsAgyWhenMissingOrStale(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	poolsBody, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "multi.toml"))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("missing snapshot polls agy for lane model and allows claim", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		logPath := withFakeAgyCLI(t)
		e := newClaimEnv(t, agyClaimAdapter(), "claim-items.json", writeOps)
		t.Setenv("HYPERION_MODEL", "gemini-4-neon-high")

		code, _, errb := claimAgy(e)
		if code != 0 {
			t.Fatalf("claim = %d, stderr = %q; want 0", code, errb)
		}
		if b, err := os.ReadFile(logPath); err != nil || strings.TrimSpace(string(b)) != "usage --json" {
			t.Errorf("expected agy to be polled once; log = %q (%v)", string(b), err)
		}
		snap, err := quota.Read(e.jr.Root, "agy")
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(snap.Windows["seven_day"].Used-0.275) > 1e-9 {
			t.Errorf("snapshot seven_day.Used = %v, want 0.275 (Gemini group)", snap.Windows["seven_day"].Used)
		}
	})

	t.Run("fresh snapshot skips polling", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		logPath := withFakeAgyCLI(t)
		t.Setenv("FAKE_AGY_EXIT", "1") // would fail if invoked
		e := newClaimEnv(t, agyClaimAdapter(), "claim-items.json", writeOps)
		t.Setenv("HYPERION_MODEL", "gemini-4-neon-high")
		if err := quota.Write(e.jr.Root, "agy", map[string]quota.Window{
			"seven_day": {Used: 0.10, ResetsAt: now.Add(84 * time.Hour), SeenAt: now.Add(-2 * time.Minute), Source: quota.AgySource},
			"five_hour": {Used: 0.10, ResetsAt: now.Add(2 * time.Hour), SeenAt: now.Add(-2 * time.Minute), Source: quota.AgySource},
		}); err != nil {
			t.Fatal(err)
		}
		code, _, errb := claimAgy(e)
		if code != 0 {
			t.Fatalf("claim = %d, stderr = %q; want 0", code, errb)
		}
		if _, err := os.Stat(logPath); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("fresh snapshot should not have polled agy; stat = %v", err)
		}
	})

	t.Run("stale snapshot polls agy and uses group holding lane model", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		withFakeAgyCLI(t)
		e := newClaimEnv(t, agyClaimAdapter(), "claim-items.json", writeOps)
		// Add a second running agy lane in another project so running=2 -> cost = 0.06 * 3 = 0.18.
		// Gemini group: 0.275 + 0.18 = 0.455 > 0.40 pace -> refuses.
		// Claude group: 0.15 + 0.18 = 0.33 <= 0.3428 pace -> allows.
		if err := lane.Save(e.jr, lane.Info{Project: "other-project", Item: "PVTI_other01", Lane: "1", Harness: "agy", Worktree: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
		stale := now.Add(-10 * time.Minute) // multi.toml max_age = 5m
		if err := quota.Write(e.jr.Root, "agy", map[string]quota.Window{
			"seven_day": {Used: 0.05, ResetsAt: now.Add(84 * time.Hour), SeenAt: stale, Source: quota.AgySource},
			"five_hour": {Used: 0.05, ResetsAt: now.Add(2 * time.Hour), SeenAt: stale, Source: quota.AgySource},
		}); err != nil {
			t.Fatal(err)
		}

		// With Gemini model: fresh poll raises seven_day to 27.5% -> refuses on weekly pace.
		code, out, errb := claimAgy(e, "--model", "gemini-4-neon-high")
		if code != 1 || out != "" || !strings.Contains(errb, "weekly pace") || !strings.Contains(errb, "27.5% used") {
			t.Fatalf("gemini claim = %d, out=%q, stderr=%q; want weekly pace refusal from polled Gemini group", code, out, errb)
		}
		if w := e.writes(); len(w) != 0 {
			t.Errorf("refused claim wrote to GitHub: %v", w)
		}

		// Make snapshot stale again and claim with Claude model: polls Claude group (15% used) -> allows.
		// Write drops a reading older than the one kept, so the polled snapshot goes first.
		path, err := quota.Path(e.jr.Root, "agy")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := quota.Write(e.jr.Root, "agy", map[string]quota.Window{
			"seven_day": {Used: 0.05, ResetsAt: now.Add(84 * time.Hour), SeenAt: stale, Source: quota.AgySource},
			"five_hour": {Used: 0.05, ResetsAt: now.Add(2 * time.Hour), SeenAt: stale, Source: quota.AgySource},
		}); err != nil {
			t.Fatal(err)
		}
		code, _, errb = claimAgy(e, "--model", "claude-sonnet-5-5-high")
		if code != 0 {
			t.Fatalf("claude-in-agy claim = %d, stderr = %q; want 0", code, errb)
		}
	})

	t.Run("failing poll on stale snapshot writes nothing and staleness refuses claim", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		withFakeAgyCLI(t)
		t.Setenv("FAKE_AGY_EXIT", "1")
		t.Setenv("FAKE_AGY_STDERR", "quota service unreachable")
		e := newClaimEnv(t, agyClaimAdapter(), "claim-items.json", writeOps)
		t.Setenv("HYPERION_MODEL", "gemini-4-neon-high")

		stale := now.Add(-10 * time.Minute)
		if err := quota.Write(e.jr.Root, "agy", map[string]quota.Window{
			"seven_day": {Used: 0.05, ResetsAt: now.Add(84 * time.Hour), SeenAt: stale, Source: quota.AgySource},
			"five_hour": {Used: 0.05, ResetsAt: now.Add(2 * time.Hour), SeenAt: stale, Source: quota.AgySource},
		}); err != nil {
			t.Fatal(err)
		}

		code, out, errb := claimAgy(e)
		if code != 1 || out != "" {
			t.Fatalf("claim = %d, out=%q, stderr=%q; want 1 and empty stdout", code, out, errb)
		}
		for _, want := range []string{"pool agy", "seven_day", "stale"} {
			if !strings.Contains(errb, want) {
				t.Errorf("stderr lacks %q:\n%s", want, errb)
			}
		}
		if w := e.writes(); len(w) != 0 {
			t.Errorf("refused claim wrote to GitHub: %v", w)
		}
		snap, err := quota.Read(e.jr.Root, "agy")
		if err != nil || !snap.Windows["seven_day"].SeenAt.Equal(stale) {
			t.Errorf("failing poll modified stale snapshot: %+v, %v", snap, err)
		}
	})

	t.Run("unparseable poll with no snapshot writes nothing and missing rule refuses claim", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		withFakeAgyCLI(t)
		t.Setenv("FAKE_AGY_BODY", "{broken")
		e := newClaimEnv(t, agyClaimAdapter(), "claim-items.json", writeOps)
		t.Setenv("HYPERION_MODEL", "gemini-4-neon-high")

		code, out, errb := claimAgy(e)
		if code != 1 || out != "" {
			t.Fatalf("claim = %d, out=%q, stderr=%q; want 1 and empty stdout", code, out, errb)
		}
		if !strings.Contains(errb, "missing usage snapshot") {
			t.Errorf("stderr lacks missing snapshot refusal:\n%s", errb)
		}
		if _, err := quota.Read(e.jr.Root, "agy"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("expected no snapshot written, got %v", err)
		}
		if w := e.writes(); len(w) != 0 {
			t.Errorf("refused claim wrote to GitHub: %v", w)
		}
	})

	t.Run("foreman can-claim polls stale agy snapshot", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		withFakeAgyCLI(t)
		e := newClaimEnv(t, agyClaimAdapter(), "claim-items.json", writeOps)
		t.Setenv("HYPERION_MODEL", "gemini-4-neon-high")

		code, out, errb := hyp("foreman", "can-claim", "-C", e.root, "--json")
		if code != 0 {
			t.Fatalf("can-claim = %d, err=%q", code, errb)
		}
		var d claimGateDecision
		if err := json.Unmarshal([]byte(out), &d); err != nil || !d.Allow {
			t.Fatalf("can-claim = %+v (err=%v), want allow after poll", d, err)
		}
	})
}
