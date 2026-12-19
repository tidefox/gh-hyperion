package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lane"
)

const testClaudeToken = "sk-ant-oat01-doctor-test-token"

// writeClaudeToken puts a usable Claude Code token file in the config directory XDG_CONFIG_HOME
// names and returns its path.
func writeClaudeToken(t *testing.T) string {
	t.Helper()
	cfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "hyperion")
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(cfg, lane.ClaudeTokenFile)
	// WriteFile keeps the mode of a file that exists: a test that loosened it must not leak.
	if err := os.WriteFile(p, []byte(testClaudeToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDoctorChecksTheClaudeTokenFileAndNeverPrintsIt(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	p := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "hyperion", "claude-oauth-token")

	code, out := doctor(t, lane)
	if code != 0 || !strings.Contains(out, "ok    the Claude Code token file is usable ("+p+")") {
		t.Fatalf("a good token file: code %d\n%s", code, out)
	}
	if strings.Contains(out, testClaudeToken) {
		t.Fatalf("doctor printed the token\n%s", out)
	}

	for name, spoil := range map[string]func(){
		"missing":    func() { os.Remove(p) },
		"empty":      func() { os.WriteFile(p, nil, 0o600) },
		"world read": func() { os.WriteFile(p, []byte(testClaudeToken), 0o644); os.Chmod(p, 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			writeClaudeToken(t)
			spoil()
			code, out := doctor(t, lane)
			failing := lines(out, "FAIL")
			if code != 1 || len(failing) != 1 || !strings.Contains(failing[0], "the Claude Code token file is usable") {
				t.Fatalf("want only the token check to fail, got code %d, %q\n%s", code, failing, out)
			}
			if !strings.Contains(out, "claude setup-token") || strings.Contains(out, testClaudeToken) {
				t.Fatalf("the fix must name claude setup-token and the output must not hold the token\n%s", out)
			}
		})
	}
}

func TestDoctorSkipsTheClaudeTokenWhenAdapterDoesNotOrderClaude(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	os.Remove(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "hyperion", "claude-oauth-token"))
	adapter := strings.Replace(doctorAdapter, `["claude", "agy"]`, `["agy"]`, 1)
	if err := os.WriteFile(filepath.Join(lane, ".hyperion.toml"), []byte(adapter), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out := doctor(t, lane)
	if code != 0 || strings.Contains(out, "Claude Code token") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestDoctorNeverLooksAtTheUsersOwnClaudeConfig(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	home := os.Getenv("HOME")
	for _, f := range []string{".claude.json", filepath.Join(".claude", "CLAUDE.md"), filepath.Join(".claude", "settings.json")} {
		os.MkdirAll(filepath.Dir(filepath.Join(home, f)), 0o755)
		os.WriteFile(filepath.Join(home, f), []byte("{}"), 0o644)
	}
	code, out := doctor(t, lane)
	if code != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	if strings.Contains(out, ".claude.json") || strings.Contains(out, filepath.Join(home, ".claude")) || strings.Contains(out, "trusts ") {
		t.Fatalf("doctor still looks at the user's Claude Code config\n%s", out)
	}
	if !strings.Contains(out, "info  claude: lanes run with a private config directory") {
		t.Fatalf("no line about the lane's private directory\n%s", out)
	}
}
