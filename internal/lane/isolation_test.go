package lane

import (
	"encoding/json"
	"slices"
	"testing"
)

// A Claude lane's settings deny the acts that are Hyperion's (pushing, opening or merging a
// pull request, the App's write commands) and reading the files that hold a credential.
func TestClaudeSettingsDenyRules(t *testing.T) {
	b, err := ClaudeSettings("/opt/hyp", 1800, "acme-widgets", "PVTI_x")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Permissions struct {
			Deny  []string `json:"deny"`
			Allow []string `json:"allow"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Permissions.Allow) != 0 {
		t.Errorf("lane settings allow %v; they must only deny", s.Permissions.Allow)
	}
	for _, want := range []string{
		"Bash(git push:*)",
		"Bash(gh pr create:*)",
		"Bash(gh pr merge:*)",
		"Bash(hyp push:*)",
		"Bash(hyp automerge:*)",
		"Bash(gh hyperion push:*)",
		"Bash(gh-hyperion push:*)",
		"Read(~/.config/hyperion/**)",
		"Read(~/.config/gh/**)",
		"Read(~/.claude/.credentials.json)",
		"Read(~/.git-credentials)",
		"Read(~/.ssh/**)",
	} {
		if !slices.Contains(s.Permissions.Deny, want) {
			t.Errorf("deny list lacks %q: %v", want, s.Permissions.Deny)
		}
	}
	if !slices.Equal(s.Permissions.Deny, ClaudeDeny()) {
		t.Errorf("settings deny %v, ClaudeDeny() %v", s.Permissions.Deny, ClaudeDeny())
	}
}

// Every deny rule is one of the forms Claude Code reads: Tool(specifier), with a Bash prefix
// rule ending in ":*" and a Read rule rooted at the home directory.
func TestClaudeDenyRuleForm(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range ClaudeDeny() {
		if seen[r] {
			t.Errorf("duplicate rule %q", r)
		}
		seen[r] = true
		switch {
		case len(r) > len("Bash()") && r[:5] == "Bash(" && r[len(r)-3:] == ":*)":
		case len(r) > len("Read(~/)") && r[:7] == "Read(~/" && r[len(r)-1] == ')':
		default:
			t.Errorf("rule %q is not Bash(<prefix>:*) or Read(~/<path>)", r)
		}
	}
}

// ClaudeDeny hands out a copy, so a caller cannot change what later lanes are given.
func TestClaudeDenyIsACopy(t *testing.T) {
	d := ClaudeDeny()
	d[0] = "changed"
	if ClaudeDeny()[0] == "changed" {
		t.Error("ClaudeDeny returned the shared slice")
	}
}

// agy has no deny settings Hyperion can rely on: its lane settings stay trust-only, and the
// limit is documented (docs/adapter.md, "What a lane inherits").
func TestAgySettingsCarryNoPermissions(t *testing.T) {
	b, err := AgySettings(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	if _, ok := s["permissions"]; ok || len(s) != 1 {
		t.Errorf("agy settings = %s, want trustedWorkspaces alone", b)
	}
}
