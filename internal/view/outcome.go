package view

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// What a command line's answer says of the test, the verify or the commit in it. The exit code is
// the whole line's: a pipe or a later command hides how the one before it ended, and then only
// its own words count. Where those say nothing either, nothing is said.

// Result is how a test, a build, a lint or the full verify ended.
type Result int

const (
	Unknown Result = iota // the answer does not say
	Passed
	Failed
)

var (
	formatCommand = regexp.MustCompile(`^gofmt -[ld](\s|$)`)
	// silentCommand is a tool that prints nothing when all is well.
	silentCommand = regexp.MustCompile(`^(go (vet|build)|gofmt|tsc|staticcheck|shellcheck|eslint)(\s|$)`)
	goCommand     = regexp.MustCompile(`^(go|gofmt) `)
	echoCommand   = regexp.MustCompile(`^(echo|printf)(\s|$)`)
	plainCommand  = regexp.MustCompile(`^(cd|echo|printf|tail|tee|cat|head)(\s|$)`) // it lists no files
	keepsEnd      = regexp.MustCompile(`^(tail|tee|cat)(\s|$)`)
	keepsStart    = regexp.MustCompile(`^head(\s|$)`)
	searchCommand = regexp.MustCompile(`^(grep|egrep|rg)(\s|$)`)

	testFailure = regexp.MustCompile(`^(FAIL(\s|$)|--- FAIL:|vet: )`)
	// These may be a passing test's own words, so they count only where the exit code is hidden.
	goFailure    = regexp.MustCompile(`^\S+\.go:\d+:\d+: `)
	otherFailure = regexp.MustCompile(`^error(\[\w+\])?:|: error:|\berror TS\d+|\bFAILED\b|^npm (ERR!|error)|\*\*\* .*Error \d+|` +
		`(^|[^\d.,])[1-9]\d* (failed|failures?|errors?|issues?|problems?)\b`)
	testPass = regexp.MustCompile(`^ok(\s|$)|\b[1-9]\d* passed\b|^test result: ok\b|^0 issues\b|^All checks passed|^Success: no issues`)
	testWord = regexp.MustCompile(`^(ok(\s|$)|\?\s|PASS$|=== |--- )`) // go test's lines beside its failures

	unformatted = regexp.MustCompile(`^(\S+\.go|diff \S.*\.go)$`) // gofmt -l and -d
	exitEcho    = regexp.MustCompile(`(?i)^(?:\D*(?:exit|rc|status|code)\D*)?(\d+)$`)
	commitLine  = regexp.MustCompile(`^\[[^\]]+ [0-9a-f]{7,64}\] (.+)$`)

	colourCode = regexp.MustCompile("\x1b\\[[0-9;]*m")
	tooLarge   = regexp.MustCompile(`^Output too large \(([^)]+)\)\.`)
)

// NamesFailure says whether a line is go test's or go vet's of something that failed.
func NamesFailure(line string) bool { return testFailure.MatchString(strings.TrimSpace(line)) }

// CommitSubject is the subject in the line git prints of a commit it made, "" for another line.
func CommitSubject(line string) string {
	if g := commitLine.FindStringSubmatch(strings.TrimSpace(line)); g != nil {
		return g[1]
	}
	return ""
}

// Tested is how the tests, builds and lints of the command ended, by its answer and whether the
// whole line failed.
func (c Command) Tested(answer string, failed bool) Result {
	return resultOf(c.line, testCommand.MatchString, answer, failed)
}

// Verified is Tested for the project's verify command, whatever that runs.
func (c Command) Verified(verify, answer string, failed bool) Result {
	if strings.TrimSpace(verify) == "" {
		return Unknown
	}
	const name = "full-verify"
	line := strings.ReplaceAll(c.line, strings.TrimSpace(verify), name)
	return resultOf(line, func(run string) bool { return run == name || strings.HasPrefix(run, name+" ") }, answer, failed)
}

// Committed says whether the command made a commit: git said so, or the line's exit code is the
// commit's too.
func (c Command) Committed(answer string, failed bool) bool {
	if !c.Commits || WentOn(answer) {
		return false
	}
	if slices.ContainsFunc(strings.Split(answer, "\n"), func(l string) bool { return CommitSubject(l) != "" }) {
		return true
	}
	steps := commandSteps(c.line)
	for i, s := range steps {
		if !failed && commitCommand.MatchString(s.run) && exitTells(steps, i) {
			return true
		}
	}
	return false
}

func resultOf(line string, isTest func(string) bool, answer string, failed bool) Result {
	if WentOn(answer) {
		return Unknown
	}
	var lines []string
	for _, l := range strings.Split(colourCode.ReplaceAllString(answer, ""), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	some := func(re *regexp.Regexp) bool { return slices.ContainsFunc(lines, re.MatchString) }
	if some(testFailure) {
		return Failed
	}
	steps := commandSteps(line)
	var hidden []int
	formats, alone, goOnly := false, true, true
	for i, s := range steps {
		if !isTest(s.run) {
			alone = alone && plainCommand.MatchString(s.run)
			continue
		}
		// gofmt ends well whatever it finds; with -w it has mended it.
		formats = formats || formatCommand.MatchString(s.run) && !strings.Contains(s.run, " -w")
		goOnly = goOnly && goCommand.MatchString(s.run)
		if !exitTells(steps, i) {
			hidden = append(hidden, i)
		}
	}
	if failed {
		// A search that found nothing ends as failed, and says no more than that.
		if n := len(steps); len(hidden) > 0 && searchCommand.MatchString(steps[n-1].run) && len(lines) == 1 && lines[0] == "Exit code 1" {
			return Unknown
		}
		return Failed
	}
	if formats && some(unformatted) {
		if alone {
			return Failed
		}
		return Unknown // the names may be another command's
	}
	if len(hidden) == 0 {
		return Passed
	}
	if some(goFailure) || !goOnly && some(otherFailure) {
		return Failed
	}
	out := Passed
	for _, i := range hidden {
		switch exit, ok := echoedExit(steps, i, lines); {
		case ok && exit != 0:
			return Failed
		case !ok && !saysPassed(steps, i, lines, strings.Contains(line, "/dev/null")):
			out = Unknown
		}
	}
	return out
}

// exitTells says whether the line's exit code, when it is a good one, is step i's too: nothing
// comes after it but what runs only when it ended well, and it did run.
func exitTells(steps []commandStep, i int) bool {
	for j, s := range steps {
		then := strings.Trim(strings.NewReplacer("(", "", ")", "", "{", "", "}", "").Replace(s.then), " ")
		switch {
		case j < i:
			if strings.Contains(then, "||") || strings.HasSuffix(s.run, "$") && strings.Contains(s.then, "(") {
				return false
			}
		case j == len(steps)-1:
			return strings.Trim(then, ";\n") == ""
		case strings.TrimRight(then, "\n") != "&&":
			return false
		}
	}
	return false
}

// echoedExit is the exit code of step i that the next command printed.
func echoedExit(steps []commandStep, i int, lines []string) (int, bool) {
	if i+1 >= len(steps) || strings.Trim(steps[i].then, ";\n") != "" ||
		!echoCommand.MatchString(steps[i+1].run) || !strings.Contains(steps[i+1].run, "$?") {
		return 0, false
	}
	for _, l := range slices.Backward(lines) {
		if g := exitEcho.FindStringSubmatch(l); g != nil {
			n, err := strconv.Atoi(g[1])
			return n, err == nil
		}
	}
	return 0, false
}

// saysPassed says whether the answer, which names no failure, shows that step i passed: a failure
// would have reached it, and the tool's word for a pass is there.
func saysPassed(steps []commandStep, i int, lines []string, muted bool) bool {
	silent := silentCommand.MatchString(steps[i].run)
	if strings.Contains(steps[i].run, ">") || len(lines) > 0 && strings.HasPrefix(lines[len(lines)-1], tooLargeWords) {
		return false
	}
	for j := i; steps[j].then == "|" && j+1 < len(steps); j++ {
		if to := steps[j+1].run; !keepsEnd.MatchString(to) && !(silent && keepsStart.MatchString(to)) {
			return false
		}
	}
	if silent {
		return !muted && !slices.ContainsFunc(lines, func(l string) bool { return !testWord.MatchString(l) })
	}
	return slices.ContainsFunc(lines, testPass.MatchString)
}

// tooLargeWords begin the line Answer puts at the end of an answer the harness cut.
const tooLargeWords = "output too large, "

// harnessWords is what the harness puts around a tool's answer, which is not of the tool.
var harnessWords = strings.NewReplacer("(Bash completed with no output)", "", "<tool_use_error>", "", "</tool_use_error>", "")

// Answer is a tool's answer without the harness's words. Of an answer too large for the model
// the harness gives the start alone, which then ends in a line that says so.
func Answer(text string) string {
	if body, ok := strings.CutPrefix(strings.TrimSpace(text), "<persisted-output>"); ok {
		body = strings.TrimSpace(strings.TrimSuffix(body, "</persisted-output>"))
		if g := tooLarge.FindStringSubmatch(body); g != nil {
			_, start, _ := strings.Cut(body, "\n")
			start = strings.TrimSpace(start)
			if first, rest, ok := strings.Cut(start, "\n"); ok && strings.HasPrefix(first, "Preview (") {
				start = rest
			}
			return strings.TrimSuffix(start, "\n...") + "\n" + tooLargeWords + g[1]
		}
	}
	return harnessWords.Replace(text)
}

// WentOn says whether a command's answer ends in that it went to the background.
func WentOn(answer string) bool {
	answer = strings.TrimSpace(answer)
	answer = answer[strings.LastIndexByte(answer, '\n')+1:]
	return strings.HasPrefix(answer, "Command running in background") ||
		strings.HasPrefix(answer, "Command did not complete within") && strings.Contains(answer, "moved to the background")
}
