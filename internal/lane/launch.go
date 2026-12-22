package lane

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// Prompt is what a harness is first told: the brief holds the rest.
const Prompt = "Read " + Dir + "/brief.md and carry out the work it describes. Follow the rules it lists."

// credentialVars are removed from a harness's environment: a lane holds no GitHub
// credential (docs/adr/0003-agent-credentials.md, docs/adr/0004-board-credential.md).
var credentialVars = []string{
	"HYPERION_BOARD_TOKEN", "HYPERION_APP_ID", "HYPERION_APP_KEY",
	"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN",
}

// ProviderKeyVars are removed from every lane's environment too: a model provider's API key
// in the host environment would switch a harness from the owner's subscription to metered
// billing without a word. This is the one list; hyp doctor reads it.
var ProviderKeyVars = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY",
}

// LaunchDrop is every variable removed from a lane's launch environment: the GitHub
// credentials and the provider API keys.
func LaunchDrop() []string {
	return append(append([]string(nil), credentialVars...), ProviderKeyVars...)
}

// attributionName is the harness as the trailer names it: "Assisted-by: claude-code:<model>".
func attributionName(harness string) string {
	if d, err := driver.Get(harness); err == nil {
		return d.Attribution()
	}
	return ""
}

// IdleMarker returns the bottom-line idle prompt marker for harness when it runs without a
// Stop hook, or "" for a harness with a Stop hook or an unknown harness.
func IdleMarker(harness string) string {
	if d, err := driver.Get(harness); err == nil {
		return d.IdleMarker()
	}
	return ""
}

// CheckModel refuses a model the attribution trailer cannot name.
func CheckModel(model string) error {
	if strings.TrimSpace(model) == "" {
		return errors.New("no model: set HYPERION_MODEL or pass --model; the attribution trailer names the model that ran")
	}
	if strings.ContainsAny(model, " \t\r\n:") {
		return fmt.Errorf("model %q must be one word with no colon (it goes in the trailer as harness:model)", model)
	}
	return nil
}

// Efforts are the effort levels Claude Code takes with --effort, lowest first.
var Efforts = driver.Claude{}.Efforts()

// CheckEffort refuses an effort level that is not one of Efforts. "" means none and is fine.
func CheckEffort(effort string) error {
	if effort == "" || slices.Contains(Efforts, effort) {
		return nil
	}
	return fmt.Errorf("unknown effort %q (use %s)", effort, strings.Join(Efforts, ", "))
}

// WithEffort records effort on the lane and adds --effort LEVEL to a Claude Code lane's launch,
// ahead of the prompt. An agy lane has no such flag, so it refuses an effort level rather than
// ignore it. i must already hold the launch Harness made.
func WithEffort(i Info, effort string) (Info, error) {
	if effort == "" {
		return i, nil
	}
	if err := CheckEffort(effort); err != nil {
		return i, err
	}
	if d, err := driver.Get(i.Harness); err != nil || !slices.Contains(d.Efforts(), effort) {
		return i, fmt.Errorf("effort %q: only a lane whose harness takes an effort level can have one, and this one runs %s", effort, i.Harness)
	}
	n := len(i.Launch.Argv)
	if n == 0 {
		return i, errors.New("effort: the lane has no launch command to add it to")
	}
	argv := append([]string(nil), i.Launch.Argv[:n-1]...)
	argv = append(argv, "--effort", effort, i.Launch.Argv[n-1])
	i.Launch.Argv = argv
	i.Effort = effort
	return i, nil
}

// SessionEffortEnv is the variable in which Claude Code tells a session's commands the effort
// level it runs at.
const SessionEffortEnv = "CLAUDE_EFFORT"

// WithSessionEffort records the effort level of the operator's own session on a lane
// SelfHarness filled in: asked (--effort) when given, else session ($CLAUDE_EFFORT). Nothing is
// launched, so it is a fact about the lane, never a setting. A harness that takes no effort
// level refuses asked and ignores session. A session level Hyperion does not know is not the
// operator's to fix at claim time, so it records none and returns a warning.
func WithSessionEffort(i Info, asked, session string) (out Info, warning string, err error) {
	d, err := driver.Get(i.Harness)
	if err != nil {
		return i, "", err
	}
	levels := d.Efforts()
	if asked != "" {
		if err := CheckEffort(asked); err != nil {
			return i, "", err
		}
		if !slices.Contains(levels, asked) {
			return i, "", fmt.Errorf("effort %q: only a lane whose harness takes an effort level can have one, and this one runs %s", asked, i.Harness)
		}
		i.Effort = asked
		return i, "", nil
	}
	session = strings.TrimSpace(session)
	if session == "" || len(levels) == 0 {
		return i, "", nil
	}
	if !slices.Contains(levels, session) {
		return i, fmt.Sprintf("$%s: unknown effort %q (known: %s); the lane records none", SessionEffortEnv, session, strings.Join(levels, ", ")), nil
	}
	i.Effort = session
	return i, "", nil
}

// SelfHarness is Harness for a lane the operator's own session works (hyp claim --self): it
// checks the model, takes the harness the session runs as the trailer spells it (claude-code,
// agy: --harness, else $HYPERION_HARNESS) and gives the environment its commits need, but has
// nothing to launch and no credential to remove, and needs no harness binary. A harness that
// is not named, or not one the trailer can spell, is refused: guessing would put the wrong
// harness in every commit's trailer. The lane's Launch.Argv stays empty, so rex/lane.lua
// refuses to open or reopen it.
func SelfHarness(model, harness string, i Info) (Info, error) {
	if err := CheckModel(model); err != nil {
		return i, err
	}
	var names []string
	for _, name := range driver.Names() {
		d, _ := driver.Get(name)
		attr := d.Attribution()
		names = append(names, attr)
		if attr == strings.TrimSpace(harness) {
			i.Harness, i.Model, i.Mode = name, model, lanerec.ModeOperator
			i.Launch = Launch{Env: map[string]string{"HYPERION_HARNESS": attr, "HYPERION_MODEL": model}}
			return i, nil
		}
	}
	sort.Strings(names)
	if strings.TrimSpace(harness) == "" {
		return i, fmt.Errorf("no harness: set HYPERION_HARNESS or pass --harness (one of %s); the attribution trailer names the harness that ran", strings.Join(names, ", "))
	}
	return i, fmt.Errorf("harness %q is not one the attribution trailer spells (one of %s)", harness, strings.Join(names, ", "))
}

// Harness picks the first harness in order that lookPath finds, and fills in how to start it
// in the lane: the arguments, the environment to set and the variables to remove. The model
// is required: the trailer names it, so it must be the one that runs. i must already hold
// Session and Settings.
func Harness(order []string, model string, i Info, hyp string, lookPath func(string) (string, error)) (Info, error) {
	if err := CheckModel(model); err != nil {
		return i, err
	}
	var missing []string
	for _, h := range order {
		d, err := driver.Get(h)
		if err != nil {
			return i, err
		}
		bin := d.Binary()
		if _, err := lookPath(bin); err != nil {
			missing = append(missing, bin)
			continue
		}
		i.Harness, i.Model = h, model
		i.Launch = Launch{
			Env:  map[string]string{"HYPERION_HARNESS": d.Attribution(), "HYPERION_MODEL": model},
			Drop: LaunchDrop(),
		}
		// The driver builds the launch line and the harness's own variables (a lane-private
		// config directory); the token is not set here (WithClaudeToken).
		l := driver.Launch{Model: model, Session: i.Session, Settings: i.Settings, ConfigDir: i.ConfigDir, Prompt: Prompt}
		for k, v := range d.Env(l) {
			i.Launch.Env[k] = v
		}
		i.Launch.Argv = d.Command(l)
		return i, nil
	}
	return i, fmt.Errorf("no harness from harness.order is installed (looked for %s)", strings.Join(missing, ", "))
}

// WantsSettings reports whether any harness in order takes a per-lane settings file.
func WantsSettings(order []string) bool {
	for _, h := range order {
		if d, err := driver.Get(h); err == nil && d.Caps().Settings {
			return true
		}
	}
	return false
}

// AgySettings is the per-session settings file the lane's agy session loads with --settings:
// it trusts only this lane's worktree (with symlinks resolved, which is what agy compares its
// working directory against), so agy starts without its folder-trust prompt and never adds the
// worktree to the user's own settings.json.
func AgySettings(worktree string) ([]byte, error) {
	return driver.Agy{}.Settings(driver.SettingsSpec{Worktree: worktree})
}

// ClaudeSettings is the settings file the lane's Claude Code session loads with --settings:
// the three lane hooks, the harness's own attribution switched off (the commit-msg hook
// stamps the trailer instead, so it is not doubled), a status line that records the quota
// and the lane's deny rules (claudeDeny). hyp is the path of this binary;
// stopSeconds is how long the harness lets the Stop hook run, which must be longer than the
// verify command's own limit, so that hyp, not the harness, ends a slow verify and records it.
//
// Each hook is given its project and item, which pick the lane's record in the state
// directory: the file lives outside every worktree, so what a hook is told cannot be changed
// from inside one.
//
// denyMore are rules added to the deny list: for a lane with a private config directory, that
// directory's .credentials.json (ClaudeConfigDeny).
func ClaudeSettings(hyp string, stopSeconds int, project, item string, denyMore ...string) ([]byte, error) {
	return driver.Claude{}.Settings(driver.SettingsSpec{
		Hyp: hyp, StopSeconds: stopSeconds, Project: project, Item: item,
		BriefPath: Dir + "/" + FileBrief, DenyMore: denyMore,
	})
}

// compactHook is the command of the SessionStart hook with matcher compact: it prints the
// lane's brief. CLAUDE_PROJECT_DIR is the directory the session started in, the lane's
// worktree, so the hook still finds the brief after the session has changed directory.
const compactHook = `cat "${CLAUDE_PROJECT_DIR:-.}/` + Dir + `/` + FileBrief + `"`

// ClaudeDeny returns a copy of the deny rules a Claude Code lane's settings carry.
func ClaudeDeny() []string { return driver.ClaudeDeny() }

// ClaudeConfigDeny is the deny rule that keeps a lane off the .credentials.json in its own
// private config directory (docs/adr/0021-lane-private-claude-config.md).
func ClaudeConfigDeny(configDir string) string { return driver.Claude{}.ConfigDeny(configDir) }

// CredentialVars lists the environment variables that hold a GitHub credential, which
// nothing that runs a model may inherit.
func CredentialVars() []string { return append([]string(nil), credentialVars...) }
