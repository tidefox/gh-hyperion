package driver

import (
	"encoding/json"
	"path/filepath"
	"time"
)

func init() { Register(Agy{}) }

// Agy is the Antigravity CLI driver.
type Agy struct{}

func (Agy) Name() string        { return "agy" }
func (Agy) Binary() string      { return "agy" }
func (Agy) Attribution() string { return "agy" }

// Efforts is nil: agy has no effort flag.
func (Agy) Efforts() []string { return nil }

// Caps: agy has no Stop hook (its hook contract is not known here, so the foreman reads the
// screen), takes a settings file, and no reviewer is built for it yet.
func (Agy) Caps() Caps {
	return Caps{Settings: true, Peer: "claude"}
}

// IdleMarker is the footer agy prints at its input prompt when a turn has ended.
func (Agy) IdleMarker() string { return "? for shortcuts" }

// UsagePoll is the command whose JSON output is the quota windows.
func (Agy) UsagePoll() []string { return []string{"agy", "usage", "--json"} }

func (Agy) DetectLimit(lines []string, now time.Time) (LimitHit, bool) {
	return matchAgyLimit(lines, now)
}

// AgentContext: lanes inherit the user's ~/.gemini config, which cannot be isolated.
func (Agy) AgentContext(home string) AgentContext {
	return AgentContext{
		Limit: "known limit: lanes inherit the user's ~/.gemini config and cannot be isolated (no config-dir variable; --settings only adds keys)",
		Files: []string{filepath.Join(home, ".gemini", "GEMINI.md"), filepath.Join(home, ".gemini", "settings.json"),
			filepath.Join(home, ".gemini", "config", "skills.json")},
		Dirs: []string{filepath.Join(home, ".agents", "skills")},
	}
}

// Command is the launch line. Auto mode: a lane has nobody to answer a tool-permission
// prompt, which would otherwise stop it at every tool. agy takes no effort level.
func (Agy) Command(l Launch) []string {
	return []string{"agy", "--model", l.Model, "--mode", "auto", "--settings", l.Settings, "--prompt-interactive", l.Prompt}
}

// Env is empty: agy has no config-dir variable.
func (Agy) Env(Launch) map[string]string { return nil }

// Settings trusts only the lane's worktree (symlinks resolved, which is what agy compares its
// working directory against), so agy starts without its folder-trust prompt and never writes
// to the user's own settings.json. No hooks and no permissions.
func (Agy) Settings(s SettingsSpec) ([]byte, error) {
	wt, err := ResolvedWorktree(s.Worktree, "agy settings")
	if err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(map[string]any{"trustedWorkspaces": []string{wt}}, "", "  ")
	return append(b, '\n'), err
}

// PrivateConfig is nil: agy has no lane-private config file.
func (Agy) PrivateConfig(string) ([]byte, error) { return nil, nil }

func (Agy) ConfigDeny(string) string { return "" }
