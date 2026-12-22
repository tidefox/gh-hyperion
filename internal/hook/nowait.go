package hook

import (
	"encoding/json"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// NoWaitMessage is what the agent is told when it tries to wait. The foreman does the
// waiting, so the only right move is to stop.
const NoWaitMessage = "end your turn; the foreman will wake you"

// blockedTools are tools that wait or schedule from inside the session.
var blockedTools = map[string]bool{"ScheduleWakeup": true, "Monitor": true}

// shortSleep is the longest `sleep` outside a loop that is let through, in seconds: a pause
// to let a process start is not waiting on CI.
const shortSleep = 30

// NoWait decides whether a tool call is the agent waiting. It returns why, or "" to allow
// the call. toolInput is the tool's own JSON; only Bash's command is read.
func NoWait(tool string, toolInput json.RawMessage) string {
	if blockedTools[tool] || strings.HasPrefix(tool, "Cron") {
		return "the " + tool + " tool schedules or waits inside the session"
	}
	if tool != "Bash" {
		return ""
	}
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(toolInput, &in) != nil {
		return ""
	}
	return blockedCommand(in.Command, 0)
}

// DenyJSON is the PreToolUse answer that refuses the call and tells the agent why. reason
// is for the log; the agent is told NoWaitMessage.
func DenyJSON(reason string) []byte { return RefuseJSON(NoWaitMessage + " (" + reason + ")") }

// RefuseJSON is the PreToolUse answer that refuses the call and tells the agent message.
func RefuseJSON(message string) []byte {
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":            "PreToolUse",
		"permissionDecision":       "deny",
		"permissionDecisionReason": message,
	}})
	return append(b, '\n')
}

var loopWords = map[string]bool{"while": true, "until": true, "for": true}

// wrappers run the command that follows them; they are looked through.
var wrappers = map[string]bool{"sudo": true, "time": true, "nohup": true, "exec": true, "command": true, "env": true,
	"nice": true, "stdbuf": true, "setsid": true, "builtin": true, "do": true, "then": true, "else": true, "!": true}

var envAssign = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// blockedCommand looks at each simple command of a shell line: waiting on CI (`gh run
// watch`, anything `gh ... --watch`), `watch`, a long `sleep`, and a sleep inside a loop. A
// nested `sh -c '...'` is looked into. Text that only mentions these (an echo, a commit
// message, a grep) is not a command and passes.
func blockedCommand(line string, depth int) string {
	if depth > 3 {
		return ""
	}
	segs := lex(line)
	inLoop, sleeps := false, ""
	for _, seg := range segs {
		seg = skipWrappers(seg)
		if len(seg) == 0 {
			continue
		}
		name := path.Base(seg[0])
		args := seg[1:]
		if loopWords[name] {
			inLoop = true
		}
		switch name {
		case "sleep":
			if why := longSleep(args); why != "" {
				return why
			}
			sleeps = "a sleep loop"
		case "watch":
			return "`watch` re-runs a command until it is stopped"
		case "gh":
			if why := ghWait(args); why != "" {
				return why
			}
		case "sh", "bash", "zsh", "dash", "ksh":
			for i, a := range args {
				if a == "-c" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.HasSuffix(a, "c")) {
					if i+1 < len(args) {
						if why := blockedCommand(args[i+1], depth+1); why != "" {
							return why
						}
					}
					break
				}
			}
		case "eval":
			if why := blockedCommand(strings.Join(args, " "), depth+1); why != "" {
				return why
			}
		}
	}
	if inLoop && sleeps != "" {
		return sleeps
	}
	return ""
}

// skipWrappers drops leading VAR=value words and wrapper commands, and the duration after
// `timeout`.
func skipWrappers(seg []string) []string {
	for len(seg) > 0 {
		w := seg[0]
		switch {
		case envAssign.MatchString(w):
			seg = seg[1:]
		case wrappers[path.Base(w)]:
			seg = seg[1:]
			switch path.Base(w) {
			case "do", "then", "else", "!":
			default: // its own options: sudo -n, env -i
				for len(seg) > 0 && strings.HasPrefix(seg[0], "-") {
					seg = seg[1:]
				}
			}
		case path.Base(w) == "timeout":
			seg = seg[1:]
			for len(seg) > 0 && strings.HasPrefix(seg[0], "-") {
				seg = seg[1:]
			}
			if len(seg) > 0 {
				seg = seg[1:] // the duration
			}
		default:
			return seg
		}
	}
	return seg
}

// longSleep says why a `sleep` is waiting: a duration of shortSleep seconds or more, or one
// that cannot be read ("$n", "infinity").
func longSleep(args []string) string {
	total := 0.0
	n := 0
	for _, a := range args {
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			continue
		}
		n++
		mult := 1.0
		num := a
		if a != "" {
			switch a[len(a)-1] {
			case 's':
				num = a[:len(a)-1]
			case 'm':
				mult, num = 60, a[:len(a)-1]
			case 'h':
				mult, num = 3600, a[:len(a)-1]
			case 'd':
				mult, num = 86400, a[:len(a)-1]
			}
		}
		v, err := strconv.ParseFloat(num, 64)
		if err != nil {
			return "`sleep " + a + "` waits for a time that cannot be checked"
		}
		total += v * mult
	}
	if n == 0 {
		return ""
	}
	if total >= shortSleep {
		return "`sleep` for " + strconv.FormatFloat(total, 'f', -1, 64) + " seconds is waiting"
	}
	return ""
}

// ghWait recognises the gh commands that block until CI is done.
func ghWait(args []string) string {
	for i, a := range args {
		if a == "--watch" || strings.HasPrefix(a, "--watch=") {
			return "`gh --watch` waits on CI"
		}
		if a == "watch" && i > 0 && (args[i-1] == "run" || args[i-1] == "workflow") {
			return "`gh run watch` waits on CI"
		}
	}
	return ""
}

// lex splits a shell line into simple commands, each a list of words with quotes removed.
// It knows quoting, comments, the operators that end a command (; & | ( ) { } and newline,
// plus $( and a backtick), and heredocs, whose bodies are text and not commands. It is not
// a shell, and errs toward reading more commands, never fewer.
func lex(s string) [][]string {
	var (
		segs    [][]string
		cur     []string
		word    strings.Builder
		hasWord bool
		heredoc []string // delimiters waiting for the next newline
		dashes  []bool
	)
	endWord := func() {
		if hasWord {
			cur = append(cur, word.String())
			word.Reset()
			hasWord = false
		}
	}
	endSeg := func() {
		endWord()
		if len(cur) > 0 {
			segs = append(segs, cur)
			cur = nil
		}
	}
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == '\\' && i+1 < len(r):
			i++
			if r[i] != '\n' {
				word.WriteRune(r[i])
				hasWord = true
			}
		case c == '\'':
			hasWord = true
			for i++; i < len(r) && r[i] != '\''; i++ {
				word.WriteRune(r[i])
			}
		case c == '"':
			hasWord = true
			for i++; i < len(r) && r[i] != '"'; i++ {
				if r[i] == '\\' && i+1 < len(r) && strings.ContainsRune("\"\\$`", r[i+1]) {
					i++
				}
				word.WriteRune(r[i])
			}
		case c == '#' && !hasWord:
			for i < len(r) && r[i] != '\n' {
				i++
			}
			i--
		case c == '\n':
			endSeg()
			pos := i + 1 // the body of each pending heredoc runs to its delimiter line
			for len(heredoc) > 0 {
				for pos < len(r) {
					j := pos
					for j < len(r) && r[j] != '\n' {
						j++
					}
					line := string(r[pos:j])
					if dashes[0] {
						line = strings.TrimLeft(line, "\t")
					}
					pos = j + 1
					if line == heredoc[0] {
						break
					}
				}
				heredoc, dashes = heredoc[1:], dashes[1:]
			}
			i = pos - 1
		case c == '<' && i+1 < len(r) && r[i+1] == '<' && !(i+2 < len(r) && r[i+2] == '<'):
			endWord()
			i += 2
			dash := i < len(r) && r[i] == '-'
			if dash {
				i++
			}
			for i < len(r) && (r[i] == ' ' || r[i] == '\t') {
				i++
			}
			var d strings.Builder
			for ; i < len(r) && !strings.ContainsRune(" \t\n;&|()<>", r[i]); i++ {
				if r[i] != '\'' && r[i] != '"' && r[i] != '\\' {
					d.WriteRune(r[i])
				}
			}
			i--
			heredoc, dashes = append(heredoc, d.String()), append(dashes, dash)
		case c == ' ' || c == '\t' || c == '\r':
			endWord()
		case strings.ContainsRune(";&|(){}`", c):
			endSeg()
		case c == '$' && i+1 < len(r) && r[i+1] == '(':
			endSeg()
			i++
		default:
			word.WriteRune(c)
			hasWord = true
		}
	}
	endSeg()
	return segs
}
