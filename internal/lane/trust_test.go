package lane

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeFakeClaudeJSON(t *testing.T, path string, projects map[string]map[string]any) []byte {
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

func mapEnv(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.name", "Test"},
		{"config", "user.email", "test@example.invalid"},
		{"commit", "--allow-empty", "-q", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func TestClaudeConfigPath(t *testing.T) {
	got, err := ClaudeConfigPath(mapEnv(nil), "/home/dana")
	if err != nil || got != "/home/dana/.claude.json" {
		t.Fatalf("default path = %q, %v", got, err)
	}
	got, err = ClaudeConfigPath(mapEnv(map[string]string{"CLAUDE_CONFIG_DIR": "/srv/claude-cfg/"}), "/home/dana")
	if err != nil || got != "/srv/claude-cfg/.claude.json" {
		t.Fatalf("CLAUDE_CONFIG_DIR path = %q, %v", got, err)
	}
	if _, err := ClaudeConfigPath(mapEnv(nil), ""); err == nil {
		t.Fatal("want error when neither CLAUDE_CONFIG_DIR nor home is set")
	}
}

func TestCheckClaudeTrustMissingAndUntrustedNeverWritesConfig(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "acme-widgets")
	initGitRepo(t, repo)
	cfg := filepath.Join(home, ".claude.json")

	// Missing config file.
	st := CheckClaudeTrust(ctx, repo, mapEnv(nil), home)
	if st.Trusted || st.Config != cfg || !strings.Contains(st.Reason, "does not exist") || !strings.Contains(st.Fix, "run claude once") {
		t.Fatalf("missing config = %+v", st)
	}
	if _, err := os.Stat(cfg); !os.IsNotExist(err) {
		t.Fatalf("CheckClaudeTrust created %s", cfg)
	}

	// Present config without this repository (and with a sibling prefix collision and a child path).
	orig := writeFakeClaudeJSON(t, cfg, map[string]map[string]any{
		repo + "-other":            {"hasTrustDialogAccepted": true},
		filepath.Join(repo, "sub"): {"hasTrustDialogAccepted": true},
	})
	st = CheckClaudeTrust(ctx, repo, mapEnv(nil), home)
	if st.Trusted || !strings.Contains(st.Reason, "not trusted") {
		t.Fatalf("untrusted repo = %+v", st)
	}
	got, _ := os.ReadFile(cfg)
	if !bytes.Equal(got, orig) {
		t.Fatalf("config modified on untrusted check")
	}

	// Explicit false overrides even a trusted parent directory.
	parent := filepath.Dir(repo)
	orig = writeFakeClaudeJSON(t, cfg, map[string]map[string]any{
		parent: {"hasTrustDialogAccepted": true},
		repo:   {"hasTrustDialogAccepted": false},
	})
	st = CheckClaudeTrust(ctx, repo, mapEnv(nil), home)
	if st.Trusted {
		t.Fatalf("explicit false must not be trusted: %+v", st)
	}
	got, _ = os.ReadFile(cfg)
	if !bytes.Equal(got, orig) {
		t.Fatalf("config modified on explicit false")
	}

	// Corrupt JSON fails closed and does not touch the file.
	corrupt := []byte("{bad")
	if err := os.WriteFile(cfg, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	st = CheckClaudeTrust(ctx, repo, mapEnv(nil), home)
	if st.Trusted || !strings.Contains(st.Reason, "could not parse") {
		t.Fatalf("corrupt config = %+v", st)
	}
	got, _ = os.ReadFile(cfg)
	if !bytes.Equal(got, corrupt) {
		t.Fatalf("corrupt config modified")
	}
}

func TestCheckClaudeTrustMatchesExactAncestorSymlinkAndWorktree(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	ws := filepath.Join(home, "src")
	repo := filepath.Join(ws, "acme-widgets")
	initGitRepo(t, repo)
	cfg := filepath.Join(home, ".claude.json")

	// Exact match (even with trailing slash in config).
	writeFakeClaudeJSON(t, cfg, map[string]map[string]any{
		repo + "/": {"hasTrustDialogAccepted": true},
	})
	if st := CheckClaudeTrust(ctx, repo, mapEnv(nil), home); !st.Trusted {
		t.Fatalf("exact match = %+v", st)
	}

	// Trusted parent below HOME covers the repository.
	writeFakeClaudeJSON(t, cfg, map[string]map[string]any{
		ws: {"hasTrustDialogAccepted": true},
	})
	if st := CheckClaudeTrust(ctx, repo, mapEnv(nil), home); !st.Trusted {
		t.Fatalf("trusted parent = %+v", st)
	}

	// Trusting HOME itself or / does not silently trust a repository beneath it.
	writeFakeClaudeJSON(t, cfg, map[string]map[string]any{
		home: {"hasTrustDialogAccepted": true},
		"/":  {"hasTrustDialogAccepted": true},
	})
	if st := CheckClaudeTrust(ctx, repo, mapEnv(nil), home); st.Trusted {
		t.Fatalf("HOME or / must not grant ancestor trust: %+v", st)
	}

	// Symlink alias matches canonical path.
	link := filepath.Join(t.TempDir(), "repo-link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	writeFakeClaudeJSON(t, cfg, map[string]map[string]any{
		repo: {"hasTrustDialogAccepted": true},
	})
	if st := CheckClaudeTrust(ctx, link, mapEnv(nil), home); !st.Trusted {
		t.Fatalf("symlink to trusted repo = %+v", st)
	}

	// Linked git worktree inherits trust of the main checkout.
	wt := filepath.Join(t.TempDir(), "acme-widgets-lane")
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "-q", "-b", "feat/wt", wt)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		exec.Command("git", "-C", repo, "worktree", "remove", "--force", wt).Run()
	})
	if st := CheckClaudeTrust(ctx, wt, mapEnv(nil), home); !st.Trusted {
		t.Fatalf("worktree of trusted repo = %+v", st)
	}

	// CLAUDE_CONFIG_DIR overrides HOME.
	cfgDir := t.TempDir()
	env := mapEnv(map[string]string{"CLAUDE_CONFIG_DIR": cfgDir})
	if st := CheckClaudeTrust(ctx, repo, env, home); st.Trusted || st.Config != filepath.Join(cfgDir, ".claude.json") {
		t.Fatalf("CLAUDE_CONFIG_DIR missing = %+v", st)
	}
	writeFakeClaudeJSON(t, filepath.Join(cfgDir, ".claude.json"), map[string]map[string]any{
		repo: {"hasTrustDialogAccepted": true},
	})
	if st := CheckClaudeTrust(ctx, repo, env, home); !st.Trusted {
		t.Fatalf("CLAUDE_CONFIG_DIR trusted = %+v", st)
	}
}

func TestCheckHarnessTrustOnlyChecksHarnessesNeedingPreTrust(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	repo := t.TempDir()

	if got := CheckHarnessTrust(ctx, []string{"agy"}, repo, mapEnv(nil), home); len(got) != 0 {
		t.Fatalf("agy needs no pre-trust, got %+v", got)
	}
	got := CheckHarnessTrust(ctx, []string{"claude", "agy", "claude"}, repo, mapEnv(nil), home)
	if len(got) != 1 || got[0].Harness != "claude" || got[0].Trusted {
		t.Fatalf("claude+agy = %+v", got)
	}
}
