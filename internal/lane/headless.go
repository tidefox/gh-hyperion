package lane

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/sandbox"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

// A headless lane runs each turn as `claude -p`. A detached runner (`hyp lane headless`)
// starts claude, keeps its stream in the state directory and ends when claude does. The
// lane's hooks tell the foreman what the turn does. docs/lane-contract.md, "Headless turns",
// has what was recorded about `claude -p`.

// KindPermissionDenied is a tool call a headless turn was refused: no one can approve a prompt
// under -p, so the entry says which rule the lane is missing, or that a deny rule held.
const KindPermissionDenied = "permission_denied"

// KindLeftoverEnded is processes of an earlier turn, claude or what it started, that still ran
// and were ended before the next turn began.
const KindLeftoverEnded = "leftover_ended"

// KindTurn is the start of a headless turn: the session claude is given, whether it is
// resumed, and what asked for the turn.
const KindTurn = usage.KindHeadlessTurn

const (
	maxDenials     = 10               // journaled per turn: a looping model must not fill the journal
	maxCommand     = 500              // bytes of a denied command kept
	stderrTail     = 4000             // bytes of claude's standard error kept for a failure
	progressEvery  = 10 * time.Second // how often the output changes while claude says nothing
	afterExitDelay = 5 * time.Second  // how long a process claude left may hold its output open
)

// HeadlessParkedPrefix opens the line the runner prints once it has journaled a usage-limit
// park. The foreman reads no limit banner above it: that limit is already in the journal, and
// its clock time read again after the reset would name the next day.
const HeadlessParkedPrefix = "hyperion: parked at a usage limit"

// Headless turns a Claude Code lane's launch into the runner's: `hyp lane headless`, which
// builds claude's own command from the record at every turn, so a later --model or --effort
// needs no rewrite of the launch.
func Headless(i Info, hyp string) Info {
	i.Runner = lanerec.RunnerHeadless
	i.Launch.Argv = []string{hyp, "lane", "headless", "-C", i.Root, i.Item}
	return i
}

// headlessAllow is what a lane must run whatever the project is: committing, the rebase the
// foreman asks for after a conflict (hyp rebase's message), and handing itself back.
var headlessAllow = []string{
	"Bash(git add:*)", "Bash(git commit:*)", "Bash(git rm:*)", "Bash(git mv:*)",
	"Bash(git rebase:*)", "Bash(GIT_EDITOR=true git rebase:*)",
	"Bash(hyp lane report:*)", "Bash(gh hyperion lane report:*)", "Bash(gh-hyperion lane report:*)",
}

// HeadlessAllow is the permissions.allow list of a headless lane: under -p nothing can approve
// a prompt, so a command with no rule is refused. commands are the adapter's verify and
// pre_pr, expanded. Claude Code wants a rule for each part of a compound command, so each gets
// one. A part of one word ("sh") is allowed as written only: as a prefix it would allow the
// program with any arguments. The deny rules still win over every rule here.
func HeadlessAllow(commands ...string) []string {
	allow := slices.Clone(headlessAllow)
	add := func(rule string) {
		if !slices.Contains(allow, rule) {
			allow = append(allow, rule)
		}
	}
	for _, c := range commands {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		add("Bash(" + c + ")")
		for _, p := range shellParts(c) {
			add("Bash(" + p + ")")
			if len(strings.Fields(p)) > 1 {
				add("Bash(" + p + ":*)")
			}
		}
	}
	return allow
}

// AllowPrefixes adds to allow the rules of the adapter's commands.lane_allow: each prefix as
// written and with more arguments. The adapter's check is what keeps a prefix from being one
// word or shell syntax. The deny rules win over these too.
func AllowPrefixes(allow, prefixes []string) []string {
	for _, p := range prefixes {
		p = strings.TrimSpace(p)
		for _, rule := range []string{"Bash(" + p + ")", "Bash(" + p + ":*)"} {
			if !slices.Contains(allow, rule) {
				allow = append(allow, rule)
			}
		}
	}
	return allow
}

// shellParts splits a command line at &&, ||, ;, | and & outside quotes and brackets, and
// looks inside a ( ) or { } group. It is for writing allow rules, not for running: a part it
// gets wrong matches nothing.
func shellParts(s string) []string {
	var (
		parts []string
		quote byte
		depth int
		start int
	)
	cut := func(end int) {
		p := strings.TrimSpace(s[start:end])
		switch {
		case p == "":
		case len(p) > 1 && (p[0] == '(' && p[len(p)-1] == ')' || p[0] == '{' && p[len(p)-1] == '}'):
			parts = append(parts, shellParts(p[1:len(p)-1])...)
		default:
			parts = append(parts, p)
		}
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && quote != '\'':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '(' || c == '{':
			depth++
		case c == ')' || c == '}':
			depth--
		case depth > 0:
		case c == ';' || c == '|' || c == '&':
			// 2>&1, &>file and >|file are redirections, not separators.
			if i > 0 && (s[i-1] == '>' || s[i-1] == '<') || c == '&' && i+1 < len(s) && s[i+1] == '>' {
				continue
			}
			cut(i)
			for i+1 < len(s) && (s[i+1] == '|' || s[i+1] == '&' || s[i+1] == ';') {
				i++
			}
			start = i + 1
		}
	}
	cut(len(s))
	return parts
}

// HeadlessSettings is settings, the lane's own settings file, with permissions.allow set to
// allow. Everything else, the deny rules and the hooks, is kept.
func HeadlessSettings(settings []byte, allow []string) ([]byte, error) {
	var s map[string]any
	if err := json.Unmarshal(settings, &s); err != nil {
		return nil, fmt.Errorf("lane settings: %w", err)
	}
	perms, ok := s["permissions"].(map[string]any)
	if !ok {
		return nil, errors.New("lane settings: no permissions table, so no deny rules; claim the lane again")
	}
	perms["allow"] = allow
	b, err := json.MarshalIndent(s, "", "  ")
	return append(b, '\n'), err
}

// Turn is one turn of a headless lane.
type Turn struct {
	Rec     Info                   // the lane's record, from the state directory
	Prompt  string                 // what the turn is told; Prompt when empty
	Limit   time.Duration          // the adapter's deadlines.lane_turn_minutes
	Token   func() (string, error) // the owner's Claude Code token (ADR 0021)
	Allow   []string               // HeadlessAllow and AllowPrefixes, from the adapter as it is now
	Journal *journal.Journal
	Out     io.Writer // where the turn's progress is shown, nil for nowhere
	Binary  string    // claude, unless a test says otherwise
	Environ []string  // the runner's own environment
	Pool    string    // the quota pool of the stream's readings and a limit's park; the harness's name when empty
	// Serve, when not nil, is what the runner does for the lane over a socket, for a turn
	// whose hooks cannot write the state directory (ADR 0038). Nil leaves the hooks to work
	// by themselves.
	Serve *hook.Handlers
	// Sandbox, when not nil, is what claude and all it starts run in (ADR 0038). Nil runs it
	// as the user, with the environment the runner has.
	Sandbox *Box
	// Resources is what claude and all it starts may use, the host overlay's (ADR 0042). A
	// turn that reaches one is stopped and fails with it as the reason.
	Resources sandbox.Limits
}

// TurnResult is how a turn ended, as the journal has it.
type TurnResult struct {
	Passed      bool
	Reason      string // why it did not pass
	Interrupted bool   // the runner was told to stop: no verdict on the lane
}

// RunTurn runs one turn and returns when claude has ended. The verdict is the journal's: the
// Stop hook's verify entry or a failure entry written during the turn. The stream's result
// event is never read for it, since it says success for a lane that ended as failed. A turn
// that ends with no verdict is journaled as a failure with what is known of why, and the
// foreman, which finds no turn running, wakes the lane within its budget. A turn that did not
// pass and hit a usage limit is journaled as a park instead, which spends no wake.
//
// An error means the turn could not be run or judged at all.
func RunTurn(ctx context.Context, t Turn) (TurnResult, error) {
	rec := t.Rec
	if t.Out == nil {
		t.Out = io.Discard
	}
	out := &syncWriter{w: t.Out}
	if t.Limit <= 0 {
		return TurnResult{}, errors.New("headless turn: no time limit")
	}
	lockPath, err := t.Journal.File(rec.Project, rec.Item, ".turn")
	if err != nil {
		return TurnResult{}, err
	}
	release, err := turnLock(lockPath)
	if err != nil {
		return TurnResult{}, fmt.Errorf("a headless turn of %s is already running: %w", rec.Item, err)
	}
	defer release()
	// The lock file names what runs the turn, for StopTurn. What an earlier turn left stays named
	// until it has ended.
	left := readTurnProcs(lockPath)
	procs := left
	procs.Runner = procOf(os.Getpid())
	if err := writeTurnProcs(lockPath, procs); err != nil {
		return TurnResult{}, err
	}

	fail := func(reason, output string) (TurnResult, error) {
		fmt.Fprintln(out, "hyperion:", reason)
		fields := map[string]any{"reason": reason}
		if output != "" {
			fields["output"] = output
		}
		_, err := t.Journal.Append(rec.Project, rec.Item, KindFailure, fields)
		return TurnResult{Reason: reason}, err
	}
	// A runner that was killed frees the lock and can leave its claude running, and claude can
	// leave what it started: two turns' processes must not share the worktree.
	if found, err := endLeftover(left); err != nil {
		return fail("the turn did not start: "+err.Error(), "")
	} else if len(found) > 0 {
		fmt.Fprintf(out, "hyperion: ended %d processes left by an earlier turn (pids %v)\n", len(found), found)
		if _, err := t.Journal.Append(rec.Project, rec.Item, KindLeftoverEnded, map[string]any{"pid": found[0], "pids": found}); err != nil {
			return TurnResult{}, err
		}
	}
	// A lane with no private config directory or no token would run on the user's own login, or
	// none ("Not logged in"): start nothing.
	if rec.ConfigDir == "" {
		return fail("the lane has no private Claude Code config directory; claim it again", "")
	}
	token, err := t.Token()
	if err == nil && token == "" {
		err = errors.New("the token is empty")
	}
	if err != nil {
		return fail("claude is not logged in: "+err.Error(), "")
	}
	if err := os.MkdirAll(rec.ConfigDir, 0o700); err != nil {
		return TurnResult{}, err
	}
	// The allow rules are written at every turn, from the adapter as it is now, which is also
	// what the brief tells the lane to run.
	settings, err := os.ReadFile(rec.Settings)
	if err != nil {
		return fail("the lane's settings cannot be read: "+err.Error(), "")
	}
	if settings, err = HeadlessSettings(settings, t.Allow); err != nil {
		return fail(err.Error(), "")
	}
	if err := lanerec.WriteFilePrivate(rec.Settings, settings); err != nil {
		return TurnResult{}, err
	}

	before, err := t.Journal.Read(rec.Project, rec.Item)
	if err != nil {
		return TurnResult{}, err
	}
	streamPath, err := t.Journal.File(rec.Project, rec.Item, StreamExt)
	if err != nil {
		return TurnResult{}, err
	}
	f, err := os.OpenFile(streamPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return TurnResult{}, err
	}
	defer f.Close()

	d, err := driver.Get(rec.Harness)
	if err != nil {
		return TurnResult{}, err
	}
	parser, ok := d.(driver.StreamParser)
	if !ok || !d.Caps().Headless {
		return TurnResult{}, fmt.Errorf("harness %s has no headless mode", rec.Harness)
	}
	pool := t.Pool
	if pool == "" {
		pool = rec.Harness
	}
	s := &turnStream{
		record: func(windows map[string]usage.Window) error { return usage.Write(t.Journal.Root, pool, windows) },
		file:   f, out: out, parser: parser, token: []byte(token),
		calls: map[string]json.RawMessage{}, denied: map[string]bool{},
		detect: d.DetectLimit, now: t.Journal.Now,
		journal: func(fields map[string]any) {
			if _, err := t.Journal.Append(rec.Project, rec.Item, KindPermissionDenied, fields); err != nil {
				fmt.Fprintln(out, "hyperion:", err)
			}
		},
	}
	binary := t.Binary
	if binary == "" {
		binary = d.Binary()
	}
	turnCtx, cancel := context.WithTimeout(ctx, t.Limit)
	defer cancel()
	resume := hasTranscript(rec)
	turn := map[string]any{"session": rec.Session, "resume": resume, "wake": turnWake(before)}
	if _, err := t.Journal.Append(rec.Project, rec.Item, KindTurn, turn); err != nil {
		return TurnResult{}, err
	}
	// The stream file holds every turn's lines: this one says where a turn begins. It is shaped
	// like claude's own, of a type its parser skips.
	marker, err := json.Marshal(map[string]any{"type": "hyperion", "subtype": "turn", "session_id": rec.Session, "resume": resume, "wake": turn["wake"]})
	if err != nil {
		return TurnResult{}, err
	}
	if _, err := f.Write(append(marker, '\n')); err != nil {
		return TurnResult{}, fmt.Errorf("the stream file %s: %w", streamPath, err)
	}
	env := headlessEnv(t.Environ, rec, token)
	stopServing := func() {}
	socket := ""
	if t.Serve != nil {
		h := *t.Serve
		verify := h.Verify
		// A turn that has ended as failed stays so: the lane cannot ask for more tries.
		h.Verify = func(ctx context.Context, session string) hook.Answer {
			entries, err := t.Journal.Read(rec.Project, rec.Item)
			if err == nil {
				if res, judged := verdict(entries[min(len(before), len(entries)):]); judged && !res.Passed {
					return hook.Answer{Notice: "hyperion: this turn has ended as failed: " + res.Reason}
				}
			}
			return verify(ctx, session)
		}
		path, stop, err := hook.Serve(turnCtx, h)
		if err != nil {
			return fail("the turn did not start: the runner's socket cannot be served: "+err.Error(), "")
		}
		stopServing = stop
		defer stop()
		env = append(env, hook.SocketEnv+"="+path)
		socket = path
	}
	var cmd *exec.Cmd
	if t.Sandbox == nil {
		cmd = exec.CommandContext(turnCtx, binary, headlessArgs(rec, t.Prompt, resume)...)
		cmd.Dir = rec.Worktree
		cmd.Env = env
	} else {
		var cleanup func()
		cmd, cleanup, err = t.Sandbox.command(turnCtx, rec, settings, binary, socket, token, t.Prompt, resume)
		if err != nil {
			return fail("the turn did not start: "+err.Error(), "")
		}
		defer cleanup()
	}
	errTail := &lastWrites{max: stderrTail}
	// The output may be a file (hyp lane start), which must never hold the token.
	errOut := &redactor{w: out, token: []byte(token)}
	cmd.Stdout, cmd.Stderr = s, io.MultiWriter(errTail, errOut)
	cmd.WaitDelay = afterExitDelay
	ownTree(cmd)
	// The mark is on record before claude runs, so a runner that dies at any moment after leaves
	// nothing the next turn cannot find.
	procs.Harness, procs.Mark = turnProc{}, newTurnMark()
	if err := writeTurnProcs(lockPath, procs); err != nil {
		return TurnResult{}, err
	}
	cmd.Env = append(cmd.Env, turnMarkEnv+"="+procs.Mark)

	start := t.Journal.Now()
	runErr := cmd.Start()
	limitHit := ""
	if runErr == nil {
		stopWatch := sandbox.Watch(cmd.Process.Pid, t.Resources)
		procs.Harness = procOf(cmd.Process.Pid)
		if err := writeTurnProcs(lockPath, procs); err != nil {
			fmt.Fprintln(out, "hyperion:", err)
		}
		done := make(chan struct{})
		var ticker sync.WaitGroup
		ticker.Add(1)
		go func() {
			defer ticker.Done()
			progress(out, done, time.Now())
		}()
		runErr = cmd.Wait()
		limitHit = stopWatch()
		close(done)
		ticker.Wait()
		endGroup(cmd) // nothing claude left behind may go on writing in the worktree
		// A tool's shell has a group of its own. What cannot be ended stays on record for the
		// next turn, which does not start beside it.
		if _, err := endLeftover(procs); err != nil {
			fmt.Fprintln(out, "hyperion:", err)
		}
	}
	stopServing() // nothing more is written for the lane while its turn is judged
	errOut.flush()
	if err := s.flush(); err != nil {
		return TurnResult{}, fmt.Errorf("the stream file %s: %w", streamPath, err)
	}
	// What the turn spent is journaled however it ended. A turn killed before its result has
	// nothing to journal.
	if s.spent != nil {
		u := usage.NewTurnUsage(before, rec.Session, resume, *s.spent, s.spentUSD)
		if _, err := t.Journal.Append(rec.Project, rec.Item, usage.KindTurnUsage, u.Fields()); err != nil {
			return TurnResult{}, err
		}
	}

	entries, err := t.Journal.Read(rec.Project, rec.Item)
	if err != nil {
		return TurnResult{}, err
	}
	res, judged := verdict(entries[min(len(before), len(entries)):])
	// A verify that passed stands. Anything else on a turn the limit stopped is the limit's
	// doing: the lane waits for the reset, whether or not that has passed by now.
	if limit := s.hit(); limit != nil && !res.Passed && ctx.Err() == nil {
		reset := limit.ResetAt.UTC().Format(time.RFC3339)
		if _, err := t.Journal.Append(rec.Project, rec.Item, lanerec.KindParked, map[string]any{
			"pool": pool, "harness": rec.Harness, "reset_at": reset, "reason": limit.Reason,
		}); err != nil {
			return TurnResult{}, err
		}
		fmt.Fprintf(out, "%s until %s (pool %s)\n", HeadlessParkedPrefix, reset, pool)
		return TurnResult{Reason: "parked at a usage limit until " + reset}, nil
	}
	output := strings.TrimSpace(strings.ToValidUTF8(string(bytes.ReplaceAll(errTail.buf, []byte(token), []byte("<redacted>"))), ""))
	// Over whatever verdict the dying turn left but a pass: the limit is why the lane failed.
	if limitHit != "" && !res.Passed && ctx.Err() == nil {
		return fail("the headless turn: "+limitHit, output)
	}
	if judged {
		if res.Passed {
			fmt.Fprintln(out, "hyperion: turn ended, verify passed")
		} else {
			fmt.Fprintln(out, "hyperion: turn ended as failed:", res.Reason)
		}
		return res, nil
	}
	timedOut := ctx.Err() == nil && errors.Is(turnCtx.Err(), context.DeadlineExceeded)
	switch {
	case ctx.Err() != nil:
		return TurnResult{Interrupted: true, Reason: "the runner was stopped"}, nil
	case timedOut:
		return fail(fmt.Sprintf("the headless turn passed lane_turn_minutes (%s) and was stopped with its processes", t.Limit), output)
	case s.noLogin:
		return fail("claude is not logged in: it refused the token in the "+ClaudeTokenFile+" file; run `claude setup-token` and save the new one there", output)
	case runErr != nil:
		return fail("claude -p did not end cleanly: "+runErr.Error(), output)
	}
	// A clean exit after a Stop hook that wrote no verdict (it could not run verify, and said
	// why) is not the lane's failure.
	if b, err := hook.ReadBeat(t.Journal, rec.Project, rec.Item); err == nil && b.Event == "Stop" && !b.Time.Before(start) {
		return TurnResult{Reason: "the Stop hook ended the turn without a verify verdict"}, nil
	}
	return fail("claude -p ended without a verify verdict", output)
}

// turnWake is what the journal says asked for the turn about to start: the kind of the wake,
// "review_changes", "escalate", "usage_limit" or "claim", and "reopen" when nothing did since
// the turn before. A park counts as the resume, which the foreman journals only after it has
// reopened the lane.
func turnWake(entries []journal.Entry) string {
	for _, e := range slices.Backward(entries) {
		switch e.Kind {
		case lanerec.KindWake:
			kind, _ := e.Fields["failure_kind"].(string)
			return kind
		case lanerec.KindReviewWake:
			return "review_changes"
		case lanerec.KindEscalate:
			return "escalate"
		case lanerec.KindParked, lanerec.KindResumed:
			return "usage_limit"
		case lanerec.KindClaim:
			return "claim"
		case KindTurn:
			return "reopen"
		}
	}
	return "reopen"
}

// verdict is what the entries written during a turn say of it, the latest first. A failure
// that names a kind or a head is the foreman's record of CI, not the Stop hook's.
func verdict(during []journal.Entry) (TurnResult, bool) {
	for i := len(during) - 1; i >= 0; i-- {
		e := during[i]
		str := func(k string) string { s, _ := e.Fields[k].(string); return s }
		switch {
		case e.Kind == KindVerifyPassed && str("source") == "":
			return TurnResult{Passed: true}, true
		case e.Kind == KindFailure && str("failure_kind") == "" && str("head") == "":
			return TurnResult{Reason: str("reason")}, true
		}
	}
	return TurnResult{}, false
}

// headlessArgs is claude's command line for a turn: the lane's session is resumed once it has
// a transcript (resume) and started under its id until then.
func headlessArgs(rec Info, prompt string, resume bool) []string {
	if prompt == "" {
		prompt = Prompt
	}
	session := "--session-id"
	if resume {
		session = "--resume"
	}
	args := []string{
		"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--include-hook-events",
		// Edits in the worktree need no prompt; every other act needs an allow rule.
		"--permission-mode", "acceptEdits",
		"--settings", rec.Settings, "--model", rec.Model, session, rec.Session,
	}
	if rec.Effort != "" {
		args = append(args, "--effort", rec.Effort)
	}
	return append(args, "--", prompt)
}

var notSlug = regexp.MustCompile(`[^A-Za-z0-9-]`)

// hasTranscript says whether Claude Code wrote a transcript for the lane's session, under the
// worktree's path or, behind a symlink, its physical one.
func hasTranscript(rec Info) bool {
	dirs := []string{rec.Worktree}
	if phys, err := filepath.EvalSymlinks(rec.Worktree); err == nil {
		dirs = append(dirs, phys)
	}
	for _, d := range dirs {
		p := filepath.Join(rec.ConfigDir, "projects", notSlug.ReplaceAllString(strings.TrimRight(d, "/"), "-"), rec.Session+".jsonl")
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// headlessEnv is claude's environment: the runner's, without the credentials a lane never
// holds, plus what the claim set, the private config directory and the token. The runner
// removes them itself rather than trusting whoever started it to have done so.
func headlessEnv(environ []string, rec Info, token string) []string {
	set := map[string]string{}
	for k, v := range rec.Launch.Env {
		set[k] = v
	}
	set[ClaudeConfigEnv] = rec.ConfigDir
	set[ClaudeTokenEnv] = token
	// A socket is this runner's to name, never one it inherited, and so is a turn's mark.
	return launchEnv(environ, set, append(slices.Clone(rec.Launch.Drop), hook.SocketEnv, turnMarkEnv))
}

// turnMarkEnv names the turn in the environment of claude and all it starts, so that they can
// be found when the process that started them is gone.
const turnMarkEnv = "HYPERION_TURN"

func newTurnMark() string {
	b := make([]byte, 16)
	rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

// launchEnv is environ without LaunchDrop and drop, with set on top.
func launchEnv(environ []string, set map[string]string, drop []string) []string {
	drop = append(LaunchDrop(), drop...)
	var env []string
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if _, ours := set[name]; !ours && !slices.Contains(drop, name) {
			env = append(env, kv)
		}
	}
	for k, v := range set {
		env = append(env, k+"="+v)
	}
	return env
}

// turnStream takes claude's standard output: each whole line goes to the stream file and, for
// what a person watching the output should see and what the journal keeps, through the driver's
// parser. It never fails the write, so claude is not stopped by a full disk mid-act; flush
// reports it.
type turnStream struct {
	file    io.Writer
	out     io.Writer
	parser  driver.StreamParser
	journal func(map[string]any)
	token   []byte

	pending []byte
	calls   map[string]json.RawMessage // tool_use id to its input
	denied  map[string]bool
	noLogin bool
	err     error

	detect func([]string, time.Time) (driver.LimitHit, bool) // the driver's limit messages
	now    func() time.Time
	// The limit the turn hit, as a rate_limit_event names it and as the harness's own message
	// does. A message's clock time is read as of when it was printed, never later.
	event, message *driver.LimitHit

	record func(map[string]usage.Window) error // writes the pool's snapshot
	quota  map[string]driver.QuotaWindow       // what this turn last wrote

	spent    *usage.Tokens // the session's totals, as the latest result line has them
	spentUSD float64
}

func (s *turnStream) Write(p []byte) (int, error) {
	s.pending = append(s.pending, p...)
	for {
		i := bytes.IndexByte(s.pending, '\n')
		if i < 0 {
			return len(p), nil
		}
		s.line(s.pending[:i])
		s.pending = s.pending[i+1:]
	}
}

// hit is the usage limit the turn hit, or nil. The event's reset time is exact, so it wins.
func (s *turnStream) hit() *driver.LimitHit {
	if s.event != nil {
		return s.event
	}
	return s.message
}

// flush writes a last line that had no newline, as a stopped claude leaves one.
func (s *turnStream) flush() error {
	if len(s.pending) > 0 {
		s.line(s.pending)
		s.pending = nil
	}
	return s.err
}

func (s *turnStream) line(line []byte) {
	line = bytes.ReplaceAll(line, s.token, []byte("<redacted>"))
	if _, err := s.file.Write(append(slices.Clip(line), '\n')); err != nil && s.err == nil {
		s.err = err
	}
	if bytes.Contains(line, []byte(`"authentication_failed"`)) {
		var h struct {
			Type  string `json:"type"`
			Error string `json:"error"`
		}
		if json.Unmarshal(line, &h) == nil && h.Type == "assistant" && h.Error == "authentication_failed" {
			s.noLogin = true
		}
	}
	evs, err := s.parser.ParseStream(bytes.NewReader(line))
	if err != nil {
		return // kept in the file; not an event
	}
	// Only a message the harness marks as a limit's is read for one: a model may quote it.
	if bytes.Contains(line, []byte(`"rate_limit"`)) {
		var h struct {
			Type  string `json:"type"`
			Error string `json:"error"`
		}
		if json.Unmarshal(line, &h) == nil && h.Type == "assistant" && h.Error == "rate_limit" {
			for _, e := range evs {
				if e.Kind != driver.StreamText {
					continue
				}
				if hit, ok := s.detect(strings.Split(strings.TrimSpace(e.Text), "\n"), s.now()); ok {
					s.message = &hit
				}
			}
		}
	}
	for _, e := range evs {
		switch e.Kind {
		case driver.StreamQuota:
			s.reading(e.Quota)
		case driver.StreamLimit:
			// With several windows refused, the lane waits for the last to lift.
			if s.event == nil || e.ResetAt.After(s.event.ResetAt) {
				s.event = &driver.LimitHit{ResetAt: e.ResetAt, Reason: printable("usage limit rejected: " + e.Text)}
			}
		case driver.StreamUsage:
			// A turn can print several results, and a crashed session's is zeroed.
			if m := e.SessionTokens; m != nil {
				total := usage.Tokens{Input: int64(m.Input), CacheWrite: int64(m.CacheWrite), CacheRead: int64(m.CacheRead), Output: int64(m.Output)}
				if total != (usage.Tokens{}) || e.CostUSD > 0 {
					s.spent, s.spentUSD = &total, e.CostUSD
				}
			}
		case driver.StreamText:
			fmt.Fprintln(s.out, printable(e.Text))
		case driver.StreamToolCall:
			s.calls[e.ToolID] = e.Input
			fmt.Fprintf(s.out, "> %s %s\n", printable(e.Tool), printable(clipBytes(commandOf(e.Input), 200)))
		case driver.StreamPermissionDenied:
			if s.denied[e.ToolID] {
				continue // the result line lists the refusals again
			}
			s.denied[e.ToolID] = true
			input := e.Input
			if input == nil {
				input = s.calls[e.ToolID]
			}
			command := clipBytes(commandOf(input), maxCommand)
			fmt.Fprintf(s.out, "denied: %s %s\n", printable(e.Tool), printable(command))
			if len(s.denied) <= maxDenials {
				s.journal(map[string]any{"tool": e.Tool, "command": command, "message": clipBytes(e.Text, maxCommand)})
			}
		}
	}
}

// reading records the stream's quota windows when a value differs from what this turn last
// wrote: claude repeats them. A turn's first reading is always written, so the pool's age is
// that of the latest turn's news, not of the last change. A write that fails is said in the
// output and tried again at the next event; it is no verdict on the turn.
func (s *turnStream) reading(q map[string]driver.QuotaWindow) {
	if maps.Equal(q, s.quota) {
		return
	}
	now := s.now().UTC()
	windows := map[string]usage.Window{}
	for name, w := range q {
		windows[name] = usage.Window{Used: w.Used, ResetsAt: w.ResetsAt, SeenAt: now, Source: usage.ClaudeStreamSource}
	}
	if err := s.record(windows); err != nil {
		fmt.Fprintln(s.out, "hyperion:", err)
		return
	}
	s.quota = q
}

// commandOf is a Bash call's command, and any other tool's input as it was written.
func commandOf(input json.RawMessage) string {
	var bash struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(input, &bash) == nil && bash.Command != "" {
		return bash.Command
	}
	return string(input)
}

// printable drops the control characters of a model's text: it may be shown in a terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// clipBytes is the first n bytes of s, cut at a character boundary and marked when cut.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

// progress says that claude still runs while it says nothing itself, as in one long tool call.
// The turn's own limit is what ends a hung one.
func progress(w io.Writer, done <-chan struct{}, start time.Time) {
	t := time.NewTicker(progressEvery)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			fmt.Fprintf(w, "... claude running %s\n", time.Since(start).Round(time.Second))
		}
	}
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

// Write never fails: a closed output must not break off the reading of claude's.
func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.w.Write(p)
	return len(p), nil
}

// redactor passes on whole lines with the token replaced, so one split across two writes is
// still found.
type redactor struct {
	w              io.Writer
	token, pending []byte
}

func (r *redactor) Write(p []byte) (int, error) {
	r.pending = append(r.pending, p...)
	if i := bytes.LastIndexByte(r.pending, '\n'); i >= 0 {
		r.w.Write(bytes.ReplaceAll(r.pending[:i+1], r.token, []byte("<redacted>")))
		r.pending = r.pending[i+1:]
	}
	return len(p), nil
}

// flush writes a last line that had no newline.
func (r *redactor) flush() {
	if len(r.pending) > 0 {
		r.w.Write(bytes.ReplaceAll(r.pending, r.token, []byte("<redacted>")))
		r.pending = nil
	}
}

// lastWrites keeps the last max bytes written to it.
type lastWrites struct {
	buf []byte
	max int
}

func (t *lastWrites) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-t.max:]...)
	}
	return len(p), nil
}
