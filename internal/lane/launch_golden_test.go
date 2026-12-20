package lane

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// golden compares got with testdata/launch/name; HYPERION_UPDATE_GOLDEN=1 rewrites it.
func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	p := filepath.Join("testdata", "launch", name)
	if os.Getenv("HYPERION_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(p, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(got) {
		t.Errorf("%s differs from the golden file:\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

func TestGoldenClaudeLaunch(t *testing.T) {
	look := func(string) (string, error) { return "/bin/x", nil }
	i := Info{Session: "11111111-2222-3333-4444-555555555555", Settings: "/state/acme-widgets/lane/settings.json", ConfigDir: "/state/acme-widgets/lane/claude"}
	got, err := Harness([]string{"claude"}, "claude-opus-5-5", i, "/opt/hyp", look)
	if err != nil {
		t.Fatal(err)
	}
	got, err = WithEffort(got, "high")
	if err != nil {
		t.Fatal(err)
	}
	got = WithClaudeToken(got, "tok-example")
	b, _ := json.MarshalIndent(got.Launch, "", "  ")
	golden(t, "claude_launch.json", append(b, '\n'))

	i.ConfigDir = ""
	got, err = Harness([]string{"claude"}, "claude-opus-5-5", i, "/opt/hyp", look)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.MarshalIndent(got.Launch, "", "  ")
	golden(t, "claude_launch_shared_config.json", append(b, '\n'))

	if _, err := Harness([]string{"claude"}, "m", i, "/opt/hyp", func(string) (string, error) { return "", errors.New("no") }); err == nil {
		t.Error("a missing claude binary was not refused")
	}
}

func TestGoldenClaudeSettings(t *testing.T) {
	b, err := ClaudeSettings("/opt/it's here/hyp", 1800, "acme-widgets", "PVTI_x")
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "claude_settings.json", b)
	b, err = ClaudeSettings("/opt/hyp", 900, "acme-widgets", "PVTI_x", ClaudeConfigDeny("/state/claude"))
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "claude_settings_private.json", b)
}

func TestGoldenClaudePrivateConfig(t *testing.T) {
	wt := t.TempDir()
	b, err := ClaudeConfig(wt)
	if err != nil {
		t.Fatal(err)
	}
	resolved, _ := resolvedWorktree(wt, "t")
	b = []byte(string(b))
	// The worktree path varies; the golden holds a placeholder for it.
	golden(t, "claude_config.json", replaceAll(b, resolved, "/work/tree"))

	dir := filepath.Join(t.TempDir(), "cfg")
	if err := SeedClaudeConfig(dir, wt); err != nil {
		t.Fatal(err)
	}
	seeded, err := os.ReadFile(filepath.Join(dir, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(seeded) != string(b) {
		t.Errorf("seeded config differs from ClaudeConfig")
	}
	fi, _ := os.Stat(dir)
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("config dir mode = %v", fi.Mode().Perm())
	}
}

func replaceAll(b []byte, old, new string) []byte {
	return []byte(strings.ReplaceAll(string(b), old, new))
}
