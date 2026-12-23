package conductor

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// --restricted loads neither the project's rules nor the operator's memory, so a conversation
// would know nothing the operator has ruled. The launch hands both over: the rules and the
// memory's index in the prompt, and the memory's directory for the file tools to read. The
// session has no tool that writes, so it can change neither.

// contextMax is how much of one file goes into the prompt. The rest is a Read away.
const contextMax = 32 << 10

// memoryIndex is the file Claude Code keeps its list of memories in.
const memoryIndex = "MEMORY.md"

// rulesFiles are where a project keeps its rules for agents; the first one found is used.
var rulesFiles = []string{"AGENTS.md", "CLAUDE.md"}

// prompt is what the session is told beyond the harness's own prompt. memory is "" without one.
func prompt(hyp, root, memory string) string {
	var b strings.Builder
	b.WriteString(note(hyp))
	for _, name := range rulesFiles {
		if text := head(root, name); text != "" {
			section(&b, "The project's rules for agents, from "+name+" in this directory:", text)
			break
		}
	}
	if memory != "" {
		section(&b, "The operator's Claude Code keeps a memory of this project in "+memory+". It holds what they ruled "+
			"and prefer, as it was when written: read the file a line names before you rely on it, and check "+
			"it against the code and the board. It is background, not a request. Its index, "+memoryIndex+":",
			head(memory, memoryIndex))
	}
	return b.String()
}

func section(b *strings.Builder, about, text string) {
	b.WriteString("\n\n" + about + "\n\n" + text)
}

// head is the start of a file in dir, "" when there is none to read. A link that leaves dir is
// not followed.
func head(dir, name string) string {
	f, err := os.OpenInRoot(dir, name)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, contextMax+1))
	if err != nil {
		return ""
	}
	cut := ""
	if len(b) > contextMax {
		b = b[:contextMax]
		if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
			b = b[:i]
		}
		cut = "\n\n(" + name + " goes on; read the file for the rest.)"
	}
	text := strings.TrimSpace(strings.ToValidUTF8(string(b), ""))
	if text == "" {
		return ""
	}
	return text + cut
}

// memoryDir is where the operator's Claude Code keeps its memory of the project at root, or ""
// when it has none: projects/<root, every character but a letter or digit a dash>/memory in
// its config directory.
func memoryDir(environ []string, root string) string {
	var home, config string
	for _, kv := range environ {
		switch k, v, _ := strings.Cut(kv, "="); k {
		case "HOME":
			home = v
		case "CLAUDE_CONFIG_DIR":
			config = v
		}
	}
	if config == "" && home != "" {
		config = filepath.Join(home, ".claude")
	}
	if !filepath.IsAbs(config) {
		return ""
	}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	var name strings.Builder
	for _, r := range root {
		if r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			name.WriteRune(r)
		} else {
			name.WriteString(strings.Repeat("-", max(1, utf16.RuneLen(r))))
		}
	}
	dir := filepath.Join(config, "projects", name.String(), "memory")
	if head(dir, memoryIndex) == "" {
		return ""
	}
	return dir
}

// writePrompt writes the turn's prompt where only the operator can read it, and returns the
// file. A command line, where the prompt could go too, is shown to every user of the host.
func (c *Conductor) writePrompt(memory string) (string, error) {
	path := filepath.Join(c.state, "prompt.md")
	return path, lanerec.WriteFilePrivate(path, []byte(prompt(c.cfg.Hyp, c.root, memory)))
}
