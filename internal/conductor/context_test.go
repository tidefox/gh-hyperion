//go:build unix

package conductor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// memory gives the fixture's operator a memory of the project under config, and returns its
// directory.
func (f *fixture) memory(config, index string) string {
	f.t.Helper()
	name := strings.NewReplacer("/", "-", "_", "-", ".", "-").Replace(f.root)
	dir := filepath.Join(config, "projects", name, "memory")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	f.write(filepath.Join(dir, "MEMORY.md"), index, 0o600)
	return dir
}

// given is the prompt file the last turn named, and the directories it added.
func (f *fixture) given() (text string, dirs []string) {
	f.t.Helper()
	args := f.args()
	for i, a := range args {
		switch a {
		case "--append-system-prompt-file":
			b, err := os.ReadFile(args[i+1])
			if err != nil {
				f.t.Fatal(err)
			}
			text = string(b)
		case "--add-dir":
			dirs = append(dirs, args[i+1])
		}
	}
	return text, dirs
}

func TestConversationIsGivenRulesAndMemory(t *testing.T) {
	f := newFixture(t)
	f.write(filepath.Join(f.root, "AGENTS.md"), "Widgets are never blue.\n", 0o644)
	f.write(filepath.Join(f.root, "CLAUDE.md"), "@AGENTS.md\n", 0o644)
	dir := f.memory(filepath.Join(filepath.Dir(f.root), ".claude"), "- [Sizes](sizes.md): small first\n")
	c := f.open()
	res := f.run(c, Turn{Message: "hello"})

	text, dirs := f.given()
	for _, want := range []string{note(f.hyp), "Widgets are never blue.", "small first", dir} {
		if !strings.Contains(text, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	if strings.Contains(text, "@AGENTS.md") {
		t.Error("CLAUDE.md was added beside AGENTS.md")
	}
	if !slices.Equal(dirs, []string{dir}) {
		t.Errorf("added directories = %q, want the memory %q alone", dirs, dir)
	}
	if all := strings.Join(f.args(), " "); strings.Contains(all, "small first") || strings.Contains(all, "never blue") {
		t.Error("the text is on the command line, which every user of the host can see")
	}
	info, err := os.Stat(filepath.Join(c.state, "prompt.md"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("prompt.md: %v, %v; want mode 0600", info, err)
	}

	// A resumed turn can still open a memory.
	f.run(c, Turn{Message: "and?", Session: res.Session})
	if _, dirs = f.given(); !slices.Equal(dirs, []string{dir}) {
		t.Errorf("resumed: added directories = %q, want %q", dirs, dir)
	}
}

func TestConversationWithoutRulesOrMemory(t *testing.T) {
	f := newFixture(t)
	f.run(f.open(), Turn{Message: "hello"})
	if text, dirs := f.given(); text != note(f.hyp) || dirs != nil {
		t.Errorf("prompt = %q, added directories = %q; want the note alone", text, dirs)
	}
}

func TestClaudeFileServesWithoutAgentsFile(t *testing.T) {
	f := newFixture(t)
	f.write(filepath.Join(f.root, "CLAUDE.md"), "Widgets have two sides.\n", 0o644)
	f.run(f.open(), Turn{Message: "hello"})
	if text, _ := f.given(); !strings.Contains(text, "Widgets have two sides.") {
		t.Error("the prompt lacks CLAUDE.md")
	}
}

func TestMemoryFollowsClaudeConfigDir(t *testing.T) {
	f := newFixture(t)
	config := filepath.Join(filepath.Dir(f.root), "claude-config")
	f.memory(filepath.Join(filepath.Dir(f.root), ".claude"), "- the wrong one\n")
	dir := f.memory(config, "- the right one\n")
	f.cfg.Environ = append(f.cfg.Environ, "CLAUDE_CONFIG_DIR="+config)
	f.run(f.open(), Turn{Message: "hello"})
	if text, dirs := f.given(); !strings.Contains(text, "the right one") || !slices.Equal(dirs, []string{dir}) {
		t.Errorf("added directories = %q, want %q and its index", dirs, dir)
	}
}

// The risk: a repository's AGENTS.md that is a link hands the model a file outside the project.
func TestRulesLinkOutOfTheProjectIsNotFollowed(t *testing.T) {
	f := newFixture(t)
	outside := f.write(filepath.Join(filepath.Dir(f.root), "private"), "a private note", 0o600)
	if err := os.Symlink(outside, filepath.Join(f.root, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	f.run(f.open(), Turn{Message: "hello"})
	if text, _ := f.given(); strings.Contains(text, "a private note") {
		t.Error("the prompt holds a file from outside the project")
	}
}

func TestLongRulesAreCutAtALineAndSaySo(t *testing.T) {
	f := newFixture(t)
	f.write(filepath.Join(f.root, "AGENTS.md"), strings.Repeat("a rule of widgets\n", contextMax/10)+"the last rule\n", 0o644)
	text := head(f.root, "AGENTS.md")
	if len(text) > contextMax+100 || strings.Contains(text, "the last rule") {
		t.Errorf("%d bytes, want at most about %d", len(text), contextMax)
	}
	if !strings.HasSuffix(text, "a rule of widgets\n\n(AGENTS.md goes on; read the file for the rest.)") {
		t.Errorf("ends with %q", text[len(text)-80:])
	}
}

func TestMemoryDirNamesTheProjectAsClaudeCodeDoes(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, ".claude", "projects", "-srv-acme-corp-my-widgets--", "memory")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := memoryDir([]string{"HOME=" + base}, "/srv/acme.corp/my_widgets-é"); got != "" {
		t.Errorf("without an index: %q, want none", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "MEMORY.md"), []byte("- one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := memoryDir([]string{"HOME=" + base}, "/srv/acme.corp/my_widgets-é"); got != dir {
		t.Errorf("got %q, want %q", got, dir)
	}
	if got := memoryDir(nil, "/srv/acme"); got != "" {
		t.Errorf("without a home: %q, want none", got)
	}
}
