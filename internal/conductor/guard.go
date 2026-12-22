package conductor

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Claude Code runs a built-in set of read-only shell commands (cat, ls, find, git log, ...)
// with no rule at all, and a rule matches only the start of a command, so allow rules alone
// cannot limit a shell to named hyp reads. The guard is the PreToolUse hook the launch
// settings name (`hyp hook conductor-guard`): it refuses every Bash call that is not exactly
// one of the commands below, and every tool that is not listed.

// fileTools are the tools that only read. The launch settings' deny rules keep them off the
// credential files, and --restricted keeps them inside the project.
var fileTools = []string{"Read", "Grep", "Glob"}

// reads are the hyp commands the conversation may run, each by the words it starts with and
// the flags it may add. None writes: `brief --me` moves the "since" mark without --peek,
// `status --snapshot` writes the board snapshot and `board apply --yes` writes the board.
var reads = []struct {
	words []string
	flags map[string]*regexp.Regexp // a nil pattern is a flag with no value
	file  bool                      // takes one change-set file, inside the project
}{
	{words: []string{"status"}, flags: map[string]*regexp.Regexp{"--json": nil, "--no-checks": nil}},
	{words: []string{"next"}, flags: map[string]*regexp.Regexp{"--json": nil}},
	{words: []string{"brief", "--me", "--peek"}, flags: map[string]*regexp.Regexp{"--json": nil, "--markdown": nil}},
	{words: []string{"board", "list"}, flags: map[string]*regexp.Regexp{"--json": nil, "--status": regexp.MustCompile(`^(Inbox|Ready|Done)$`)}},
	{words: []string{"board", "apply"}, flags: map[string]*regexp.Regexp{"--json": nil}, file: true},
	{words: []string{"stats"}, flags: map[string]*regexp.Regexp{
		"--json": nil, "--since": regexp.MustCompile(`^[0-9][0-9TZ:+-]*[dwhZ0-9]$`), "--by": regexp.MustCompile(`^(size,model|model,size)$`)}},
	{words: []string{"adapter", "check"}, flags: map[string]*regexp.Regexp{"--json": nil}},
}

// plain is the only text a command may hold: no quote, escape, variable, glob, brace,
// redirect, separator, comment or newline, so the words here are the words the shell runs.
var plain = regexp.MustCompile(`^[A-Za-z0-9._/:=,+ -]+$`)

// word is a path that can stand in a permission rule and in a command as it is.
var word = regexp.MustCompile(`^/[A-Za-z0-9._/+-]+$`)

// Guard says why a tool call is refused, or "" when it may run. hyp is the absolute path of
// the hyp binary, the only program the conversation may name.
func Guard(hyp, tool string, input json.RawMessage) string {
	if slices.Contains(fileTools, tool) {
		return ""
	}
	if tool != "Bash" {
		return "this conversation can only read and propose: " + tool + " is not one of its tools"
	}
	var in struct {
		Command    string `json:"command"`
		Background bool   `json:"run_in_background"`
	}
	if err := json.Unmarshal(input, &in); err != nil || in.Command == "" {
		return "this conversation refuses a shell call it cannot read"
	}
	refused := fmt.Sprintf("this conversation can only read and propose: the shell runs only %s with %s. No other command, "+
		"pipe, redirect or quoting. To change the board, propose a change set.", hyp, readNames())
	if in.Background || !plain.MatchString(in.Command) {
		return refused
	}
	args := strings.Fields(in.Command)
	if len(args) == 0 || args[0] != hyp || !allowedArgs(args[1:]) {
		return refused
	}
	return ""
}

func allowedArgs(args []string) bool {
	for _, r := range reads {
		if len(args) < len(r.words) || !slices.Equal(args[:len(r.words)], r.words) {
			continue
		}
		files := 0
		for rest := args[len(r.words):]; len(rest) > 0; rest = rest[1:] {
			if value, ok := r.flags[rest[0]]; ok {
				if value == nil {
					continue
				}
				if len(rest) < 2 || !value.MatchString(rest[1]) {
					return false
				}
				rest = rest[1:]
				continue
			}
			if !r.file || !inside(rest[0]) {
				return false
			}
			files++
		}
		return !r.file || files == 1
	}
	return false
}

// inside says p is a relative path that stays in the project.
func inside(p string) bool {
	c := path.Clean(p)
	return !strings.HasPrefix(p, "-") && !strings.HasPrefix(p, "=") && !path.IsAbs(p) && c != ".." && !strings.HasPrefix(c, "../")
}

func readNames() string {
	var names []string
	for _, r := range reads {
		names = append(names, "`"+strings.Join(r.words, " ")+"`")
	}
	return strings.Join(names, ", ")
}
