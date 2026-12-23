package view

import (
	"regexp"
	"slices"
	"strings"
)

var (
	hereDoc     = regexp.MustCompile(`<<-?\s*['"]?(\w+)['"]?`)
	quotedText  = regexp.MustCompile(`'[^']*'|"(\\.|[^"\\])*"`)
	quietOutput = regexp.MustCompile(`[0-9&]?>\s*/dev/null|[0-9]?>&[0-9]`)
	shellBreak  = regexp.MustCompile(`&&|\|\||[;|&\n(){}]`)
	// commandLead is what may stand before a command's name.
	commandLead = regexp.MustCompile(`^((env|time|-u\s+\S+|timeout\s+\S+|[A-Za-z_][A-Za-z0-9_]*=\S*)\s+)+`)

	readCommand = regexp.MustCompile(`^(cat|head|tail|less|grep|egrep|rg|ls|tree|wc|sort|uniq|cut|jq|stat|file|pwd|diff|sed -n|` +
		`git (-C \S+ )?(log|diff|show|status|grep|blame))(\s|$)`)
	testCommand = regexp.MustCompile(`^(go (test|vet|build)|gofmt -[ld]|golangci-lint|staticcheck|shellcheck|` +
		`cargo (test|check|clippy|build)|pytest|python3? -m (pytest|unittest)|ruff|mypy|` +
		`(npm|pnpm|yarn|bun)( run)? (test|lint|build|check|typecheck)|tsc|eslint|vitest|jest|` +
		`(make|just) (test|lint|build|check|verify))(\s|$)`)
	commitCommand = regexp.MustCompile(`^git (-[cC] \S+ )*commit(\s|$)`)
)

// workOf is what a tool call was for. verify says that it runs the project's verify command.
// A command line is a test when any part of it is one, and reading only when every part is.
func workOf(tool, command string, verify bool) string {
	switch tool {
	case "Read", "NotebookRead", "LS", "Grep", "Glob", "WebFetch", "WebSearch", "ToolSearch":
		return WorkRead
	case "Edit", "MultiEdit", "Write", "NotebookEdit":
		return WorkEdit
	case "Bash":
	default:
		return WorkRun
	}
	parts := commandParts(command)
	other := func(p string) bool { return strings.Contains(p, ">") || !readCommand.MatchString(p) }
	switch {
	case verify || slices.ContainsFunc(parts, testCommand.MatchString):
		return WorkTest
	case len(parts) == 0 || slices.ContainsFunc(parts, other):
		return WorkRun
	}
	return WorkRead
}

// TestCommand says whether a command line runs a test, a build or a lint.
func TestCommand(command string) bool {
	return slices.ContainsFunc(commandParts(command), testCommand.MatchString)
}

// runsCommit says whether a command line runs git commit.
func runsCommit(command string) bool {
	return strings.Contains(command, "commit") && slices.ContainsFunc(commandParts(command), commitCommand.MatchString)
}

// commandParts are the simple commands of a command line, without a cd.
func commandParts(command string) []string {
	var parts []string
	for _, s := range commandSteps(command) {
		if !strings.HasPrefix(s.run, "cd ") {
			parts = append(parts, s.run)
		}
	}
	return parts
}

// commandStep is a simple command and the operators between it and the next one.
type commandStep struct{ run, then string }

// commandSteps are the simple commands of a command line, without quoted text, here-documents,
// quiet redirections, or what stands before a command's name. It is for naming what a call did,
// not for running: a part it gets wrong matches nothing.
func commandSteps(command string) []commandStep {
	var lines []string
	end := ""
	for _, l := range strings.Split(command, "\n") {
		if end != "" {
			if strings.TrimSpace(l) == end {
				end = ""
			}
			continue
		}
		if m := hereDoc.FindStringSubmatch(l); m != nil {
			end = m[1]
			l = strings.Replace(l, m[0], "", 1)
		}
		lines = append(lines, l)
	}
	line := quotedText.ReplaceAllStringFunc(strings.Join(lines, "\n"), func(q string) string {
		if q[0] == '"' && strings.Contains(q, "$?") {
			return "_$?" // it says how the command before it ended
		}
		return "_"
	})
	line = quietOutput.ReplaceAllString(line, "")
	line = strings.NewReplacer("&>", ">", "|&", "|").Replace(line)
	var steps []commandStep
	for from := 0; from <= len(line); {
		run, op, next := line[from:], "", len(line)+1
		if at := shellBreak.FindStringIndex(run); at != nil {
			run, op, next = run[:at[0]], run[at[0]:at[1]], from+at[1]
		}
		from = next
		run = strings.TrimSpace(commandLead.ReplaceAllString(strings.TrimSpace(run)+" ", ""))
		if run != "" {
			steps = append(steps, commandStep{run: run})
		}
		if n := len(steps); n > 0 {
			steps[n-1].then += op
		}
	}
	return steps
}
