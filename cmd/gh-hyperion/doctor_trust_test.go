package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeClaudeConfig(t *testing.T, path string, projects map[string]map[string]any) []byte {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.MarshalIndent(map[string]any{"projects": projects}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDoctorReportsUntrustedClaudeRepositoryAndNeverMarksItTrusted(t *testing.T) {
	t.Run("missing config", func(t *testing.T) {
		lane, _, _, _ := doctorHost(t)
		cfg := filepath.Join(os.Getenv("HOME"), ".claude.json")
		_ = os.Remove(cfg)

		code, out := doctor(t, lane)
		if code != 1 {
			t.Fatalf("code %d, want 1\n%s", code, out)
		}
		failing := lines(out, "FAIL")
		if len(failing) != 1 || !strings.Contains(failing[0], "claude trusts ") {
			t.Fatalf("want only claude trust to fail, got %q\n%s", failing, out)
		}
		after := out[strings.Index(out, failing[0]):]
		if !strings.Contains(after, "fix:") || !strings.Contains(after, "run claude once") {
			t.Fatalf("missing fix instructions\n%s", out)
		}
		if _, err := os.Stat(cfg); !os.IsNotExist(err) {
			t.Fatalf("doctor must never create %s, stat err = %v", cfg, err)
		}
	})

	t.Run("repository not trusted in existing config", func(t *testing.T) {
		lane, _, _, _ := doctorHost(t)
		cfg := filepath.Join(os.Getenv("HOME"), ".claude.json")
		orig := writeClaudeConfig(t, cfg, map[string]map[string]any{
			lane:            {"hasTrustDialogAccepted": false},
			lane + "-other": {"hasTrustDialogAccepted": true},
		})

		code, out := doctor(t, lane)
		if code != 1 {
			t.Fatalf("code %d, want 1\n%s", code, out)
		}
		failing := lines(out, "FAIL")
		if len(failing) != 1 || !strings.Contains(failing[0], "claude trusts ") {
			t.Fatalf("want only claude trust to fail, got %q\n%s", failing, out)
		}
		after := out[strings.Index(out, failing[0]):]
		if !strings.Contains(after, cfg) || !strings.Contains(after, "run claude once") {
			t.Fatalf("fix should name config and action\n%s", out)
		}
		got, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, orig) {
			t.Fatalf("doctor modified %s:\ngot:  %s\nwant: %s", cfg, got, orig)
		}
	})

	t.Run("unreadable json config fails closed without touching file", func(t *testing.T) {
		lane, _, _, _ := doctorHost(t)
		cfg := filepath.Join(os.Getenv("HOME"), ".claude.json")
		orig := []byte("{not json")
		if err := os.WriteFile(cfg, orig, 0o600); err != nil {
			t.Fatal(err)
		}

		code, out := doctor(t, lane)
		if code != 1 {
			t.Fatalf("code %d, want 1\n%s", code, out)
		}
		failing := lines(out, "FAIL")
		if len(failing) != 1 || !strings.Contains(failing[0], "claude trusts ") {
			t.Fatalf("want only claude trust to fail, got %q\n%s", failing, out)
		}
		got, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, orig) {
			t.Fatalf("doctor modified %s", cfg)
		}
	})
}

func TestDoctorClaudeTrustHonoursClaudeConfigDir(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	// Even if ~/.claude.json trusts the repository, CLAUDE_CONFIG_DIR redirects Claude Code.
	writeClaudeConfig(t, filepath.Join(os.Getenv("HOME"), ".claude.json"), map[string]map[string]any{
		lane: {"hasTrustDialogAccepted": true},
	})
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)

	code, out := doctor(t, lane)
	if code != 1 || !strings.Contains(out, "FAIL  claude trusts ") || !strings.Contains(out, filepath.Join(cfgDir, ".claude.json")) {
		t.Fatalf("want FAIL naming CLAUDE_CONFIG_DIR/.claude.json, code %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, ".claude.json")); !os.IsNotExist(err) {
		t.Fatalf("doctor created config under CLAUDE_CONFIG_DIR: %v", err)
	}

	writeClaudeConfig(t, filepath.Join(cfgDir, ".claude.json"), map[string]map[string]any{
		lane: {"hasTrustDialogAccepted": true},
	})
	code, out = doctor(t, lane)
	if code != 0 || !strings.Contains(out, "ok    claude trusts ") {
		t.Fatalf("want ok when CLAUDE_CONFIG_DIR/.claude.json trusts repo, code %d\n%s", code, out)
	}
}

func TestDoctorSkipsClaudeTrustWhenAdapterDoesNotOrderClaude(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	_ = os.Remove(filepath.Join(os.Getenv("HOME"), ".claude.json"))
	adapter := strings.Replace(doctorAdapter, `["claude", "agy"]`, `["agy"]`, 1)
	if err := os.WriteFile(filepath.Join(lane, ".hyperion.toml"), []byte(adapter), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out := doctor(t, lane)
	if code != 0 || strings.Contains(out, "claude trusts ") {
		t.Fatalf("code %d\n%s", code, out)
	}
}

func TestDoctorClaudeTrustCoversLinkedWorktreeFromMainCheckout(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	wt := filepath.Join(t.TempDir(), "wt")
	cmd := exec.Command("git", "-C", lane, "worktree", "add", "-b", "feat/trust-wt", wt)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		exec.Command("git", "-C", lane, "worktree", "remove", "--force", wt).Run()
	})
	if err := os.WriteFile(filepath.Join(wt, ".hyperion.toml"), []byte(doctorAdapter), 0o644); err != nil {
		t.Fatal(err)
	}

	// Main checkout is trusted: running doctor in the linked worktree passes.
	cfg := filepath.Join(os.Getenv("HOME"), ".claude.json")
	writeClaudeConfig(t, cfg, map[string]map[string]any{
		lane: {"hasTrustDialogAccepted": true},
	})
	code, out := doctor(t, wt)
	if code != 0 || !strings.Contains(out, "ok    claude trusts ") {
		t.Fatalf("worktree with trusted main checkout: code %d\n%s", code, out)
	}

	// Untrusted main checkout: doctor fails and points to the main checkout, never modifying config.
	_ = os.Remove(cfg)
	code, out = doctor(t, wt)
	if code != 1 || !strings.Contains(out, "FAIL  claude trusts ") {
		t.Fatalf("worktree with untrusted main checkout: code %d\n%s", code, out)
	}
	if _, err := os.Stat(cfg); !os.IsNotExist(err) {
		t.Fatalf("doctor created %s", cfg)
	}
}
