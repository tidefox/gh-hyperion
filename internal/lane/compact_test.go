package lane

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type compactSettings struct {
	Hooks map[string][]struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Type, Command string
		} `json:"hooks"`
	} `json:"hooks"`
}

func claudeCompactSettings(t *testing.T) compactSettings {
	t.Helper()
	b, err := ClaudeSettings("/opt/hyp", 1800, "acme-widgets", "PVTI_x")
	if err != nil {
		t.Fatal(err)
	}
	var s compactSettings
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// A Claude lane loses its brief when its context is compacted, so its settings carry a
// SessionStart hook that fires after a compaction and prints the brief back in.
func TestClaudeSettingsCompactHook(t *testing.T) {
	groups := claudeCompactSettings(t).Hooks["SessionStart"]
	if len(groups) != 1 {
		t.Fatalf("SessionStart groups = %d, want 1", len(groups))
	}
	g := groups[0]
	if g.Matcher != "compact" {
		t.Errorf("SessionStart matcher = %q, want compact", g.Matcher)
	}
	if len(g.Hooks) != 1 || g.Hooks[0].Type != "command" {
		t.Fatalf("SessionStart hooks = %+v, want one command", g.Hooks)
	}
}

// The hook prints the lane's current brief file, read when the hook runs, not a copy taken
// when the settings were written.
func TestClaudeCompactHookPrintsBrief(t *testing.T) {
	command := claudeCompactSettings(t).Hooks["SessionStart"][0].Hooks[0].Command
	if strings.Contains(command, "/opt/hyp") {
		t.Errorf("hook needs no hyp binary, got %q", command)
	}
	wt := t.TempDir()
	if _, err := WriteBrief(wt, "# the first brief\n"); err != nil {
		t.Fatal(err)
	}
	run := func() string {
		c := exec.Command("sh", "-c", command)
		c.Dir = t.TempDir() // the session's directory may have moved; the project dir is what counts
		c.Env = append(os.Environ(), "CLAUDE_PROJECT_DIR="+wt)
		out, err := c.Output()
		if err != nil {
			t.Fatalf("hook %q: %v", command, err)
		}
		return string(out)
	}
	if got := run(); got != "# the first brief\n" {
		t.Errorf("hook printed %q", got)
	}
	if err := os.WriteFile(filepath.Join(wt, Dir, FileBrief), []byte("# the second brief\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := run(); got != "# the second brief\n" {
		t.Errorf("after the brief changed, hook printed %q", got)
	}
}

// agy lanes are unchanged: their settings only trust the worktree and carry no hooks.
func TestAgySettingsHaveNoCompactHook(t *testing.T) {
	b, err := AgySettings(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["trustedWorkspaces"] == nil {
		t.Errorf("agy settings = %s, want only trustedWorkspaces", b)
	}
}
