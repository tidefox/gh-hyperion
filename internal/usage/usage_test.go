package usage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

func fixture(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "testdata", "usage", name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestParseClaudeReadsBothWindows(t *testing.T) {
	got, err := ParseClaude(fixture(t, "claude-statusline.json"), t0)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Window{
		"five_hour": {Used: 0.375, ResetsAt: time.Unix(1797512400, 0).UTC(), SeenAt: t0, Source: ClaudeSource},
		"seven_day": {Used: 0.125, ResetsAt: time.Unix(1797933600, 0).UTC(), SeenAt: t0, Source: ClaudeSource},
	}
	if len(got) != len(want) {
		t.Fatalf("windows = %v; spend_limit is another pool and must not be read", got)
	}
	for n, w := range want {
		if !got[n].ResetsAt.Equal(w.ResetsAt) || got[n].Used != w.Used || !got[n].SeenAt.Equal(w.SeenAt) || got[n].Source != w.Source {
			t.Errorf("%s = %+v, want %+v", n, got[n], w)
		}
	}
}

func TestParseClaudeWithoutRateLimitsReturnsNothing(t *testing.T) {
	got, err := ParseClaude(fixture(t, "claude-statusline-no-limits.json"), t0)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want no windows and no error", got, err)
	}
}

func TestParseClaudeOneWindow(t *testing.T) {
	got, err := ParseClaude(fixture(t, "claude-statusline-one-window.json"), t0)
	if err != nil || len(got) != 1 || got["seven_day"].Used != 0.5 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestParseClaudeRefusesHalfAReading(t *testing.T) {
	for name, in := range map[string]string{
		"no reset":    `{"rate_limits":{"five_hour":{"used_percentage":10}}}`,
		"no percent":  `{"rate_limits":{"five_hour":{"resets_at":1797512400}}}`,
		"negative":    `{"rate_limits":{"five_hour":{"used_percentage":-1,"resets_at":1797512400}}}`,
		"zero reset":  `{"rate_limits":{"five_hour":{"used_percentage":1,"resets_at":0}}}`,
		"not numbers": `{"rate_limits":{"five_hour":{"used_percentage":"10%","resets_at":1797512400}}}`,
		"not json":    `status line`,
		"empty":       ``,
	} {
		if got, err := ParseClaude(strings.NewReader(in), t0); err == nil {
			t.Errorf("%s: got %v, want an error", name, got)
		}
	}
}

func TestParseClaudeClampsOverAFullWindow(t *testing.T) {
	got, err := ParseClaude(strings.NewReader(`{"rate_limits":{"five_hour":{"used_percentage":104.5,"resets_at":1797512400}}}`), t0)
	if err != nil || got["five_hour"].Used != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestWriteThenReadBack(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	ws, err := ParseClaude(fixture(t, "claude-statusline.json"), t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(root, "claude", ws); err != nil {
		t.Fatal(err)
	}
	s, err := Read(root, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if s.Pool != "claude" || len(s.Windows) != 2 || s.Windows["seven_day"].Used != 0.125 || !s.Windows["five_hour"].SeenAt.Equal(t0) {
		t.Errorf("snapshot = %+v", s)
	}
	fi, err := os.Stat(filepath.Join(root, "usage-claude.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("snapshot file: %v, %v", fi, err)
	}
	if ents, _ := os.ReadDir(root); len(ents) != 1 {
		t.Errorf("state directory holds %d entries, want only the snapshot (no temp file left)", len(ents))
	}
}

func TestWriteKeepsOtherWindowsAndReplacesItsOwn(t *testing.T) {
	root := t.TempDir()
	first := map[string]Window{
		"five_hour": {Used: 0.2, ResetsAt: t0.Add(time.Hour), SeenAt: t0, Source: "a"},
		"seven_day": {Used: 0.3, ResetsAt: t0.Add(24 * time.Hour), SeenAt: t0, Source: "a"},
	}
	if err := Write(root, "claude", first); err != nil {
		t.Fatal(err)
	}
	later := t0.Add(time.Minute)
	if err := Write(root, "claude", map[string]Window{"five_hour": {Used: 0.25, ResetsAt: t0.Add(time.Hour), SeenAt: later, Source: "a"}}); err != nil {
		t.Fatal(err)
	}
	s, err := Read(root, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if s.Windows["five_hour"].Used != 0.25 || !s.Windows["five_hour"].SeenAt.Equal(later) || s.Windows["seven_day"].Used != 0.3 || !s.Windows["seven_day"].SeenAt.Equal(t0) {
		t.Errorf("snapshot = %+v", s)
	}
}

func TestWriteNothingWritesNothing(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	if err := Write(root, "claude", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("state directory made for no reading: %v", err)
	}
}

func TestWriteRefusesAnInvalidWindowAndKeepsTheOldSnapshot(t *testing.T) {
	root := t.TempDir()
	good := map[string]Window{"five_hour": {Used: 0.2, ResetsAt: t0.Add(time.Hour), SeenAt: t0, Source: "a"}}
	if err := Write(root, "claude", good); err != nil {
		t.Fatal(err)
	}
	for name, w := range map[string]Window{
		"over 1":    {Used: 1.5, ResetsAt: t0, SeenAt: t0, Source: "a"},
		"no reset":  {Used: 0.1, SeenAt: t0, Source: "a"},
		"no seen":   {Used: 0.1, ResetsAt: t0, Source: "a"},
		"no source": {Used: 0.1, ResetsAt: t0, SeenAt: t0},
	} {
		if err := Write(root, "claude", map[string]Window{"five_hour": w}); err == nil {
			t.Errorf("%s: written", name)
		}
	}
	if err := Write(root, "claude", map[string]Window{"Bad Name": good["five_hour"]}); err == nil {
		t.Error("a window name that is not a word was written")
	}
	if s, err := Read(root, "claude"); err != nil || s.Windows["five_hour"].Used != 0.2 {
		t.Errorf("old snapshot = %+v, %v", s, err)
	}
}

func TestReadIsAnErrorNeverPlenty(t *testing.T) {
	root := t.TempDir()
	if _, err := Read(root, "claude"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file: %v, want ErrNotExist", err)
	}
	p := filepath.Join(root, "usage-claude.json")
	for name, body := range map[string]string{
		"not json":   `{`,
		"empty":      ``,
		"no windows": `{"pool":"claude","windows":{}}`,
		"other pool": `{"pool":"other","windows":{"five_hour":{"used":0.1,"resets_at":"2026-12-17T10:00:00Z","seen_at":"2026-12-17T10:00:00Z","source":"a"}}}`,
		"used > 1":   `{"pool":"claude","windows":{"five_hour":{"used":7,"resets_at":"2026-12-17T10:00:00Z","seen_at":"2026-12-17T10:00:00Z","source":"a"}}}`,
		"no seen_at": `{"pool":"claude","windows":{"five_hour":{"used":0.1,"resets_at":"2026-12-17T10:00:00Z","source":"a"}}}`,
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if s, err := Read(root, "claude"); err == nil {
			t.Errorf("%s: read %+v, want an error", name, s)
		}
	}
	if _, err := Read(root, "../escape"); err == nil {
		t.Error("a pool name that escapes the directory was accepted")
	}
}

func TestWriteReplacesAnUnreadableSnapshot(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "usage-claude.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := map[string]Window{"seven_day": {Used: 0.4, ResetsAt: t0.Add(time.Hour), SeenAt: t0, Source: "a"}}
	if err := Write(root, "claude", w); err != nil {
		t.Fatal(err)
	}
	if s, err := Read(root, "claude"); err != nil || s.Windows["seven_day"].Used != 0.4 {
		t.Errorf("snapshot = %+v, %v", s, err)
	}
}
