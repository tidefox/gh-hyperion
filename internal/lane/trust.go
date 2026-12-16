package lane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// TrustStatus reports whether a harness has already trusted a repository so an unattended
// lane will not stop at a folder-trust prompt. Checking only reads the harness's config;
// Hyperion never marks a folder trusted on its own.
type TrustStatus struct {
	Harness string // harness name from harness.order (e.g. "claude")
	Repo    string // repository path checked
	Config  string // harness configuration file read
	Trusted bool   // true when the harness has trusted Repo
	Reason  string // why Trusted is false, or "" when Trusted is true
	Fix     string // human action to trust Repo, or "" when Trusted is true
}

// ClaudeConfigPath returns the path to Claude Code's global state file where folder trust
// is recorded: $CLAUDE_CONFIG_DIR/.claude.json when CLAUDE_CONFIG_DIR is set, else
// <home>/.claude.json.
func ClaudeConfigPath(getenv func(string) string, home string) (string, error) {
	if getenv != nil {
		if dir := strings.TrimSpace(getenv("CLAUDE_CONFIG_DIR")); dir != "" {
			return filepath.Join(filepath.Clean(dir), ".claude.json"), nil
		}
	}
	home = strings.TrimSpace(home)
	if home == "" {
		return "", errors.New("home directory is not set")
	}
	return filepath.Join(filepath.Clean(home), ".claude.json"), nil
}

// CheckHarnessTrust checks folder trust for every harness in order that requires the
// operator to trust a repository ahead of time. Harnesses whose lanes carry per-session
// trust settings (agy) need no pre-trust and are skipped.
func CheckHarnessTrust(ctx context.Context, order []string, dir string, getenv func(string) string, home string) []TrustStatus {
	var out []TrustStatus
	seen := map[string]bool{}
	for _, h := range order {
		if seen[h] {
			continue
		}
		seen[h] = true
		switch h {
		case "claude":
			out = append(out, CheckClaudeTrust(ctx, dir, getenv, home))
		case "agy":
			// agy receives per-session trustedWorkspaces via --settings for each lane's
			// worktree, so it does not prompt on a new repository.
		}
	}
	return out
}

// CheckClaudeTrust reports whether Claude Code has accepted the folder-trust prompt for
// the repository containing dir. It only reads Claude Code's config file and never creates
// or modifies it.
func CheckClaudeTrust(ctx context.Context, dir string, getenv func(string) string, home string) TrustStatus {
	repo, candidates := trustTargets(ctx, dir)
	fix := claudeTrustFix(repo)

	cfgPath, err := ClaudeConfigPath(getenv, home)
	if err != nil {
		return TrustStatus{Harness: "claude", Repo: repo, Reason: err.Error(), Fix: fix}
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		reason := fmt.Sprintf("could not read %s: %v", cfgPath, err)
		if errors.Is(err, os.ErrNotExist) {
			reason = cfgPath + " does not exist"
		}
		return TrustStatus{Harness: "claude", Repo: repo, Config: cfgPath, Reason: reason, Fix: fix}
	}
	var cfg struct {
		Projects map[string]struct {
			HasTrustDialogAccepted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return TrustStatus{
			Harness: "claude",
			Repo:    repo,
			Config:  cfgPath,
			Reason:  fmt.Sprintf("could not parse %s: %v", cfgPath, err),
			Fix:     fix,
		}
	}

	entries := make(map[string]bool, len(cfg.Projects))
	for k, proj := range cfg.Projects {
		if strings.TrimSpace(k) == "" {
			continue
		}
		ck := filepath.Clean(k)
		recordTrustEntry(entries, ck, proj.HasTrustDialogAccepted)
		if rk, err := filepath.EvalSymlinks(ck); err == nil && rk != ck {
			recordTrustEntry(entries, rk, proj.HasTrustDialogAccepted)
		}
	}

	stopDirs := map[string]bool{}
	if h := strings.TrimSpace(home); h != "" {
		ch := filepath.Clean(h)
		stopDirs[ch] = true
		if rh, err := filepath.EvalSymlinks(ch); err == nil {
			stopDirs[rh] = true
		}
	}

	if isPathTrusted(candidates, entries, stopDirs) {
		return TrustStatus{Harness: "claude", Repo: repo, Config: cfgPath, Trusted: true}
	}
	return TrustStatus{
		Harness: "claude",
		Repo:    repo,
		Config:  cfgPath,
		Reason:  fmt.Sprintf("%s is not trusted in %s", repo, cfgPath),
		Fix:     fix,
	}
}

func claudeTrustFix(repo string) string {
	return fmt.Sprintf("run claude once in %s and accept the folder-trust prompt (Hyperion does not mark folders trusted on its own)", repo)
}

func recordTrustEntry(entries map[string]bool, key string, trusted bool) {
	if prev, ok := entries[key]; !ok || !prev {
		entries[key] = trusted
	}
}

// trustTargets resolves dir to its repository root (preferring the main checkout root for
// linked git worktrees) and returns the display path plus candidate directories to match.
func trustTargets(ctx context.Context, dir string) (string, []string) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = filepath.Clean(dir)
	}
	var mainRoot, toplevel string
	if common, err := Git(ctx, absDir, "rev-parse", "--git-common-dir"); err == nil && common != "" {
		if !filepath.IsAbs(common) {
			common = filepath.Join(absDir, common)
		}
		common = filepath.Clean(common)
		if filepath.Base(common) == ".git" {
			mainRoot = filepath.Dir(common)
		}
	}
	if top, err := Git(ctx, absDir, "rev-parse", "--show-toplevel"); err == nil && top != "" {
		toplevel = filepath.Clean(top)
	}

	var cands []string
	add := func(p string) {
		if p == "" {
			return
		}
		for _, have := range cands {
			if have == p {
				return
			}
		}
		cands = append(cands, p)
	}
	add(mainRoot)
	add(toplevel)
	if len(cands) == 0 {
		add(absDir)
	}
	return cands[0], cands
}

func isPathTrusted(candidates []string, entries, stopDirs map[string]bool) bool {
	for _, cand := range candidates {
		aliases := []string{cand}
		if real, err := filepath.EvalSymlinks(cand); err == nil && real != cand {
			aliases = append(aliases, real)
		}
		explicitFalse := false
		for _, a := range aliases {
			if trusted, ok := entries[a]; ok {
				if trusted {
					return true
				}
				explicitFalse = true
			}
		}
		if explicitFalse {
			continue
		}
		for _, a := range aliases {
			for cur := filepath.Dir(a); cur != filepath.Dir(cur); cur = filepath.Dir(cur) {
				if stopDirs[cur] {
					break
				}
				if entries[cur] {
					return true
				}
			}
		}
	}
	return false
}
