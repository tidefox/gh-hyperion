package usage

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func agyFixture(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "testdata", "usage", "agy", name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func withFakeAgy(t *testing.T) (logPath string) {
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

func assertNear(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func TestParseAgySelectsModelGroup(t *testing.T) {
	geminiWeeklyReset := time.Date(2026, 12, 20, 22, 0, 0, 0, time.UTC)
	geminiShortReset := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	claudeWeeklyReset := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	claudeShortReset := time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC)

	cases := []struct {
		model       string
		wantWeekly  float64
		wantShort   float64
		weeklyReset time.Time
		shortReset  time.Time
	}{
		{"gemini-4-neon-high", 0.275, 0.10, geminiWeeklyReset, geminiShortReset},
		{"gemini-4-carbon-medium", 0.275, 0.10, geminiWeeklyReset, geminiShortReset},
		{"gemini-4-hydrogen-xhigh", 0.275, 0.10, geminiWeeklyReset, geminiShortReset},
		{"gemini-pro-orchestrator-neon", 0.275, 0.10, geminiWeeklyReset, geminiShortReset},
		{"gemini-pro-orchestrator", 0.275, 0.10, geminiWeeklyReset, geminiShortReset},
		{"claude-sonnet-5-5-high", 0.15, 0.40, claudeWeeklyReset, claudeShortReset},
		{"claude-opus-5-5-low", 0.15, 0.40, claudeWeeklyReset, claudeShortReset},
		{"claude-sonnet-5-5", 0.15, 0.40, claudeWeeklyReset, claudeShortReset},
		{"gpt-5-high", 0.15, 0.40, claudeWeeklyReset, claudeShortReset},
	}

	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			got, err := ParseAgy(agyFixture(t, "usage.json"), tc.model, t0)
			if err != nil {
				t.Fatalf("ParseAgy(%q) error = %v", tc.model, err)
			}
			if len(got) != 2 {
				t.Fatalf("got %d windows (%v), want 2", len(got), got)
			}
			w7 := got["seven_day"]
			assertNear(t, "seven_day.Used", w7.Used, tc.wantWeekly)
			if !w7.ResetsAt.Equal(tc.weeklyReset) || !w7.SeenAt.Equal(t0) || w7.Source != AgySource {
				t.Errorf("seven_day = %+v", w7)
			}
			w5 := got["five_hour"]
			assertNear(t, "five_hour.Used", w5.Used, tc.wantShort)
			if !w5.ResetsAt.Equal(tc.shortReset) || !w5.SeenAt.Equal(t0) || w5.Source != AgySource {
				t.Errorf("five_hour = %+v", w5)
			}
		})
	}
}

func TestParseAgyHandlesUnusedBucketsWithoutResetTime(t *testing.T) {
	t.Run("unused 5h bucket alongside active weekly bucket", func(t *testing.T) {
		got, err := ParseAgy(agyFixture(t, "usage-unused-group.json"), "gemini-4-neon-high", t0)
		if err != nil {
			t.Fatal(err)
		}
		assertNear(t, "seven_day.Used", got["seven_day"].Used, 0.20)
		assertNear(t, "five_hour.Used", got["five_hour"].Used, 0)
		if want := t0.Add(5 * time.Hour); !got["five_hour"].ResetsAt.Equal(want) {
			t.Errorf("five_hour.ResetsAt = %v, want %v", got["five_hour"].ResetsAt, want)
		}
	})

	t.Run("fully unused group", func(t *testing.T) {
		got, err := ParseAgy(agyFixture(t, "usage-unused-group.json"), "claude-sonnet-5-5-high", t0)
		if err != nil {
			t.Fatal(err)
		}
		assertNear(t, "seven_day.Used", got["seven_day"].Used, 0)
		assertNear(t, "five_hour.Used", got["five_hour"].Used, 0)
		if want := t0.Add(DefaultWeeklyPeriod); !got["seven_day"].ResetsAt.Equal(want) {
			t.Errorf("seven_day.ResetsAt = %v, want %v", got["seven_day"].ResetsAt, want)
		}
		if want := t0.Add(5 * time.Hour); !got["five_hour"].ResetsAt.Equal(want) {
			t.Errorf("five_hour.ResetsAt = %v, want %v", got["five_hour"].ResetsAt, want)
		}
	})
}

func TestParseAgyExplicitModelsAndSingleGroup(t *testing.T) {
	body := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Alpha","models":["alpha-1-high"],"buckets":[{"window":"weekly","remaining_fraction":0.5,"reset_time":"2026-12-21T10:00:00Z"},{"window":"5h","remaining_fraction":0.75,"reset_time":"2026-12-17T12:00:00Z"}]}]}}}`
	got, err := ParseAgy(strings.NewReader(body), "alpha-1-high", t0)
	if err != nil {
		t.Fatal(err)
	}
	assertNear(t, "seven_day.Used", got["seven_day"].Used, 0.5)
	assertNear(t, "five_hour.Used", got["five_hour"].Used, 0.25)

	// Single group allows an empty model name.
	got, err = ParseAgy(strings.NewReader(body), "", t0)
	if err != nil || len(got) != 2 {
		t.Fatalf("single group with empty model = %+v, %v", got, err)
	}
}

func TestParseAgyRefusesBadInput(t *testing.T) {
	cases := map[string]struct {
		body  string
		model string
	}{
		"not json":      {body: `not json`, model: "gemini-4-neon-high"},
		"empty":         {body: ``, model: "gemini-4-neon-high"},
		"error status":  {body: `{"status":"ERROR","error":"not signed in"}`, model: "gemini-4-neon-high"},
		"wrong command": {body: `{"status":"SUCCESS","command":{"name":"models","data":{"groups":[]}}}`, model: "gemini-4-neon-high"},
		"no groups":     {body: `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`, model: "gemini-4-neon-high"},
		"no buckets":    {body: `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[]}]}}}`, model: "gemini-4-neon-high"},
		"missing rem":   {body: `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","reset_time":"2026-12-21T10:00:00Z"}]}]}}}`, model: "gemini-4-neon-high"},
		"rem > 1":       {body: `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":1.2,"reset_time":"2026-12-21T10:00:00Z"}]}]}}}`, model: "gemini-4-neon-high"},
		"rem < 0":       {body: `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":-0.1,"reset_time":"2026-12-21T10:00:00Z"}]}]}}}`, model: "gemini-4-neon-high"},
		"no reset used": {body: `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.7}]}]}}}`, model: "gemini-4-neon-high"},
		"bad reset":     {body: `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.7,"reset_time":"tomorrow"}]}]}}}`, model: "gemini-4-neon-high"},
		"no window":     {body: `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"remaining_fraction":0.7,"reset_time":"2026-12-21T10:00:00Z"}]}]}}}`, model: "gemini-4-neon-high"},
		"dup window":    {body: `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.7,"reset_time":"2026-12-21T10:00:00Z"},{"window":"7d","remaining_fraction":0.6,"reset_time":"2026-12-21T10:00:00Z"}]}]}}}`, model: "gemini-4-neon-high"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := ParseAgy(strings.NewReader(tc.body), tc.model, t0); err == nil {
				t.Errorf("%s: got %+v, want error", name, got)
			}
		})
	}

	t.Run("unknown model", func(t *testing.T) {
		if got, err := ParseAgy(agyFixture(t, "usage.json"), "unknown-model-1", t0); err == nil {
			t.Errorf("unknown model: got %+v, want error", got)
		}
	})

	t.Run("empty model with multiple groups", func(t *testing.T) {
		if got, err := ParseAgy(agyFixture(t, "usage.json"), "", t0); err == nil {
			t.Errorf("empty model with multiple groups: got %+v, want error", got)
		}
	})

	t.Run("stopword model does not match group name", func(t *testing.T) {
		if got, err := ParseAgy(agyFixture(t, "usage.json"), "models-foo", t0); err == nil {
			t.Errorf("stopword model: got %+v, want error", got)
		}
	})
}

func TestPollAgyWithFakeBinary(t *testing.T) {
	t.Run("reads windows for requested model", func(t *testing.T) {
		logPath := withFakeAgy(t)
		got, err := PollAgy(context.Background(), "claude-sonnet-5-5-high", t0)
		if err != nil {
			t.Fatal(err)
		}
		assertNear(t, "seven_day.Used", got["seven_day"].Used, 0.15)
		assertNear(t, "five_hour.Used", got["five_hour"].Used, 0.40)
		b, err := os.ReadFile(logPath)
		if err != nil || strings.TrimSpace(string(b)) != "usage --json" {
			t.Errorf("fake agy args = %q (%v), want %q", string(b), err, "usage --json")
		}
	})

	t.Run("command failure returns stderr", func(t *testing.T) {
		withFakeAgy(t)
		t.Setenv("FAKE_AGY_EXIT", "1")
		t.Setenv("FAKE_AGY_STDERR", "not authenticated")
		if _, err := PollAgy(context.Background(), "gemini-4-neon-high", t0); err == nil || !strings.Contains(err.Error(), "not authenticated") {
			t.Fatalf("err = %v, want stderr message", err)
		}
	})

	t.Run("unparseable output fails", func(t *testing.T) {
		withFakeAgy(t)
		t.Setenv("FAKE_AGY_BODY", "{not json")
		if _, err := PollAgy(context.Background(), "gemini-4-neon-high", t0); err == nil {
			t.Fatal("expected error for unparseable output")
		}
	})
}

func TestPollHarnessRefreshesOnlyWhenMissingOrStale(t *testing.T) {
	if PollerFor("agy") == nil {
		t.Fatal("agy poller not registered")
	}
	if PollerFor("claude") != nil {
		t.Fatal("claude should not have a poller")
	}

	cfg, err := ParseConfig(poolFixture(t, "multi.toml"), "multi.toml")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("missing snapshot polls and writes", func(t *testing.T) {
		logPath := withFakeAgy(t)
		state := t.TempDir()
		if err := PollHarness(context.Background(), state, cfg, "agy", "gemini-4-neon-high", t0); err != nil {
			t.Fatal(err)
		}
		snap, err := Read(state, "agy")
		if err != nil {
			t.Fatal(err)
		}
		assertNear(t, "seven_day.Used", snap.Windows["seven_day"].Used, 0.275)
		assertNear(t, "five_hour.Used", snap.Windows["five_hour"].Used, 0.10)
		b, err := os.ReadFile(logPath)
		if err != nil || strings.TrimSpace(string(b)) != "usage --json" {
			t.Errorf("expected one poll, got %q (%v)", string(b), err)
		}
	})

	t.Run("fresh snapshot skips polling", func(t *testing.T) {
		logPath := withFakeAgy(t)
		state := t.TempDir()
		if err := Write(state, "agy", map[string]Window{
			"seven_day": {Used: 0.12, ResetsAt: t0.Add(84 * time.Hour), SeenAt: t0.Add(-2 * time.Minute), Source: AgySource},
			"five_hour": {Used: 0.05, ResetsAt: t0.Add(2 * time.Hour), SeenAt: t0.Add(-2 * time.Minute), Source: AgySource},
		}); err != nil {
			t.Fatal(err)
		}
		if err := PollHarness(context.Background(), state, cfg, "agy", "gemini-4-neon-high", t0); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(logPath); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("fresh snapshot should not have polled agy; log stat = %v", err)
		}
		snap, err := Read(state, "agy")
		if err != nil {
			t.Fatal(err)
		}
		assertNear(t, "seven_day.Used", snap.Windows["seven_day"].Used, 0.12)
	})

	t.Run("stale snapshot polls and updates", func(t *testing.T) {
		logPath := withFakeAgy(t)
		state := t.TempDir()
		stale := t0.Add(-10 * time.Minute) // multi.toml max_age is 5m
		if err := Write(state, "agy", map[string]Window{
			"seven_day": {Used: 0.12, ResetsAt: t0.Add(84 * time.Hour), SeenAt: stale, Source: AgySource},
			"five_hour": {Used: 0.05, ResetsAt: t0.Add(2 * time.Hour), SeenAt: stale, Source: AgySource},
		}); err != nil {
			t.Fatal(err)
		}
		if err := PollHarness(context.Background(), state, cfg, "agy", "claude-sonnet-5-5-high", t0); err != nil {
			t.Fatal(err)
		}
		snap, err := Read(state, "agy")
		if err != nil {
			t.Fatal(err)
		}
		assertNear(t, "seven_day.Used", snap.Windows["seven_day"].Used, 0.15)
		if !snap.Windows["seven_day"].SeenAt.Equal(t0) {
			t.Errorf("SeenAt = %v, want %v", snap.Windows["seven_day"].SeenAt, t0)
		}
		if _, err := os.Stat(logPath); err != nil {
			t.Errorf("expected agy to be polled: %v", err)
		}
	})

	t.Run("failing poll writes nothing and preserves stale snapshot", func(t *testing.T) {
		withFakeAgy(t)
		t.Setenv("FAKE_AGY_EXIT", "1")
		state := t.TempDir()
		stale := t0.Add(-10 * time.Minute)
		if err := Write(state, "agy", map[string]Window{
			"seven_day": {Used: 0.12, ResetsAt: t0.Add(84 * time.Hour), SeenAt: stale, Source: AgySource},
			"five_hour": {Used: 0.05, ResetsAt: t0.Add(2 * time.Hour), SeenAt: stale, Source: AgySource},
		}); err != nil {
			t.Fatal(err)
		}
		if err := PollHarness(context.Background(), state, cfg, "agy", "gemini-4-neon-high", t0); err == nil {
			t.Fatal("expected error from failing poll")
		}
		snap, err := Read(state, "agy")
		if err != nil {
			t.Fatal(err)
		}
		if !snap.Windows["seven_day"].SeenAt.Equal(stale) || snap.Windows["seven_day"].Used != 0.12 {
			t.Errorf("stale snapshot was modified by failing poll: %+v", snap)
		}
	})

	t.Run("unparseable poll with no snapshot writes nothing", func(t *testing.T) {
		withFakeAgy(t)
		t.Setenv("FAKE_AGY_BODY", "garbage")
		state := filepath.Join(t.TempDir(), "state")
		if err := PollHarness(context.Background(), state, cfg, "agy", "gemini-4-neon-high", t0); err == nil {
			t.Fatal("expected error from unparseable poll")
		}
		if _, err := os.Stat(state); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("state dir was created on failing poll: %v", err)
		}
	})
}
