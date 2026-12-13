package lane

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Prompt is what a harness is first told: the brief holds the rest.
const Prompt = "Read " + Dir + "/brief.md and carry out the work it describes. Follow the rules it lists."

// credentialVars are removed from a harness's environment: a lane holds no GitHub
// credential (docs/adr/0003-agent-credentials.md, docs/adr/0004-board-credential.md).
var credentialVars = []string{
	"HYPERION_BOARD_TOKEN", "HYPERION_APP_ID", "HYPERION_APP_KEY",
	"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN",
}

// attributionName is the harness as the trailer names it: "Assisted-by: claude-code:<model>".
var attributionName = map[string]string{"claude": "claude-code", "agy": "agy"}

// Harness picks the first harness in order that lookPath finds, and fills in how to start it
// in the lane: the arguments, the environment to set and the variables to remove. The model
// is required: the trailer names it, so it must be the one that runs. i must already hold
// Session and, for claude, Settings.
func Harness(order []string, model string, i Info, hyp string, lookPath func(string) (string, error)) (Info, error) {
	if strings.TrimSpace(model) == "" {
		return i, errors.New("no model: set HYPERION_MODEL or pass --model; the attribution trailer names the model that ran")
	}
	if strings.ContainsAny(model, " \t\r\n:") {
		return i, fmt.Errorf("model %q must be one word with no colon (it goes in the trailer as harness:model)", model)
	}
	var missing []string
	for _, h := range order {
		bin, ok := map[string]string{"claude": "claude", "agy": "agy"}[h]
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
			Drop: append([]string(nil), credentialVars...),
		}
		switch h {
		case "claude":
			i.Launch.Argv = []string{"claude", "--session-id", i.Session, "--model", model, "--settings", i.Settings, Prompt}
		case "agy":
			// No hook settings: agy's hook contract is not known here, so its heartbeat falls
			// back to the screen (docs/plan.md, "Harnesses"). Auto mode: a lane has nobody to
			// answer a tool-permission prompt, which would otherwise stop it at every tool.
			i.Settings = ""
			i.Launch.Argv = []string{"agy", "--model", model, "--mode", "auto", "--prompt-interactive", Prompt}
		}
		return i, nil
	}
	return i, fmt.Errorf("no harness from harness.order is installed (looked for %s)", strings.Join(missing, ", "))
}

// WantsSettings reports whether the first harness the order names takes hook settings. The
// settings file is written for any claude harness; a lane that ends up on agy ignores it.
func WantsSettings(order []string) bool {
	for _, h := range order {
		if h == "claude" {
			return true
		}
	}
	return false
}

// ClaudeSettings is the settings file the lane's Claude Code session loads with --settings:
// the three lane hooks, and the harness's own attribution switched off (the commit-msg hook
// stamps the trailer instead, so it is not doubled). hyp is the path of this binary;
// stopSeconds is how long the harness lets the Stop hook run, which must be longer than the
// verify command's own limit, so that hyp, not the harness, ends a slow verify and records it.
//
// Each hook is given its project and item, which pick the lane's record in the state
// directory: the file lives outside every worktree, so what a hook is told cannot be changed
// from inside one.
func ClaudeSettings(hyp string, stopSeconds int, project, item string) ([]byte, error) {
	cmd := func(sub string) map[string]any {
		return map[string]any{"type": "command", "command": shq(hyp) + " hook " + sub + " --project " + shq(project) + " --item " + shq(item)}
	}
	stop := cmd("verify")
	stop["timeout"] = stopSeconds
	hook := func(matcher string, h ...map[string]any) []any {
		g := map[string]any{"hooks": h}
		if matcher != "" {
			g["matcher"] = matcher
		}
		return []any{g}
	}
	settings := map[string]any{
		"attribution": map[string]any{"commit": "", "pr": "", "sessionUrl": false},
		"hooks": map[string]any{
			"PreToolUse":   hook("*", cmd("no-wait")),
			"PostToolUse":  hook("*", cmd("heartbeat")),
			"Notification": hook("", cmd("heartbeat")),
			"Stop":         hook("", stop),
		},
	}
	b, err := json.MarshalIndent(settings, "", "  ")
	return append(b, '\n'), err
}

// CredentialVars lists the environment variables that hold a GitHub credential, which
// nothing that runs a model may inherit.
func CredentialVars() []string { return append([]string(nil), credentialVars...) }
