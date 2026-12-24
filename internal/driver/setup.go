package driver

import "path/filepath"

// SetupHost is what a driver reads to say where its harness's user-level files are.
type SetupHost struct {
	Home   string              // the user's home
	Getenv func(string) string // the environment
}

// SharedSkills is the user folder of the Agent Skills format. Every harness is set up through
// it: one link per skill into a Hyperion checkout, which the harness reads or points at.
func (h SetupHost) SharedSkills() string {
	if d := h.Getenv("AGENT_SKILLS_HOME"); d != "" {
		return d
	}
	return filepath.Join(h.Home, ".agents", "skills")
}

// Setup is what `hyp harness setup` installs for a harness beyond the shared skills, and what
// it says about the rest. A harness with neither SkillsDir nor SkillsList reads the shared
// folder itself.
type Setup struct {
	SkillsDir  string // the harness's own skills folder, which gets a link per shared skill
	SkillsList string // a JSON file whose "entries" list gains the shared folder
	Hooks      string // the harness's hooks, or that there are none to set up
	Agents     string // the same for agent definitions
}

const (
	noHooks  = "none: Hyperion has no hooks for this harness"
	noAgents = "none: Hyperion has no agent definitions for this harness"
)

// Setup links into Claude Code's skills folder. Its hooks belong to the plugin, which only
// Claude Code installs.
func (Claude) Setup(h SetupHost) Setup {
	dir := h.Getenv(ClaudeConfigEnv)
	if dir == "" {
		dir = filepath.Join(h.Home, ".claude")
	}
	return Setup{
		SkillsDir: filepath.Join(dir, "skills"),
		Hooks: "not installed by this command: they come with the Claude Code plugin " +
			"(/plugin marketplace add tidefox/gh-hyperion, then /plugin install hyperion@gh-hyperion)",
		Agents: noAgents,
	}
}

// Setup adds nothing: Codex reads the shared folder.
func (Codex) Setup(SetupHost) Setup { return Setup{Hooks: noHooks, Agents: noAgents} }

// Setup lists the shared folder in Antigravity's skills.json.
func (Agy) Setup(h SetupHost) Setup {
	return Setup{
		SkillsList: filepath.Join(h.Home, ".gemini", "config", "skills.json"),
		Hooks:      noHooks, Agents: noAgents,
	}
}

// Setup adds nothing: OpenCode reads the shared folder.
func (OpenCode) Setup(SetupHost) Setup { return Setup{Hooks: noHooks, Agents: noAgents} }
