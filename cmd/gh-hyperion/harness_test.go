package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// harnessHost is an empty user home and a checkout with one skill.
func harnessHost(t *testing.T) (home, from string) {
	t.Helper()
	home, from = t.TempDir(), t.TempDir()
	from, err := filepath.EvalSymlinks(from)
	if err != nil {
		t.Fatal(err)
	}
	writeHarnessFile(t, filepath.Join(from, ".agents", "skills", "hyp", "SKILL.md"), "---\nname: hyp\n---\n")
	t.Setenv("HOME", home)
	t.Setenv("AGENT_SKILLS_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	return home, from
}

func writeHarnessFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func harnessRun(t *testing.T, want int, args ...string) string {
	t.Helper()
	var out, errb strings.Builder
	if code := run(append([]string{"harness", "setup"}, args...), &out, &errb); code != want {
		t.Fatalf("harness setup %v: exit %d, want %d\n%s%s", args, code, want, out.String(), errb.String())
	}
	return out.String() + errb.String()
}

func there(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestHarnessSetupInstallsAndRemoves(t *testing.T) {
	home, from := harnessHost(t)
	shared := filepath.Join(home, ".agents", "skills", "hyp")
	claude := filepath.Join(home, ".claude", "skills", "hyp")
	list := filepath.Join(home, ".gemini", "config", "skills.json")

	out := harnessRun(t, 0, "claude", "--dry-run", "--from", from)
	if !strings.Contains(out, "would link "+claude) || there(shared) || there(claude) {
		t.Fatalf("dry run:\n%s", out)
	}
	for _, name := range []string{"claude", "codex", "agy", "opencode", "claude"} {
		out = harnessRun(t, 0, name, "--from", from)
		for _, want := range []string{"hooks:  ", "agents: none"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s does not say %q:\n%s", name, want, out)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(claude, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(list); err != nil || strings.Count(string(b), filepath.Dir(shared)) != 1 {
		t.Fatalf("skills list: %v\n%s", err, b)
	}

	out = harnessRun(t, 0, "claude", "--remove", "--dry-run", "--from", from)
	if !strings.Contains(out, "would remove "+claude) || !there(claude) {
		t.Fatalf("dry remove:\n%s", out)
	}
	harnessRun(t, 0, "claude", "--remove", "--from", from)
	if there(claude) || !there(shared) {
		t.Fatal("removing claude must keep the links agy still lists")
	}
	harnessRun(t, 0, "agy", "--remove", "--from", from)
	if b, _ := os.ReadFile(list); there(shared) || strings.Contains(string(b), filepath.Dir(shared)) {
		t.Fatalf("removing the last harness left something: %s", b)
	}
}

func TestHarnessSetupNeverReplaces(t *testing.T) {
	for what, make := range map[string]func(t *testing.T, path string){
		"file": func(t *testing.T, path string) { writeHarnessFile(t, path, "mine") },
		"link": func(t *testing.T, path string) {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("/elsewhere", path); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(what, func(t *testing.T) {
			home, from := harnessHost(t)
			mine := filepath.Join(home, ".claude", "skills", "hyp")
			make(t, mine)
			if out := harnessRun(t, 2, "claude", "--from", from); !strings.Contains(out, "refuse") {
				t.Errorf("no refusal:\n%s", out)
			}
			if there(filepath.Join(home, ".agents", "skills", "hyp")) {
				t.Error("a refused setup changed something")
			}
			harnessRun(t, 0, "claude", "--remove", "--from", from)
			if !there(mine) {
				t.Error("remove took what it did not make")
			}
		})
	}
}

func TestHarnessSetupKeepsTheUsersList(t *testing.T) {
	home, from := harnessHost(t)
	list := filepath.Join(home, ".gemini", "config", "skills.json")

	writeHarnessFile(t, list, `{"entries": [{"path": "~/.agents/skills"}], "other": 1234567890123456789}`)
	harnessRun(t, 0, "agy", "--from", from)
	harnessRun(t, 0, "agy", "--remove", "--from", from)
	if b, _ := os.ReadFile(list); !strings.Contains(string(b), "~/.agents/skills") {
		t.Errorf("remove took the user's own entry: %s", b)
	}

	writeHarnessFile(t, list, `{"entries": [], "other": 1234567890123456789}`)
	harnessRun(t, 0, "agy", "--from", from)
	if b, _ := os.ReadFile(list); !strings.Contains(string(b), "1234567890123456789") {
		t.Errorf("the rest of the list changed: %s", b)
	}

	writeHarnessFile(t, list, "not json")
	harnessRun(t, 2, "agy", "--from", from)
	if b, _ := os.ReadFile(list); string(b) != "not json" {
		t.Errorf("a list that cannot be read was replaced: %s", b)
	}
}

func TestHarnessSetupArguments(t *testing.T) {
	harnessHost(t)
	harnessRun(t, 2)
	if out := harnessRun(t, 2, "no-such-harness"); !strings.Contains(out, "claude") {
		t.Errorf("an unknown harness does not list the known ones:\n%s", out)
	}
	// The package directory is inside this checkout, which is found without --from.
	harnessRun(t, 0, "codex", "--dry-run")
}
