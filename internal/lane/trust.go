package lane

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// A Claude Code lane runs with a config directory of its own (docs/adr/0021-lane-private-claude-config.md):
// no user skills, plugins, settings or MCP servers, and a login that is a token the owner
// saved, never the user's .credentials.json.
const (
	// ClaudeTokenFile is the file in the config directory (~/.config/hyperion) that holds the
	// token `claude setup-token` prints, mode 0600, owned by the user running hyp.
	ClaudeTokenFile = "claude-oauth-token"
	// ClaudeTokenEnv is the variable Claude Code reads the token from.
	ClaudeTokenEnv = "CLAUDE_CODE_OAUTH_TOKEN"
	// ClaudeConfigEnv is the variable that points Claude Code at its config directory.
	ClaudeConfigEnv = "CLAUDE_CONFIG_DIR"
)

// ReadClaudeToken returns the token in path. It refuses a file that is missing, is not a
// regular file, is empty, holds whitespace or control characters, can be read by anyone but
// its owner, or belongs to someone else, and the refusal names the file and the fix. It never
// falls back to the user's own login, and no error holds the token.
func ReadClaudeToken(path string) (string, error) {
	fix := "; run `claude setup-token` and save the token it prints to " + path + " (mode 0600, owned by you)"
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("no " + ClaudeTokenFile + " file: " + path + " does not exist" + fix)
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	switch {
	case !fi.Mode().IsRegular():
		return "", errors.New(path + " is not a regular file" + fix)
	case fi.Mode().Perm()&0o077 != 0:
		return "", errors.New(path + " can be read by others; run chmod 600 on it, and replace the token, as it may have been seen" + fix)
	case !ownedByCaller(fi):
		return "", errors.New(path + " belongs to another user" + fix)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		return "", errors.New(path + " is empty" + fix)
	}
	if strings.IndexFunc(tok, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", errors.New(path + " has whitespace or control characters inside the token" + fix)
	}
	return tok, nil
}

// WithClaudeToken returns a copy of i whose launch environment also holds the token. The
// token belongs to the launch only: it is added to what a command prints for rex/lane.lua,
// never to the lane's record, its settings, the brief or the journal.
func WithClaudeToken(i Info, token string) Info {
	env := make(map[string]string, len(i.Launch.Env)+1)
	for k, v := range i.Launch.Env {
		env[k] = v
	}
	env[ClaudeTokenEnv] = token
	i.Launch.Env = env
	return i
}

// ClaudeConfig is the content of the lane's .claude.json: onboarding done, and trust for the
// lane's worktree alone, with symlinks resolved as Claude Code compares its working directory.
// It trusts no other path, and nothing is written to the user's own ~/.claude.json.
func ClaudeConfig(worktree string) ([]byte, error) {
	wt, err := resolvedWorktree(worktree, "claude config")
	if err != nil {
		return nil, err
	}
	cfg := map[string]any{
		"hasCompletedOnboarding": true,
		"projects": map[string]any{
			wt: map[string]any{
				"hasTrustDialogAccepted":        true,
				"hasCompletedProjectOnboarding": true,
			},
		},
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	return append(b, '\n'), err
}

// SeedClaudeConfig creates the lane's private Claude Code config directory (mode 0700) and
// writes the one file Hyperion puts there, .claude.json (ClaudeConfig). A directory that is
// already there is reused, so a relaunch finds its session again.
func SeedClaudeConfig(dir, worktree string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("claude config: empty directory")
	}
	b, err := ClaudeConfig(worktree)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	p := filepath.Join(dir, ".claude.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return err
	}
	return os.Chmod(p, 0o600)
}

// resolvedWorktree is worktree as an absolute path with symlinks resolved.
func resolvedWorktree(worktree, what string) (string, error) {
	if strings.TrimSpace(worktree) == "" {
		return "", errors.New(what + ": empty worktree path")
	}
	wt, err := filepath.Abs(worktree)
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(wt); err == nil {
		wt = r
	}
	return wt, nil
}
