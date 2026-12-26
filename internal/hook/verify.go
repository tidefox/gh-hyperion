package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/cmdenv"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/sandbox"
)

// Output limits: what goes to the journal, and what goes to the agent.
const (
	journalOutput = 8000
	agentOutput   = 4000
	captureLimit  = 1 << 20
)

// Runner runs the adapter's verify command in a worktree and returns its output (the end of
// it), its exit code, and whether the time ran out. Tests replace it.
type Runner func(ctx context.Context, dir, command string, timeout time.Duration) (output string, code int, timedOut bool)

// ShellRunner runs the command with sh -c, standard input closed, in hyp's environment
// without the HYPERION_ variables of the lane it runs in (cmdenv.Adapter): the adapter's
// verify is the project's own code and must see what CI sees.
func ShellRunner(ctx context.Context, dir, command string, timeout time.Duration) (string, int, bool) {
	return ShellEnv(ctx, dir, command, cmdenv.Adapter(os.Environ()), timeout)
}

// Shell is ShellRunner with extra environment variables ("NAME=value") added to hyp's own.
// It returns the end of the combined output, the exit code (-1 when the command did not
// run to an exit), and whether the time ran out, in which case its whole process group is
// killed.
func Shell(ctx context.Context, dir, command string, env []string, timeout time.Duration) (string, int, bool) {
	if env != nil {
		env = append(os.Environ(), env...)
	}
	return ShellEnv(ctx, dir, command, env, timeout)
}

// ShellEnv is Shell with the command's whole environment given: env is exactly what it sees
// (nil inherits hyp's), so a caller can leave variables out.
func ShellEnv(ctx context.Context, dir, command string, env []string, timeout time.Duration) (string, int, bool) {
	return ShellIn(ctx, dir, command, env, timeout, nil)
}

// ShellIn is ShellEnv with standard input: stdin is what the command reads, nil for none.
func ShellIn(ctx context.Context, dir, command string, env []string, timeout time.Duration, stdin io.Reader) (string, int, bool) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = stdin
	out := &tailBuffer{max: captureLimit}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 5 * time.Second
	ownGroup(cmd)
	// The command and all it starts run under the limits ctx carries (ADR 0042).
	limit := ""
	err := cmd.Start()
	if err == nil {
		stop := sandbox.Watch(cmd.Process.Pid, sandbox.LimitsFrom(ctx))
		err = cmd.Wait()
		limit = stop()
	}
	if limit != "" {
		return sandbox.LimitOutput(out.String(), limit), -1, false
	}
	code := 0
	if err != nil {
		code = -1
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		if ctx.Err() != nil {
			return out.String(), code, true
		}
		if _, ok := err.(*exec.ExitError); !ok {
			return out.String() + "\n" + err.Error(), code, false
		}
	}
	return out.String(), code, false
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	buf bytes.Buffer
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf.Write(p)
	if t.buf.Len() > 2*t.max {
		b := append([]byte(nil), t.buf.Bytes()[t.buf.Len()-t.max:]...)
		t.buf.Reset()
		t.buf.Write(b)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	b := t.buf.Bytes()
	if len(b) > t.max {
		b = b[len(b)-t.max:]
	}
	return string(b)
}

// VerifyMark is the line `hyp hook verify` prints on standard error, which the harness keeps in
// the lane's stream and shows to no one: it tells this Stop hook from the operator's own.
const VerifyMark = "hyperion: hook verify"

// Answer is what the Stop hook tells the harness: Block keeps the turn going with Reason as
// the agent's next instruction; otherwise the turn may end, and Notice, if any, is shown to
// the user.
type Answer struct {
	Block  bool
	Reason string
	Notice string
}

// JSON is the answer in Claude Code's Stop contract: {"decision":"block","reason":...} to
// continue, nothing to end the turn (a systemMessage shows a warning to the user).
func (a Answer) JSON() []byte {
	var m map[string]any
	switch {
	case a.Block:
		m = map[string]any{"decision": "block", "reason": a.Reason}
	case a.Notice != "":
		m = map[string]any{"systemMessage": a.Notice}
	default:
		return nil
	}
	b, _ := json.Marshal(m)
	return append(b, '\n')
}

// resets are the entries after which a verify's tries start again: a new claim, a wake from
// the foreman (for a failure or a review), a pass, or the end of a budget.
var resets = map[string]bool{
	lanerec.KindClaim: true, lanerec.KindWake: true, lanerec.KindReviewWake: true,
	lanerec.KindVerifyPassed: true, lanerec.KindFailure: true, lanerec.KindClaimAborted: true,
}

// failedTries counts the failed verifies since the last reset.
func failedTries(entries []journal.Entry) int {
	n := 0
	for i := len(entries) - 1; i >= 0; i-- {
		switch k := entries[i].Kind; {
		case k == lanerec.KindVerifyFailed:
			n++
		case resets[k]:
			return n
		}
	}
	return n
}

// Verify is the Stop hook. It runs the adapter's verify command in the lane's worktree. The
// adapter is read from the project's main checkout (rec.Root), never from the worktree: the
// agent controls the worktree, and a verify command it could edit is no check. rec must be
// the lane's record from the state directory, not the worktree's copy. A
// pass lets the turn end. A failure is the agent's to fix once: the first failed try blocks
// the stop and hands the agent the output; the second ends the turn as failed, with the
// output in the journal for the brief. Tries are counted from the journal, so a wake from the
// foreman gives a fresh budget.
//
// A journal that cannot be read or written lets the turn end with a notice rather than
// block it for good: the harness caps stop-hook continuations, but a hook that cannot count
// must not guess.
func Verify(ctx context.Context, jr *journal.Journal, rec lanerec.Info, session string, run Runner) Answer {
	entries, err := jr.Read(rec.Project, rec.Item)
	if err != nil {
		return Answer{Notice: "hyperion: verify skipped, the journal cannot be read: " + err.Error()}
	}
	tries := failedTries(entries) + 1
	WriteBeat(jr, rec, Beat{Event: "verify_start", Session: session})

	command, timeout, slots := "", 30*time.Minute, 0
	var output string
	var code int
	var timedOut, ran bool
	if a, err := loadAdapter(rec); err != nil {
		output, code = "the adapter cannot be loaded, so verify cannot run:\n"+err.Error(), -1
	} else if expanded, err := adapter.ExpandRoot(a.Commands.Verify, rec.Root); err != nil {
		output, code = "commands.verify cannot be expanded:\n"+err.Error(), -1
	} else {
		command = expanded
		timeout = time.Duration(a.Deadlines.LaneTurnMinutes) * time.Minute
		slots = a.Host.VerifySlots
		ctx = sandbox.WithLimits(ctx, a.Host.Limits())
	}
	// A wait for a slot is over before the command's own limit starts.
	release, waitedFields := func() {}, map[string]any{}
	if slots > 0 {
		blocked := false
		free, waited, err := waitSlot(ctx, jr.Root, slots, slotLimit(timeout), func() { blocked = true })
		waitedFields["slot_wait_seconds"] = int(waited.Round(time.Second) / time.Second)
		if ctx.Err() != nil {
			if free != nil {
				free()
			}
			return stopped
		}
		if err != nil {
			// The command never ran, so this is no verify try; a lane nobody verified must
			// not pass.
			reason := "verify did not run: " + err.Error()
			appendEntry(jr, rec, lanerec.KindFailure, withFields(waitedFields, map[string]any{"reason": reason}))
			WriteBeat(jr, rec, Beat{Event: "Stop", Session: session, Failed: true})
			return Answer{Notice: "hyperion: " + reason + "; this lane ends as failed"}
		}
		release = free
		if blocked {
			// The foreman times a verify from this beat.
			WriteBeat(jr, rec, Beat{Event: "verify_start", Session: session})
		}
	}
	defer release()
	head, wasDirty := headState(ctx, rec.Worktree)
	if command != "" {
		output, code, timedOut = run(ctx, rec.Worktree, command, timeout)
		ran = true
	}
	release()
	if ctx.Err() != nil {
		return stopped
	}
	// The verdict rides on the entry this run writes: the commit it ran at, and whether it
	// checked that commit alone (a tree edited or a head moved during the run did not).
	after, nowDirty := headState(ctx, rec.Worktree)
	verdict := withFields(waitedFields, map[string]any{"sha": head, "dirty": wasDirty || nowDirty || after != head})
	switch {
	case code == 0 && !timedOut && command != "":
		verdict["state"] = lanerec.VerdictPass
	case ran && command != "" && !timedOut && code > 0:
		verdict["state"] = lanerec.VerdictFail
	default:
		verdict["state"] = lanerec.VerdictBlocked
	}
	if code == 0 && !timedOut && command != "" {
		appendEntry(jr, rec, lanerec.KindVerifyPassed, withFields(verdict, map[string]any{"try": tries, "command": command}))
		WriteBeat(jr, rec, Beat{Event: "Stop", Session: session})
		return Answer{}
	}

	if command == "" {
		command = "verify"
	}
	why := fmt.Sprintf("exit code %d", code)
	if timedOut {
		why = "it did not finish within " + timeout.String()
	} else if limit := sandbox.LimitIn(output); code == -1 && limit != "" {
		why = limit
	}
	output = strings.TrimRight(output, "\n")
	appendEntry(jr, rec, lanerec.KindVerifyFailed, withFields(verdict, map[string]any{
		"try": tries, "command": command, "exit": code, "timed_out": timedOut, "output": lastBytes(output, journalOutput),
	}))
	if tries < lanerec.MaxVerifyTries {
		WriteBeat(jr, rec, Beat{Event: "StopBlocked", Session: session})
		return Answer{Block: true, Reason: fmt.Sprintf(
			"verify failed (try %d of %d): `%s` (%s). Fix it, commit, and end your turn again. The end of its output:\n\n%s",
			tries, lanerec.MaxVerifyTries, command, why, lastBytes(output, agentOutput))}
	}
	reason := fmt.Sprintf("verify failed %d times: `%s` (%s)", tries, command, why)
	appendEntry(jr, rec, lanerec.KindFailure, map[string]any{"reason": reason, "output": lastBytes(output, journalOutput)})
	WriteBeat(jr, rec, Beat{Event: "Stop", Session: session, Failed: true})
	return Answer{Notice: "hyperion: " + reason + "; this lane ends as failed"}
}

// stopped answers a verify whose caller gave up, as a runner does when its turn ends: the
// command was cut off, so there is no verdict and no try.
var stopped = Answer{Notice: "hyperion: verify was stopped with its turn"}

// loadAdapter reads the adapter from the lane's project root. A record without one (it was
// not written by a claim that knows the rule) fails rather than looking in the worktree.
func loadAdapter(rec lanerec.Info) (*adapter.Adapter, error) {
	if rec.Root == "" {
		return nil, errors.New("the lane record has no project root; claim the lane again")
	}
	a, _, err := adapter.Load(rec.Root)
	return a, err
}

// NoRecord is the answer when the lane's record cannot be read from the state directory: the
// hook that would have verified cannot, and a lane nobody can verify must not pass. It
// records the failure, which the foreman acts on, and ends the turn.
func NoRecord(jr *journal.Journal, project, item string, cause error) Answer {
	reason := "the lane's record cannot be read, so verify cannot run: " + cause.Error()
	appendEntry(jr, lanerec.Info{Project: project, Item: item}, lanerec.KindFailure, map[string]any{"reason": reason})
	return Answer{Notice: "hyperion: " + reason + "; this lane ends as failed"}
}

// withFields returns fields with the entries of extra added.
func withFields(fields, extra map[string]any) map[string]any {
	out := make(map[string]any, len(fields)+len(extra))
	for k, v := range fields {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// headState reports the commit a worktree is at and whether its tree is dirty (changed or
// untracked files). Tests replace it; the empty sha means the head could not be read.
var headState = gitHeadState

func gitHeadState(ctx context.Context, dir string) (sha string, dirty bool) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	git := func(args ...string) (string, bool) {
		cmd := exec.CommandContext(ctx, "git", clonedir.Args(dir, args...)...)
		cmd.Dir = dir
		cmd.Env = cleanGitEnv(os.Environ())
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err == nil
	}
	sha, ok := git("rev-parse", "HEAD")
	if !ok {
		return "", false
	}
	status, ok := git("status", "--porcelain", "--untracked-files=normal")
	return sha, !ok || status != ""
}

// cleanGitEnv is env without the variables that point git at a repository other than the
// one in the working directory (a hook can inherit them from the harness).
func cleanGitEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_PREFIX":
			continue
		}
		out = append(out, kv)
	}
	return out
}

func appendEntry(jr *journal.Journal, rec lanerec.Info, kind string, fields map[string]any) {
	if _, err := jr.Append(rec.Project, rec.Item, kind, fields); err != nil {
		fmt.Fprintln(os.Stderr, "hyperion:", err)
	}
}

// lastBytes is the last n bytes of s, cut at a character boundary, marked when cut.
func lastBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return "(cut)\n" + s
}
