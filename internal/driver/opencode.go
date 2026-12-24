package driver

import (
	"path/filepath"
	"time"
)

func init() { RegisterSpecOnly(OpenCode{}) }

// OpenCode is the OpenCode CLI driver. It is spec-only: no output of a real run has been seen
// here, and its command and paths have not been checked against the installed CLI. Where the
// behaviour is not known it claims none.
type OpenCode struct{}

func (OpenCode) Name() string        { return "opencode" }
func (OpenCode) Binary() string      { return "opencode" }
func (OpenCode) Attribution() string { return "opencode" }

// Efforts is nil: no effort level is mapped.
func (OpenCode) Efforts() []string { return nil }

// Caps claims nothing: there is no stream parser, Stop hook, settings file or reviewer.
func (OpenCode) Caps() Caps { return Caps{Peer: "claude"} }

// IdleMarker is "": no prompt footer is known.
func (OpenCode) IdleMarker() string { return "" }

// UsagePoll is nil: no quota source is known.
func (OpenCode) UsagePoll() []string { return nil }

// DetectLimit finds nothing: no usage-limit message is known, and a guessed one could park a
// lane on ordinary output.
func (OpenCode) DetectLimit([]string, time.Time) (LimitHit, bool) { return LimitHit{}, false }

// AgentContext lists the user-level places OpenCode reads, its Claude Code fallbacks included.
func (OpenCode) AgentContext(home string) AgentContext {
	cfg := filepath.Join(home, ".config", "opencode")
	return AgentContext{
		Limit: "known limit: spec-only driver, lanes are not isolated from the user's OpenCode config",
		Files: []string{filepath.Join(cfg, "AGENTS.md"), filepath.Join(cfg, "opencode.json"),
			filepath.Join(home, ".claude", "CLAUDE.md")},
		Dirs: []string{filepath.Join(home, ".claude", "skills"), filepath.Join(home, ".agents", "skills")},
	}
}

// Command is one non-interactive turn. The model is spelled provider/model. No session id is
// passed: OpenCode makes its own.
func (OpenCode) Command(l Launch) []string {
	return []string{"opencode", "run", "--model", l.Model, l.Prompt}
}

// Env is empty: no variable is known to give a lane a private config.
func (OpenCode) Env(Launch) map[string]string { return nil }

// Settings is nil: the driver writes no settings file.
func (OpenCode) Settings(SettingsSpec) ([]byte, error) { return nil, nil }

// PrivateConfig is nil: there is no lane-private config file.
func (OpenCode) PrivateConfig(string) ([]byte, error) { return nil, nil }

func (OpenCode) ConfigDeny(string) string { return "" }
