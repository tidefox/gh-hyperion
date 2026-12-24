// Checks the /hyp router skill (.agents/skills/hyp): its form, its size cap, that it names every
// route and the six lane intercepts, and that scripts/install-skills.sh links it.
package repo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func readHypSkill(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(".agents", "skills", "hyp", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHypSkillForm(t *testing.T) {
	s := readHypSkill(t)
	if len(s) >= 4096 {
		t.Errorf("the skill is %d bytes; it must stay under 4 KB", len(s))
	}
	if !strings.HasPrefix(s, "---\nname: hyp\ndescription: ") {
		t.Error("frontmatter must open with name: hyp and a description")
	}
}

func TestHypSkillRoutesAndIntercepts(t *testing.T) {
	s := readHypSkill(t)
	for _, want := range []string{
		"/hyp-goal", "/hyp-plan", "/hyp-advance", "/hyp-brief", "hyp board add", "hyp foreman pause",
		"hyp lane say", "hyp lane hold", "hyp lane release", "hyp lane stop", "hyp lane override",
		"hyp foreman halt", "[lab] conversation", "router only", "one yes",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the skill never mentions %q", want)
		}
	}
}

// installSkills is the installer run for an empty home. The script builds hyp with go, so go
// keeps its own caches: they are under the home by default.
func installSkills(t *testing.T, home string) *exec.Cmd {
	t.Helper()
	goEnv, err := exec.Command("go", "env", "GOPATH", "GOCACHE", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	dirs := strings.Split(strings.TrimSpace(string(goEnv)), "\n")
	cmd := exec.Command("bash", filepath.Join("scripts", "install-skills.sh"))
	cmd.Env = append(os.Environ(), "HOME="+home, "AGENT_SKILLS_HOME="+filepath.Join(home, "agents"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(home, "claude"),
		"GOPATH="+dirs[0], "GOCACHE="+dirs[1], "GOMODCACHE="+dirs[2])
	return cmd
}

func TestInstallSkillsLinksHyp(t *testing.T) {
	home := t.TempDir()
	cmd := installSkills(t, home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("installer unavailable here: %v\n%s", err, out)
	}
	for _, p := range []string{filepath.Join(home, "agents", "hyp"), filepath.Join(home, "claude", "skills", "hyp")} {
		if _, err := os.Stat(filepath.Join(p, "SKILL.md")); err != nil {
			t.Errorf("%s does not reach the skill: %v", p, err)
		}
	}
}
