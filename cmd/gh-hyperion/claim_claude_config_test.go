package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// withoutToken is info as the state directory holds it: a claim prints the token in the
// launch's environment, and writes it nowhere.
func withoutToken(info lane.Info) lane.Info {
	env := map[string]string{}
	for k, v := range info.Launch.Env {
		if k != lane.ClaudeTokenEnv {
			env[k] = v
		}
	}
	info.Launch.Env = env
	return info
}

func TestClaimGivesAClaudeLaneAPrivateConfigDirAndTheOwnersToken(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "users-own"))
	info := claimed(t, e)

	dir, _ := e.jr.File(info.Project, info.Item, lanerec.ConfigExt)
	if info.ConfigDir != dir || info.Launch.Env[lane.ClaudeConfigEnv] != dir {
		t.Fatalf("config dir %q, env %v; want %q", info.ConfigDir, info.Launch.Env, dir)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
		t.Fatalf("%s: %v, %v", dir, st, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != ".claude.json" {
		t.Errorf("the directory holds more than the seed: %v", entries)
	}
	seed, _ := os.ReadFile(filepath.Join(dir, ".claude.json"))
	wt, _ := filepath.EvalSymlinks(info.Worktree)
	var cfg struct {
		Projects map[string]struct {
			Trusted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(seed, &cfg); err != nil || len(cfg.Projects) != 1 || !cfg.Projects[wt].Trusted {
		t.Errorf("seed %s, %v", seed, err)
	}
	if info.Launch.Env[lane.ClaudeTokenEnv] != testClaudeToken {
		t.Errorf("the launch has no token: %v", info.Launch.Env)
	}

	// The token is in the printed launch and nowhere on disk: not the record, not the
	// worktree's copy, not the settings, the brief or the seed, and the user's own config
	// directory is not read or written.
	for _, p := range []string{lanerec.RecordPath(info.Worktree), info.Brief, info.Settings, filepath.Join(dir, ".claude.json")} {
		if b, err := os.ReadFile(p); err != nil || strings.Contains(string(b), testClaudeToken) {
			t.Errorf("%s: err %v, or it holds the token", p, err)
		}
	}
	sp, _ := lanerec.StatePath(e.jr, info.Project, info.Item)
	if b, _ := os.ReadFile(sp); strings.Contains(string(b), testClaudeToken) || !strings.Contains(string(b), dir) {
		t.Errorf("state record %s", b)
	}
	if _, err := os.Stat(os.Getenv("CLAUDE_CONFIG_DIR")); !os.IsNotExist(err) {
		t.Errorf("the user's own config dir was touched: %v", err)
	}

	// The settings deny the lane its own credentials file.
	settings, _ := os.ReadFile(info.Settings)
	if !strings.Contains(string(settings), lane.ClaudeConfigDeny(dir)) {
		t.Errorf("settings do not deny %s", dir)
	}

	// rex/lane.lua reopens from `lane record --with-token`, and only that adds the token.
	_, out, _ := hyp("lane", "record", "-C", e.root, info.Item)
	if strings.Contains(out, testClaudeToken) {
		t.Errorf("lane record printed the token without --with-token:\n%s", out)
	}
	code, out, errb := hyp("lane", "record", "-C", e.root, "--with-token", info.Item)
	var got lane.Info
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil || got.Launch.Env[lane.ClaudeTokenEnv] != testClaudeToken {
		t.Errorf("--with-token: code %d, %q, stderr %q", code, out, errb)
	}
}

func TestClaimRefusesAClaudeLaneWithoutAUsableTokenFile(t *testing.T) {
	for name, spoil := range map[string]func(p string){
		"missing":    func(p string) { os.Remove(p) },
		"empty":      func(p string) { os.WriteFile(p, nil, 0o600) },
		"world read": func(p string) { os.Chmod(p, 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
			p := writeClaudeToken(t)
			spoil(p)
			code, out, errb := hyp("claim", "-C", e.root)
			if code != 1 || out != "" {
				t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
			}
			if !strings.Contains(errb, p) || !strings.Contains(errb, "claude setup-token") || strings.Contains(errb, testClaudeToken) {
				t.Errorf("the refusal must name the file and the fix: %q", errb)
			}
			if w := e.writes(); len(w) != 0 {
				t.Errorf("a refused claim wrote to the board: %v", w)
			}
			if ents, _ := filepath.Glob(filepath.Join(e.wd, "acme-widgets-*")); len(ents) != 0 {
				t.Errorf("a refused claim made a worktree: %v", ents)
			}
			if ents, _ := filepath.Glob(filepath.Join(e.jr.Root, "acme-widgets", "*.claude")); len(ents) != 0 {
				t.Errorf("a refused claim made a config dir: %v", ents)
			}
		})
	}
}

func TestLaneDoneRemovesThePrivateConfigDir(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	info := claimed(t, e)
	if _, err := os.Stat(info.ConfigDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(info.ConfigDir, "transcript"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errb := hyp("lane", "done", "-C", e.root, "--force", info.Item)
	if code != 0 {
		t.Fatalf("lane done: code %d, stderr %q", code, errb)
	}
	if _, err := os.Stat(info.ConfigDir); !os.IsNotExist(err) {
		t.Errorf("the config dir is still there: %v", err)
	}
}

func TestSelfLaneAndAgyLaneNeedNoTokenAndGetNoConfigDir(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	os.Remove(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "hyperion", lane.ClaudeTokenFile))
	code, out, errb := hyp("claim", "-C", e.root, "--self", "--harness", "claude-code", "--model", "claude-sonnet-5-5")
	if code != 0 {
		t.Fatalf("--self: code %d, stderr %q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil || info.ConfigDir != "" || info.Launch.Env[lane.ClaudeTokenEnv] != "" || info.Launch.Env[lane.ClaudeConfigEnv] != "" {
		t.Errorf("an operator lane got %+v, %v", info.Launch, err)
	}
}
