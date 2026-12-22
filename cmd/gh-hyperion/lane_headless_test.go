//go:build unix

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// A claim under [lab] lane_runner = "headless" launches the runner, and the runner gives
// claude the token, the private config directory and allow rules for the adapter's commands.
func TestClaimAndRunAHeadlessLane(t *testing.T) {
	e := effortEnv(t, claimAdapter+"\n[lab]\nlane_runner = \"headless\"\n")
	t.Setenv("HYPERION_MODEL", "claude-sonnet-5-5")
	t.Setenv("HYPERION_EFFORT", "high")
	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	if argv := info.Launch.Argv; info.Runner != lanerec.RunnerHeadless || len(argv) != 6 || argv[1] != "lane" || argv[2] != "headless" || argv[5] != info.Item {
		t.Fatalf("runner = %q, argv = %v", info.Runner, argv)
	}
	if info.Launch.Env[lane.ClaudeTokenEnv] != "" {
		t.Error("the launch holds the token: the runner reads it itself")
	}
	if code, out, errb := hyp("lane", "record", "-C", e.root, "--with-token", info.Item); code != 0 || strings.Contains(out, lane.ClaudeTokenEnv) {
		t.Errorf("lane record: code %d, out %q, stderr %q", code, out, errb)
	}

	bin := t.TempDir()
	seen := filepath.Join(bin, "seen")
	script := "#!/bin/sh\nprintf '%s|%s|%s\\n' \"$CLAUDE_CODE_OAUTH_TOKEN\" \"$CLAUDE_CONFIG_DIR\" \"$*\" >'" + seen + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	// The fake claude writes no verify verdict, so the turn fails.
	if code, _, errb := hyp(info.Launch.Argv[1:]...); code != 1 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	b, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.SplitN(strings.TrimSpace(string(b)), "|", 3)
	if got[0] == "" || got[1] != info.ConfigDir || !strings.Contains(got[2], "--effort high") {
		t.Errorf("claude saw config %q, args %q, token set %v", got[1], got[2], got[0] != "")
	}
	var s struct {
		Permissions struct{ Allow, Deny []string }
	}
	raw, err := os.ReadFile(info.Settings)
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	if err != nil || !slices.Contains(s.Permissions.Allow, "Bash(make verify)") || !slices.Contains(s.Permissions.Deny, "Bash(git push:*)") {
		t.Errorf("settings: %v, allow %q, deny %q", err, s.Permissions.Allow, s.Permissions.Deny)
	}
}

func TestClaimKeepsThePaneByDefault(t *testing.T) {
	e := effortEnv(t, claimAdapter)
	t.Setenv("HYPERION_MODEL", "claude-sonnet-5-5")
	t.Setenv("HYPERION_EFFORT", "")
	code, out, errb := hyp("claim", "-C", e.root)
	var info lane.Info
	if code != 0 || json.Unmarshal([]byte(out), &info) != nil {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
	if info.Runner != "" || info.Launch.Argv[0] != "claude" {
		t.Errorf("runner = %q, argv = %v", info.Runner, info.Launch.Argv)
	}
}
