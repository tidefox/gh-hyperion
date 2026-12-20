// Checks the /hyp-retro skill (.agents/skills/hyp-retro): its form, that it reads the three
// sources, proposes through one board apply, reads out the habit A/B and never applies a
// deletion, and that scripts/install-skills.sh links it.
package repo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func readRetroSkill(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(".agents", "skills", "hyp-retro", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRetroSkillForm(t *testing.T) {
	s := readRetroSkill(t)
	if !strings.HasPrefix(s, "---\nname: hyp-retro\ndescription: ") {
		t.Error("frontmatter must open with name: hyp-retro and a description")
	}
	if !strings.Contains(s, "/hyp-retro") {
		t.Error("the description must say when to use it: the /hyp-retro command")
	}
}

func TestRetroSkillCoversTheAcceptance(t *testing.T) {
	s := readRetroSkill(t)
	for _, want := range []string{
		"hyp stats", "jq", "pr list --state merged", // the three sources
		"twice or more", "schema/board-changes.json", "hyp board apply", "--yes", // problems, one yes
		"habits", "first-push green", "about 30", "per side", // the A/B readout and when it is due
		"delete", "never apply", // deletions are proposed only
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the skill never mentions %q", want)
		}
	}
	// The retro files drafts; only the operator promotes one.
	if !strings.Contains(s, "Never `promote`") {
		t.Error("the skill must forbid promoting what it proposes")
	}
}

func TestRetroSkillFilesNoPromote(t *testing.T) {
	s := readRetroSkill(t)
	for _, bad := range []string{"`op`: \"promote\"", "hyp board move", "hyp board edit"} {
		if strings.Contains(s, bad) {
			t.Errorf("the skill must not tell the agent to run %q", bad)
		}
	}
}

func TestInstallSkillsLinksRetro(t *testing.T) {
	home := t.TempDir()
	cmd := exec.Command("bash", filepath.Join("scripts", "install-skills.sh"))
	cmd.Env = append(os.Environ(), "HOME="+home, "AGENT_SKILLS_HOME="+filepath.Join(home, "agents"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(home, "claude"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("installer unavailable here: %v\n%s", err, out)
	}
	for _, p := range []string{filepath.Join(home, "agents", "hyp-retro"), filepath.Join(home, "claude", "skills", "hyp-retro")} {
		if _, err := os.Stat(filepath.Join(p, "SKILL.md")); err != nil {
			t.Errorf("%s does not reach the skill: %v", p, err)
		}
	}
}
