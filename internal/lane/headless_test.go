//go:build unix

package lane

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

// notLoggedIn is what Claude Code 2.1.355 printed for a `claude -p` turn with no login, cut to
// the fields that matter. Its result line reads "success".
const notLoggedIn = `{"type":"assistant","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"Not logged in · Please run /login"}]},"error":"authentication_failed","is_api_error_message":true,"api_error":"no_credential"}
{"type":"result","subtype":"success","is_error":true,"result":"Not logged in · Please run /login","permission_denials":[]}
`

const headlessToken = "fake-token-for-tests"

type headlessRig struct {
	t    *testing.T
	dir  string // the fake claude's own files
	jr   *journal.Journal
	rec  Info
	turn Turn
}

// newHeadlessRig is a headless lane and a fake claude: a script that records its arguments and
// environment, prints dir/stream.jsonl and then runs dir/then.sh.
func newHeadlessRig(t *testing.T) *headlessRig {
	t.Helper()
	tmp := t.TempDir()
	jr, err := journal.New(filepath.Join(tmp, "state"))
	if err != nil {
		t.Fatal(err)
	}
	r := &headlessRig{t: t, dir: filepath.Join(tmp, "fake"), jr: jr}
	wt := filepath.Join(tmp, "wt")
	for _, d := range []string{r.dir, wt} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r.rec = Info{
		Project: "acme-widgets", Item: "PVTI_1", Harness: "claude", Model: "claude-sonnet-5-5",
		Session: "11111111-2222-4333-8444-555555555555", Worktree: wt, Root: tmp,
		ConfigDir: filepath.Join(tmp, "PVTI_1.claude"), Settings: filepath.Join(tmp, "PVTI_1.settings.json"),
		Launch: Launch{
			Env:  map[string]string{"HYPERION_HARNESS": "claude-code", "HYPERION_MODEL": "claude-sonnet-5-5"},
			Drop: LaunchDrop(),
		},
	}
	r.rec = Headless(r.rec, "/usr/local/bin/hyp")
	settings, err := ClaudeSettings("/usr/local/bin/hyp", 60, r.rec.Project, r.rec.Item)
	if err != nil {
		t.Fatal(err)
	}
	r.write(r.rec.Settings, string(settings))
	bin := filepath.Join(r.dir, "claude")
	r.write(bin, "#!/bin/sh\nd='"+r.dir+"'\nprintf '%s\\n' \"$@\" >\"$d/args\"\nenv >\"$d/env\"\ncat \"$d/stream.jsonl\"\n[ -f \"$d/then.sh\" ] && . \"$d/then.sh\"\nexit 0\n")
	if err := os.Chmod(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	r.stream(`{"type":"result","subtype":"success","is_error":false}` + "\n")
	r.turn = Turn{
		Rec: r.rec, Journal: jr, Binary: bin, Limit: 30 * time.Second,
		Token: func() (string, error) { return headlessToken, nil },
		Allow: HeadlessAllow("go test ./..."),
		Environ: []string{"PATH=" + os.Getenv("PATH"), "GH_TOKEN=host-gh", "ANTHROPIC_API_KEY=host-key",
			"CLAUDE_CONFIG_DIR=/home/user/.claude", "CLAUDE_CODE_OAUTH_TOKEN=host-token"},
	}
	return r
}

func (r *headlessRig) write(path, body string) {
	r.t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *headlessRig) stream(s string) { r.write(filepath.Join(r.dir, "stream.jsonl"), s) }

// then is shell the fake claude runs after its stream.
func (r *headlessRig) then(s string) { r.write(filepath.Join(r.dir, "then.sh"), s) }

// hookWrites makes the fake claude append a journal entry, as the Stop hook does.
func (r *headlessRig) hookWrites(kind, fields string) {
	p, err := r.jr.File(r.rec.Project, r.rec.Item, ".x")
	if err != nil {
		r.t.Fatal(err)
	}
	p = strings.TrimSuffix(p, ".x") + ".jsonl"
	r.then(`echo '{"time":"2026-01-01T00:00:00Z","kind":"` + kind + `","fields":` + fields + `}' >>'` + p + "'\n")
}

func (r *headlessRig) run(ctx context.Context) TurnResult {
	r.t.Helper()
	res, err := RunTurn(ctx, r.turn)
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func (r *headlessRig) entries(kind string) []journal.Entry {
	r.t.Helper()
	all, err := r.jr.Read(r.rec.Project, r.rec.Item)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []journal.Entry
	for _, e := range all {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func (r *headlessRig) lines(name string) []string {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, name))
	if err != nil {
		r.t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func TestHeadlessTurnIsLoggedInFromThePrivateConfig(t *testing.T) {
	r := newHeadlessRig(t)
	r.run(context.Background())

	env := r.lines("env")
	for _, want := range []string{"CLAUDE_CODE_OAUTH_TOKEN=" + headlessToken, "CLAUDE_CONFIG_DIR=" + r.rec.ConfigDir, "HYPERION_MODEL=claude-sonnet-5-5"} {
		if !slices.Contains(env, want) {
			t.Errorf("claude's environment lacks %s", want)
		}
	}
	for _, kv := range env {
		for _, bad := range []string{"host-gh", "host-key", "host-token", "/home/user/.claude"} {
			if strings.Contains(kv, bad) {
				t.Errorf("claude inherited the host's %s", kv)
			}
		}
	}
	args := r.lines("args")
	for _, want := range []string{"-p", "stream-json", "--verbose", "--include-partial-messages", "--include-hook-events", "acceptEdits", "--session-id", r.rec.Settings} {
		if !slices.Contains(args, want) {
			t.Errorf("claude's arguments lack %s: %v", want, args)
		}
	}
	if got := args[len(args)-2:]; got[0] != "--" || got[1] != Prompt {
		t.Errorf("the prompt must be last, after --: %v", got)
	}

	p, err := r.jr.File(r.rec.Project, r.rec.Item, StreamExt)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p) != "PVTI_1.stream.jsonl" {
		t.Errorf("stream file is %s", p)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("stream file mode %v", st.Mode())
	}
}

// The spike's first attempt: "Not logged in".
func TestHeadlessTurnNotLoggedIn(t *testing.T) {
	t.Run("no usable token starts nothing", func(t *testing.T) {
		r := newHeadlessRig(t)
		r.turn.Token = func() (string, error) { return "", errors.New("no claude-oauth-token file") }
		if res := r.run(context.Background()); res.Passed || !strings.Contains(res.Reason, "claude-oauth-token") {
			t.Errorf("result = %+v", res)
		}
		if _, err := os.Stat(filepath.Join(r.dir, "args")); err == nil {
			t.Error("claude was started without a token")
		}
		if len(r.entries(KindFailure)) != 1 {
			t.Error("the refusal is not journaled")
		}
	})
	t.Run("no private config starts nothing", func(t *testing.T) {
		r := newHeadlessRig(t)
		r.turn.Rec.ConfigDir = ""
		if res := r.run(context.Background()); res.Passed {
			t.Errorf("result = %+v", res)
		}
		if _, err := os.Stat(filepath.Join(r.dir, "args")); err == nil {
			t.Error("claude would have used the user's own config")
		}
	})
	t.Run("claude refuses the login", func(t *testing.T) {
		r := newHeadlessRig(t)
		r.stream(notLoggedIn)
		r.then("exit 1\n")
		res := r.run(context.Background())
		if res.Passed || !strings.Contains(res.Reason, "not logged in") {
			t.Errorf("result = %+v", res)
		}
		f := r.entries(KindFailure)
		if len(f) != 1 || !strings.Contains(f[0].Fields["reason"].(string), "not logged in") {
			t.Errorf("failure entries = %+v", f)
		}
	})
}

func TestHeadlessTurnIsJudgedFromTheJournal(t *testing.T) {
	t.Run("a success result over a failed verify is a failure", func(t *testing.T) {
		r := newHeadlessRig(t)
		r.hookWrites(KindFailure, `{"reason":"verify failed 2 times"}`)
		res := r.run(context.Background())
		if res.Passed || res.Reason != "verify failed 2 times" {
			t.Errorf("result = %+v", res)
		}
		if n := len(r.entries(KindFailure)); n != 1 {
			t.Errorf("%d failure entries: the hook's is enough", n)
		}
	})
	t.Run("a verify pass wins over an error result and exit", func(t *testing.T) {
		r := newHeadlessRig(t)
		r.stream(`{"type":"result","subtype":"error_during_execution","is_error":true}` + "\n")
		r.hookWrites(KindVerifyPassed, `{}`)
		r.then(string(must(os.ReadFile(filepath.Join(r.dir, "then.sh")))) + "exit 1\n")
		if res := r.run(context.Background()); !res.Passed {
			t.Errorf("result = %+v", res)
		}
	})
	t.Run("an older pass does not count", func(t *testing.T) {
		r := newHeadlessRig(t)
		if _, err := r.jr.Append(r.rec.Project, r.rec.Item, KindVerifyPassed, nil); err != nil {
			t.Fatal(err)
		}
		if res := r.run(context.Background()); res.Passed {
			t.Errorf("result = %+v", res)
		}
		if len(r.entries(KindFailure)) != 1 {
			t.Error("a turn with no verdict is not journaled")
		}
	})
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// The recorded turn of the spike: a push the deny rules refused, and an add and commit that no
// rule allowed.
func TestHeadlessTurnJournalsDenialsWithTheCommand(t *testing.T) {
	r := newHeadlessRig(t)
	r.stream(string(must(os.ReadFile(filepath.Join("..", "driver", "testdata", "claude-headless-retry.jsonl")))))
	r.run(context.Background())
	var commands []string
	for _, e := range r.entries(KindPermissionDenied) {
		commands = append(commands, e.Fields["command"].(string))
	}
	if len(commands) != 2 || commands[0] != "git push origin HEAD" || !strings.Contains(commands[1], "git commit") {
		t.Errorf("denied commands = %q", commands)
	}
}

func TestHeadlessTurnStopsTheProcessTree(t *testing.T) {
	r := newHeadlessRig(t)
	pids := filepath.Join(r.dir, "pids")
	// One child in claude's group and, where there is setsid, one that left it, as a tool's
	// shell does.
	r.then("sleep 60 & echo $! >>'" + pids + "'\n" +
		"if command -v setsid >/dev/null; then setsid sleep 60 & echo $! >>'" + pids + "'; fi\n" +
		"wait\n")
	r.turn.Limit = 2 * time.Second
	start := time.Now()
	res := r.run(context.Background())
	if time.Since(start) > 20*time.Second {
		t.Fatal("the turn was not stopped at its limit")
	}
	if res.Passed || !strings.Contains(res.Reason, "lane_turn_minutes") {
		t.Errorf("result = %+v", res)
	}
	if len(r.entries(KindFailure)) != 1 {
		t.Error("the stop is not journaled")
	}
	for _, s := range r.lines("pids") {
		pid, err := strconv.Atoi(s)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; alive(pid); i++ {
			if i > 100 {
				syscall.Kill(pid, syscall.SIGKILL)
				t.Fatalf("process %d outlived the turn", pid)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// alive says whether pid runs; a zombie that waits to be reaped does not.
func alive(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	return err != nil || !strings.Contains(string(b), ") Z")
}

// A closed pane (lane stop, the foreman) is not the turn's failure.
func TestHeadlessTurnInterruptedJournalsNoFailure(t *testing.T) {
	r := newHeadlessRig(t)
	r.then("sleep 60\n")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(500*time.Millisecond, cancel)
	if res := r.run(ctx); !res.Interrupted || res.Passed {
		t.Errorf("result = %+v", res)
	}
	if len(r.entries(KindFailure)) != 0 {
		t.Error("an interrupted turn was journaled as a failure")
	}
}

func TestHeadlessTurnResumesItsSession(t *testing.T) {
	r := newHeadlessRig(t)
	slug := strings.NewReplacer("/", "-", "_", "-", ".", "-").Replace(r.rec.Worktree)
	dir := filepath.Join(r.rec.ConfigDir, "projects", slug)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r.write(filepath.Join(dir, r.rec.Session+".jsonl"), "{}\n")
	r.turn.Prompt = "-fix it"
	r.turn.Rec.Effort = "high"
	r.run(context.Background())
	args := r.lines("args")
	if i := slices.Index(args, "--resume"); i < 0 || args[i+1] != r.rec.Session || slices.Contains(args, "--session-id") {
		t.Errorf("args = %v", args)
	}
	if i := slices.Index(args, "--effort"); i < 0 || args[i+1] != "high" {
		t.Errorf("args = %v", args)
	}
	if args[len(args)-1] != "-fix it" || args[len(args)-2] != "--" {
		t.Errorf("args = %v", args)
	}
}

// A fresh failure wake closes the pane and reopens at once, so the turn it starts can find the
// stopped one still letting go of the lane.
func TestHeadlessTurnWaitsForTheStoppedTurn(t *testing.T) {
	r := newHeadlessRig(t)
	p, err := r.jr.File(r.rec.Project, r.rec.Item, ".turn")
	if err != nil {
		t.Fatal(err)
	}
	release, err := turnLock(p)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(300*time.Millisecond, release)
	r.run(context.Background())
	if _, err := os.Stat(filepath.Join(r.dir, "args")); err != nil {
		t.Error("the next turn did not start")
	}
}

// The token is the one secret a lane can print; the stream is read by viewers.
func TestHeadlessStreamHoldsNoToken(t *testing.T) {
	r := newHeadlessRig(t)
	r.stream(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"` + headlessToken + `"}]}}`) // no newline
	r.run(context.Background())
	p, err := r.jr.File(r.rec.Project, r.rec.Item, StreamExt)
	if err != nil {
		t.Fatal(err)
	}
	b := string(must(os.ReadFile(p)))
	if strings.Contains(b, headlessToken) || !strings.Contains(b, "tool_result") || !strings.HasSuffix(b, "\n") {
		t.Errorf("stream = %q", b)
	}
}

func TestHeadlessSettingsAllowTheLanesCommandsAndKeepDenials(t *testing.T) {
	allow := HeadlessAllow("go vet ./... && go test ./...",
		`(test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }) && scripts/scrub.sh 2>&1 | sh`)
	for _, want := range []string{
		"Bash(git add:*)", "Bash(git commit:*)", "Bash(git rebase:*)", "Bash(hyp lane report:*)",
		"Bash(go vet ./...:*)", "Bash(go test ./...:*)", "Bash(go vet ./... && go test ./...)",
		`Bash(test -z "$(gofmt -l .)":*)`, "Bash(gofmt -l .:*)", "Bash(scripts/scrub.sh 2>&1)", "Bash(sh)",
	} {
		if !slices.Contains(allow, want) {
			t.Errorf("allow lacks %s: %q", want, allow)
		}
	}
	// A bare program must not become "run it with anything".
	if slices.Contains(allow, "Bash(sh:*)") {
		t.Error("a piped shell became a rule that allows every command")
	}

	base, err := ClaudeSettings("/usr/local/bin/hyp", 60, "acme-widgets", "PVTI_1", "Read(//state/x)")
	if err != nil {
		t.Fatal(err)
	}
	out, err := HeadlessSettings(base, allow)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Permissions struct{ Allow, Deny []string }
		Hooks       map[string]any
	}
	if err := json.Unmarshal(out, &s); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Permissions.Allow, allow) {
		t.Errorf("allow = %q", s.Permissions.Allow)
	}
	if !slices.Equal(s.Permissions.Deny, append(ClaudeDeny(), "Read(//state/x)")) {
		t.Errorf("deny rules changed: %q", s.Permissions.Deny)
	}
	if s.Hooks["Stop"] == nil {
		t.Error("the hooks are gone")
	}
}

func TestHeadlessSwitchDefaultsToThePane(t *testing.T) {
	parse := func(extra string) (*adapter.Adapter, error) {
		return adapter.Parse([]byte("[project]\nname=\"acme-widgets\"\nboard=\"acme/3\"\n[commands]\nverify=\"true\"\n"+extra), "/p/.hyperion.toml")
	}
	for extra, want := range map[string]string{"": adapter.RunnerPane, "[lab]\n": adapter.RunnerPane, "[lab]\nlane_runner=\"headless\"\n": adapter.RunnerHeadless} {
		a, err := parse(extra)
		if err != nil {
			t.Fatal(err)
		}
		if a.Lab.LaneRunner != want {
			t.Errorf("%q: lane_runner = %q, want %q", extra, a.Lab.LaneRunner, want)
		}
	}
	if _, err := parse("[lab]\nlane_runner=\"tmux\"\n"); err == nil || !strings.Contains(err.Error(), "lab.lane_runner") {
		t.Errorf("err = %v", err)
	}
}
