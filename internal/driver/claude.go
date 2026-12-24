package driver

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"
)

// ClaudeConfigEnv is the variable that points Claude Code at its config directory.
const ClaudeConfigEnv = "CLAUDE_CONFIG_DIR"

func init() { Register(Claude{}) }

// Claude is the Claude Code driver.
type Claude struct{}

func (Claude) Name() string        { return "claude" }
func (Claude) Binary() string      { return "claude" }
func (Claude) Attribution() string { return "claude-code" }

// Caps: Claude Code has a Stop hook, a settings file and the owner's token, and it runs
// headless with `claude -p --output-format stream-json` (ParseStream reads that stream).
func (Claude) Caps() Caps {
	return Caps{StopHook: true, Settings: true, Token: true, Reviewer: true, Headless: true, Peer: "agy"}
}

func (Claude) IdleMarker() string { return "" }

// UsagePoll is nil: Claude Code pushes its quota through the status line.
func (Claude) UsagePoll() []string { return nil }

func (Claude) DetectLimit(lines []string, now time.Time) (LimitHit, bool) {
	return matchClaudeLimit(lines, now)
}

// AgentContext: a lane runs from a config directory of its own, so nothing of the user's
// reaches it (docs/adr/0021-lane-private-claude-config.md).
func (Claude) AgentContext(string) AgentContext { return AgentContext{Isolated: true} }

// Efforts are the effort levels Claude Code takes with --effort, lowest first.
func (Claude) Efforts() []string { return []string{"low", "medium", "high", "xhigh", "max"} }

// Command is the launch line; --effort goes ahead of the prompt.
func (Claude) Command(l Launch) []string {
	argv := []string{"claude", "--session-id", l.Session, "--model", l.Model, "--settings", l.Settings}
	if l.Effort != "" {
		argv = append(argv, "--effort", l.Effort)
	}
	return append(argv, l.Prompt)
}

// Env points Claude Code at the lane's own config directory when the claim made one
// (docs/adr/0021-lane-private-claude-config.md). The token is not set here: the launch record
// is written to disk, and the token belongs to the launch only.
func (Claude) Env(l Launch) map[string]string {
	if l.ConfigDir == "" {
		return nil
	}
	return map[string]string{ClaudeConfigEnv: l.ConfigDir}
}

// Settings is the file the lane's Claude Code session loads with --settings: the lane hooks,
// the harness's own attribution switched off (the commit-msg hook stamps the trailer), a
// status line that records the quota and the deny rules.
func (Claude) Settings(s SettingsSpec) ([]byte, error) {
	cmd := func(sub string) map[string]any {
		return map[string]any{"type": "command", "command": shq(s.Hyp) + " hook " + sub + " --project " + shq(s.Project) + " --item " + shq(s.Item)}
	}
	stop := cmd("verify")
	stop["timeout"] = s.StopSeconds
	hook := func(matcher string, h ...map[string]any) []any {
		g := map[string]any{"hooks": h}
		if matcher != "" {
			g["matcher"] = matcher
		}
		return []any{g}
	}
	deny := append(ClaudeDeny(), s.DenyMore...)
	for _, p := range s.Private {
		// An absolute path is spelled with two slashes.
		p = filepath.ToSlash(p)
		deny = append(deny, "Read(/"+p+")", "Edit(/"+p+")")
	}
	settings := map[string]any{
		"attribution": map[string]any{"commit": "", "pr": "", "sessionUrl": false},
		// The status line is where Claude Code reports the account's quota: every lane records
		// it for the pacing of claims (docs/adr/0013-subscription-pacing.md).
		"statusLine":  map[string]any{"type": "command", "command": shq(s.Hyp) + " usage record --harness claude"},
		"permissions": map[string]any{"deny": deny},
		"hooks": map[string]any{
			"PreToolUse":   hook("*", cmd("no-wait")),
			"PostToolUse":  hook("*", cmd("heartbeat")),
			"Notification": hook("", cmd("heartbeat")),
			"Stop":         hook("", stop),
			// A compaction drops the brief from the lane's context; this hook prints it again.
			// CLAUDE_PROJECT_DIR is the worktree, so it still finds the brief after a cd.
			"SessionStart": hook("compact", map[string]any{"type": "command", "command": `cat "${CLAUDE_PROJECT_DIR:-.}/` + s.BriefPath + `"`}),
		},
	}
	b, err := json.MarshalIndent(settings, "", "  ")
	return append(b, '\n'), err
}

// PrivateConfig is the content of the lane's .claude.json: onboarding done, and trust for the
// lane's worktree alone, with symlinks resolved as Claude Code compares its working directory.
func (Claude) PrivateConfig(worktree string) ([]byte, error) {
	wt, err := ResolvedWorktree(worktree, "claude config")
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

// ConfigDeny keeps a lane off the .credentials.json in its private config directory. The path
// is absolute, which a Read rule spells with two slashes.
func (Claude) ConfigDeny(configDir string) string {
	return "Read(/" + filepath.ToSlash(filepath.Join(configDir, ".credentials.json")) + ")"
}

// claudeDeny is the lane's permissions.deny list: the acts that belong to Hyperion, not to a
// lane, and the files that hold a credential. It catches mistakes, not attacks: a Bash rule
// matches a command's prefix. The barriers that hold are the credential variables removed
// from the lane's environment and the pushes Hyperion makes for it.
var claudeDeny = []string{
	"Bash(git push:*)",
	"Bash(gh pr create:*)", "Bash(gh pr merge:*)", "Bash(gh pr review:*)", "Bash(gh auth:*)",
	"Bash(hyp push:*)", "Bash(hyp automerge:*)", "Bash(hyp credential:*)",
	"Bash(gh hyperion push:*)", "Bash(gh hyperion automerge:*)", "Bash(gh hyperion credential:*)",
	"Bash(gh-hyperion push:*)", "Bash(gh-hyperion automerge:*)", "Bash(gh-hyperion credential:*)",
	"Read(~/.config/hyperion/**)", "Read(~/.config/gh/**)",
	"Read(~/.claude/.credentials.json)", "Read(~/.git-credentials)", "Read(~/.ssh/**)",
}

// ClaudeDeny returns a copy of the deny rules a Claude Code lane's settings carry.
func ClaudeDeny() []string { return append([]string(nil), claudeDeny...) }

// ResolvedWorktree is worktree as an absolute path with symlinks resolved.
func ResolvedWorktree(worktree, what string) (string, error) {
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

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
