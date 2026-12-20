package lane

import (
	"encoding/json"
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
var attributionName = map[string]string{"claude": "claude-code", "agy": "agy"}

// idleMarker is the bottom-line footer a harness with no Stop hook prints when a turn has
// ended and it is waiting at its input prompt. Harnesses with a Stop hook (claude) have none:
// their hook tells the foreman when a turn ends.
var idleMarker = map[string]string{
	"agy": "? for shortcuts",
}

// IdleMarker returns the bottom-line idle prompt marker for harness when it runs without a
// Stop hook, or "" for a harness with a Stop hook or an unknown harness.
func IdleMarker(harness string) string { return idleMarker[harness] }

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
	if i.Harness != "claude" {
		return i, fmt.Errorf("effort %q: only a claude lane takes an effort level, and this one runs %s", effort, i.Harness)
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
	for name, attr := range attributionName {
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
		bin, ok := harnessBinary(h)
		if !ok {
			return i, fmt.Errorf("unknown harness %q", h)
		}
		if _, err := lookPath(bin); err != nil {
			missing = append(missing, bin)
			continue
		}
		i.Harness, i.Model = h, model
		i.Launch = Launch{
			Env:  map[string]string{"HYPERION_HARNESS": attributionName[h], "HYPERION_MODEL": model},
			Drop: LaunchDrop(),
		}
		switch h {
		case "claude":
			// The driver builds the launch line and the lane-private config variable; the
			// token is not set here (WithClaudeToken).
			d, err := driver.Get(h)
			if err != nil {
				return i, err
			}
			l := driver.Launch{Model: model, Session: i.Session, Settings: i.Settings, ConfigDir: i.ConfigDir, Prompt: Prompt}
			for k, v := range d.Env(l) {
				i.Launch.Env[k] = v
			}
			i.Launch.Argv = d.Command(l)
		case "agy":
			// Per-session settings trust only this lane's worktree so agy starts without its
			// folder-trust prompt and never writes to the user's own settings.json. No hook
			// settings: agy's hook contract is not known here, so its heartbeat falls back to
			// the screen (docs/plan.md, "Harnesses"). Auto mode: a lane has nobody to answer a
			// tool-permission prompt, which would otherwise stop it at every tool.
			i.Launch.Argv = []string{"agy", "--model", model, "--mode", "auto", "--settings", i.Settings, "--prompt-interactive", Prompt}
		}
		return i, nil
	}
	return i, fmt.Errorf("no harness from harness.order is installed (looked for %s)", strings.Join(missing, ", "))
}

// harnessBinary is the executable of harness h: a registered driver's, else agy's own.
func harnessBinary(h string) (string, bool) {
	if d, err := driver.Get(h); err == nil {
		return d.Binary(), true
	}
	if h == "agy" {
		return "agy", true
	}
	return "", false
}

// WantsSettings reports whether any harness in order takes a per-lane settings file. Both
// claude (hooks and attribution) and agy (per-session trustedWorkspaces) use one.
func WantsSettings(order []string) bool {
	for _, h := range order {
		if h == "claude" || h == "agy" {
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
	wt, err := resolvedWorktree(worktree, "agy settings")
	if err != nil {
		return nil, err
	}
	settings := map[string]any{
		"trustedWorkspaces": []string{wt},
	}
	b, err := json.MarshalIndent(settings, "", "  ")
	return append(b, '\n'), err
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
