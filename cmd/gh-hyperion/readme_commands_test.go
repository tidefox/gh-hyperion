package main

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The README may only show commands, subcommands and flags that hyp has. Commands are read
// from fenced code blocks, backtick spans and <code> elements.
func TestReadmeShowsOnlyRealCommands(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	found := readmeCommands(string(b))
	// A reader that stopped finding commands would pass every README.
	if len(found) < 40 {
		t.Fatalf("read only %d hyp commands from README.md", len(found))
	}
	isolate(t)
	for _, c := range found {
		if msg := checkCommand(c.args); msg != "" {
			t.Errorf("README.md:%d: %s", c.line, msg)
		}
	}
}

func TestReadmeCheckNamesTheLine(t *testing.T) {
	isolate(t)
	for _, tc := range []struct {
		name, readme string
		want         []string // "line: a part of the message"
	}{
		{"made-up command", "a\n`hyp frobnicate`", []string{`2: unknown command "frobnicate"`}},
		{"made-up subcommand", "```sh\nhyp board frob\n```", []string{`2: unknown board subcommand "frob"`}},
		{"made-up flag", "`hyp push --frob`", []string{"1: hyp push takes no --frob"}},
		{"flag of another subcommand", "`hyp board add --status ready`", []string{"1: hyp board add takes no --status"}},
		{"flag with a value", "`hyp status --frob=1`", []string{"1: hyp status takes no --frob"}},
		{"flag on bare hyp", "`hyp --frob`", []string{`1: unknown command "--frob"`}},
		{"brief without --me", "`hyp brief --peek`", []string{"1: hyp brief takes no --peek"}},
		{"long name", "```\n$ gh hyperion frob # no\n```", []string{`2: unknown command "frob"`}},
		{"html", "<sub><code>hyp frob</code></sub>", []string{`1: unknown command "frob"`}},
		{"span over two lines", "run `hyp push\n--frob` now", []string{"1: hyp push takes no --frob"}},
		{"after another command", "```\ncd x && hyp frob\n```", []string{`2: unknown command "frob"`}},
		{"continued line", "```\nhyp push \\\n  --frob\n```", []string{"2: hyp push takes no --frob"}},
		{"nested fence", "````md\n```\n````\n`hyp frob`", []string{`4: unknown command "frob"`}},
		{"real ones", "`hyp` `hyp --help` `hyp brief --me --peek` `hyp brief <item>`\n" +
			"`hyp board move <item> \"In progress\"` `hyp pace simulate --since 7d`\n" +
			"`hyp gh -- pr checks --frob` `ln -s gh-hyperion ~/bin/hyp` `/hyp-goal`", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, c := range readmeCommands(tc.readme) {
				if msg := checkCommand(c.args); msg != "" {
					got = append(got, fmt.Sprintf("%d: %s", c.line, msg))
				}
			}
			if !slices.EqualFunc(got, tc.want, strings.HasPrefix) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// isolate leaves a probed command nothing to write to or reach: an empty directory for the
// working directory and homes, and no git or gh on PATH.
func isolate(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("HYPERION_HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("PATH", "")
}

// checkCommand says what is wrong with the arguments of one hyp command, or "".
func checkCommand(args []string) string {
	var stderr bytes.Buffer
	if unknown(args, &stderr) {
		first, _, _ := strings.Cut(stderr.String(), "\n")
		return first
	}
	var flags []string
	for _, a := range args {
		if a == "--" {
			break
		}
		if len(a) > 1 && a[0] == '-' {
			name, _, _ := strings.Cut(a, "=")
			if !slices.Contains([]string{"-h", "-help", "--help"}, name) {
				flags = append(flags, name)
			}
		}
	}
	if len(flags) == 0 {
		return ""
	}

	// The words that pick the flag set. args[0] is a command: unknown refuses a flag there.
	path := args[:1]
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == args[0] })
	if len(args) > 1 && (i >= 0 && slices.Contains(commands[i].subs, args[1]) || args[0] == "pace" && args[1] == "simulate") {
		path = args[:2]
	}
	if args[0] == "brief" && slices.Contains(flags, "--me") {
		path = []string{"brief", "--me"}
	}
	takes := flagsOf(path)
	for _, f := range flags {
		if !slices.Contains(takes, strings.TrimLeft(f, "-")) {
			return "hyp " + strings.Join(path, " ") + " takes no " + f
		}
	}
	return ""
}

var flagLine = regexp.MustCompile(`(?m)^  -([^\s]+)`)

// flagsOf asks a command for its flags with -h, at which its flag parser stops it before it
// does anything. A command with no flag set prints no list, so it takes none.
func flagsOf(path []string) []string {
	var stdout, stderr bytes.Buffer
	runWith(append(slices.Clone(path), "-h"), strings.NewReader(""), &stdout, &stderr)
	_, list, ok := strings.Cut(stderr.String(), "Usage of ")
	if !ok {
		return nil
	}
	var names []string
	for _, m := range flagLine.FindAllStringSubmatch(list, -1) {
		names = append(names, m[1])
	}
	return names
}

type readmeCommand struct {
	line int
	args []string // what follows hyp
}

var (
	fenceLine = regexp.MustCompile("^\\s*(`{3,}|~{3,})(.*)$")
	codeSpan  = regexp.MustCompile("(?s)``(.+?)``|`([^`]+)`|<code>(.+?)</code>")
)

// readmeCommands reads every hyp command the Markdown shows as code.
func readmeCommands(md string) []readmeCommand {
	var found []readmeCommand
	var prose strings.Builder // the text with fenced blocks blanked, so lines still count
	fence, held, start := "", "", 0
	for i, l := range strings.Split(md, "\n") {
		m := fenceLine.FindStringSubmatch(l)
		switch {
		case fence == "" && m != nil:
			fence = m[1]
		case fence != "" && m != nil && strings.HasPrefix(m[1], fence) && strings.TrimSpace(m[2]) == "":
			fence, held = "", ""
		case fence != "":
			if held == "" {
				start = i + 1
			}
			if before, ok := strings.CutSuffix(l, `\`); ok {
				held += before + " "
			} else {
				found = append(found, shellCommands(start, held+l)...)
				held = ""
			}
		default:
			prose.WriteString(l)
		}
		prose.WriteByte('\n')
	}
	text := prose.String()
	for _, m := range codeSpan.FindAllStringSubmatchIndex(text, -1) {
		for g := 2; g < len(m); g += 2 {
			if m[g] >= 0 {
				line := 1 + strings.Count(text[:m[g]], "\n")
				found = append(found, shellCommands(line, strings.ReplaceAll(text[m[g]:m[g+1]], "\n", " "))...)
			}
		}
	}
	return found
}

var shellWord = regexp.MustCompile(`"[^"]*"|'[^']*'|&&|\|\||[;|]|#.*|[^\s;|&"']+|\S`)

// shellCommands splits one line of shell and returns the hyp commands in it.
func shellCommands(line int, s string) []readmeCommand {
	var found []readmeCommand
	var words []string
	end := func() {
		if len(words) > 0 && words[0] == "$" {
			words = words[1:]
		}
		switch {
		case len(words) > 0 && (words[0] == "hyp" || words[0] == "gh-hyperion"):
			found = append(found, readmeCommand{line, words[1:]})
		case len(words) > 1 && words[0] == "gh" && words[1] == "hyperion":
			found = append(found, readmeCommand{line, words[2:]})
		}
		words = nil
	}
	for _, w := range shellWord.FindAllString(s, -1) {
		switch {
		case strings.HasPrefix(w, "#"):
		case w == "&&" || w == "||" || w == ";" || w == "|":
			end()
		default:
			words = append(words, w)
		}
	}
	end()
	return found
}
