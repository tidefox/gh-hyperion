package driver

import (
	"path/filepath"
	"time"
)

func init() { RegisterSpecOnly(Codex{}) }

// Codex is the Codex CLI driver. It is spec-only: no output of a real run has been seen here,
// and its command and paths have not been checked against the installed CLI. Where the
// behaviour is not known it claims none.
type Codex struct{}

func (Codex) Name() string        { return "codex" }
func (Codex) Binary() string      { return "codex" }
func (Codex) Attribution() string { return "codex" }

// Efforts is nil: no effort level is mapped.
func (Codex) Efforts() []string { return nil }

// Caps claims nothing: there is no stream parser, Stop hook, settings file or reviewer.
func (Codex) Caps() Caps { return Caps{Peer: "claude"} }

// IdleMarker is "": no prompt footer is known.
func (Codex) IdleMarker() string { return "" }

// UsagePoll is nil: no quota source is known.
func (Codex) UsagePoll() []string { return nil }

// DetectLimit finds nothing: there is no recorded usage-limit message, and a guessed one could
// park a lane on ordinary output.
func (Codex) DetectLimit([]string, time.Time) (LimitHit, bool) { return LimitHit{}, false }

// AgentContext lists the user-level places Codex reads, at their default location: a
// CODEX_HOME set on the host is not followed.
func (Codex) AgentContext(home string) AgentContext {
	cfg := filepath.Join(home, ".codex")
	return AgentContext{
		Limit: "known limit: spec-only driver, lanes are not isolated from the user's Codex config",
		Files: []string{filepath.Join(cfg, "AGENTS.md"), filepath.Join(cfg, "AGENTS.override.md"),
			filepath.Join(cfg, "config.toml")},
		Dirs: []string{filepath.Join(cfg, "skills"), filepath.Join(home, ".agents", "skills")},
	}
}

// Command is one non-interactive turn. No session id is passed: Codex makes its own.
func (Codex) Command(l Launch) []string {
	return []string{"codex", "exec", "--model", l.Model, l.Prompt}
}

// Env is empty: a lane gets no private config.
func (Codex) Env(Launch) map[string]string { return nil }

// Settings is nil: the driver writes no settings file.
func (Codex) Settings(SettingsSpec) ([]byte, error) { return nil, nil }

// PrivateConfig is nil: there is no lane-private config file.
func (Codex) PrivateConfig(string) ([]byte, error) { return nil, nil }

func (Codex) ConfigDeny(string) string { return "" }
