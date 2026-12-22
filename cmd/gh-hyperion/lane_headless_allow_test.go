package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// A lane can edit its worktree's adapter, so what it may run comes from the main checkout's,
// wherever the runner was pointed.
func TestHeadlessTurnReadsLaneAllowFromTheMainCheckout(t *testing.T) {
	state, config, bin := t.TempDir(), t.TempDir(), t.TempDir()
	root, worktree := t.TempDir(), t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	adapterText := func(allow string) string {
		return "[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\n[commands]\nverify = \"true\"\nlane_allow = [\"" + allow + "\"]\n"
	}
	write(filepath.Join(root, adapter.FileName), adapterText("go test"), 0o600)
	write(filepath.Join(worktree, adapter.FileName), adapterText("make deploy"), 0o600)
	write(filepath.Join(config, "hyperion", lane.ClaudeTokenFile), "test-token\n", 0o600)
	write(filepath.Join(bin, "claude"), "#!/bin/sh\nexit 0\n", 0o700)
	settings := filepath.Join(state, "lane.settings.json")
	write(settings, `{"permissions":{"deny":["Bash(git push:*)"]}}`, 0o600)

	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	if err := lanerec.WriteState(jr, lanerec.Info{
		Project: "acme-widgets", Item: "PVTI_lane", Root: root, Worktree: worktree, Settings: settings,
		ConfigDir: filepath.Join(state, "claude"), Harness: "claude", Model: "sonnet",
		Session: "00000000-0000-4000-8000-000000000001", Runner: lanerec.RunnerHeadless,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := doLaneHeadless(context.Background(), worktree, "PVTI_lane", "", io.Discard); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Permissions struct{ Allow, Deny []string }
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Bash(go test)", "Bash(go test:*)"} {
		if !slices.Contains(s.Permissions.Allow, want) {
			t.Errorf("allow lacks %s: %q", want, s.Permissions.Allow)
		}
	}
	if slices.Contains(s.Permissions.Allow, "Bash(make deploy:*)") {
		t.Errorf("the worktree's adapter widened the lane: %q", s.Permissions.Allow)
	}
	if !slices.Equal(s.Permissions.Deny, []string{"Bash(git push:*)"}) {
		t.Errorf("deny = %q", s.Permissions.Deny)
	}
}
