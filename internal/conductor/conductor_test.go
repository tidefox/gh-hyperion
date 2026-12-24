//go:build unix

package conductor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/driver"
)

// fixture is a main checkout with the switch on, a fake claude that records what it was given
// and prints stream.jsonl, and a fake hyp whose "board apply" prints a diff.
type fixture struct {
	t                   *testing.T
	root, out, hyp, bin string
	cfg                 Config
}

const adapterText = `[project]
name = "acme-widgets"
board = "acme/1"

[commands]
verify = "true"

[lab]
conversation = true
`

func newFixture(t *testing.T) *fixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, root: filepath.Join(base, "acme"), out: filepath.Join(base, "out")}
	for _, d := range []string{f.root, f.out} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, f.root, "init", "-q")
	f.write(filepath.Join(f.root, ".hyperion.toml"), adapterText, 0o644)
	f.bin = f.write(filepath.Join(base, "claude"), `#!/bin/sh
printf '%s\0' "$@" > '`+f.out+`/args'
env > '`+f.out+`/env'
pwd > '`+f.out+`/pwd'
cat > '`+f.out+`/stdin'
cat '`+f.out+`/stream.jsonl'
`, 0o755)
	f.hyp = f.write(filepath.Join(base, "hyp"), `#!/bin/sh
echo "$@" >> '`+f.out+`/hyp-args'
env > '`+f.out+`/hyp-env'
[ -f '`+f.out+`/refuse' ] && { echo "a cycle of blocks" >&2; exit 1; }
echo '+ add new:a "A widget" in Inbox'
cat '`+f.out+`/board' 2>/dev/null
exit 0
`, 0o755)
	f.cfg = Config{Dir: f.root, Hyp: f.hyp, Claude: f.bin, State: filepath.Join(base, "state"),
		Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + base}}
	f.stream(say("hello"))
	return f
}

func (f *fixture) write(path, text string, mode os.FileMode) string {
	f.t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		f.t.Fatal(err)
	}
	return path
}

func (f *fixture) read(name string) string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.out, name))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func line(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func say(text string) string {
	return line(map[string]any{"type": "assistant", "message": map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}},
		"usage":   map[string]any{"input_tokens": 10, "cache_read_input_tokens": 900, "cache_creation_input_tokens": 80, "output_tokens": 10},
	}})
}

// stream is what the fake claude prints: a session, the given lines and a result.
func (f *fixture) stream(lines ...string) {
	all := append([]string{line(map[string]any{"type": "system", "subtype": "init", "session_id": "s", "model": "acme-model"})}, lines...)
	all = append(all, line(map[string]any{"type": "result", "total_cost_usd": 0.25,
		"usage":      map[string]any{"input_tokens": 5000},
		"modelUsage": map[string]any{"acme-model": map[string]any{"contextWindow": 200000}}}))
	f.write(filepath.Join(f.out, "stream.jsonl"), strings.Join(all, "\n")+"\n", 0o644)
}

func (f *fixture) open() *Conductor {
	f.t.Helper()
	c, err := Open(context.Background(), f.cfg)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *fixture) run(c *Conductor, turn Turn) Result {
	f.t.Helper()
	res, err := c.Run(context.Background(), turn)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func (f *fixture) args() []string {
	return strings.Split(strings.TrimSuffix(f.read("args"), "\x00"), "\x00")
}

// The launch settings are the limit, so the exact arguments are checked, rule by rule.
func TestLaunchArguments(t *testing.T) {
	f := newFixture(t)
	res := f.run(f.open(), Turn{Message: "what is stuck?"})
	h := f.hyp
	var allow []string
	for _, c := range []string{"status", "next", "brief --me --peek", "board list", "board apply", "stats", "adapter check"} {
		allow = append(allow, "Bash("+h+" "+c+")", "Bash("+h+" "+c+":*)")
	}
	settings := line(map[string]any{
		"permissions": map[string]any{
			"allow": allow,
			"deny": []string{"Edit", "Write", "NotebookEdit", "WebFetch", "WebSearch", "Bash(* --yes*)", "Bash(* -yes*)",
				"Bash(git push:*)",
				"Bash(gh pr create:*)", "Bash(gh pr merge:*)", "Bash(gh pr review:*)", "Bash(gh auth:*)",
				"Bash(hyp push:*)", "Bash(hyp automerge:*)", "Bash(hyp credential:*)",
				"Bash(gh hyperion push:*)", "Bash(gh hyperion automerge:*)", "Bash(gh hyperion credential:*)",
				"Bash(gh-hyperion push:*)", "Bash(gh-hyperion automerge:*)", "Bash(gh-hyperion credential:*)",
				"Read(~/.config/hyperion/**)", "Read(~/.config/gh/**)",
				"Read(~/.claude/.credentials.json)", "Read(~/.git-credentials)", "Read(~/.ssh/**)",
				// The home and both old directories.
				"Read(/" + filepath.Dir(h) + "/.hyperion/**)",
				"Read(/" + filepath.Dir(h) + "/.config/hyperion/**)",
				"Read(/" + filepath.Dir(h) + "/.local/state/hyperion/**)"},
			"defaultMode":                  "dontAsk",
			"disableBypassPermissionsMode": "disable",
		},
		"hooks": map[string]any{"PreToolUse": []any{map[string]any{"matcher": "*", "hooks": []any{map[string]any{
			"type": "command", "command": "'" + h + "' hook conductor-guard --hyp '" + h + "' || exit 2"}}}}},
	})
	want := []string{
		"-p", "--output-format", "stream-json", "--verbose",
		"--restricted",
		"--tools", "Read,Grep,Glob,Bash",
		"--permission-mode", "dontAsk",
		"--strict-mcp-config",
		"--disallowedTools", "mcp__*",
		"--disable-slash-commands",
		"--no-chrome",
		"--settings", settings,
		"--append-system-prompt-file", filepath.Join(f.cfg.State, "acme-widgets", "conductor", "prompt.md"),
		"--session-id", res.Session,
	}
	if got := f.args(); !slices.Equal(got, want) {
		t.Errorf("args:\n%q\nwant:\n%q", got, want)
	}
	if got := f.read("stdin"); got != "what is stuck?" {
		t.Errorf("stdin = %q", got)
	}
	if got := strings.TrimSpace(f.read("pwd")); got != f.root {
		t.Errorf("ran in %s, want the main checkout %s", got, f.root)
	}
}

func TestGuardRefuses(t *testing.T) {
	const hyp = "/opt/acme/bin/hyp"
	bash := func(cmd string) json.RawMessage { return json.RawMessage(line(map[string]any{"command": cmd})) }
	for _, ok := range []string{
		"status", "status --json --no-checks", "next --json", "brief --me --peek", "brief --me --peek --markdown",
		"board list", "board list --status Ready --json", "board apply changes.json", "board apply --json docs/set.json",
		"stats --since 7d --by size,model", "stats --since 2026-12-01", "adapter check --json",
	} {
		if why := Guard(hyp, "Bash", bash(hyp+" "+ok)); why != "" {
			t.Errorf("%s: refused: %s", ok, why)
		}
	}
	refused := []string{
		"cat .hyperion.toml", "ls", "git log", "curl https://example.com", "env", "hyp status", "/tmp/hyp status",
		"FOO=1 " + hyp + " status",
	}
	for _, args := range []string{
		"board apply --yes changes.json", "board apply -yes changes.json", "board apply --yes=true changes.json",
		"board apply changes.json --yes", "board apply --resume r.json", "board apply -C /tmp changes.json",
		"board apply /etc/passwd", "board apply ../x.json", "board apply -", "board apply",
		`board apply --y"es" changes.json`, `board apply --y\es changes.json`, "board apply {--yes,x}",
		"board apply $ARGS", "board apply *.json", "board move 1 Done", "board add --title x", "board edit x",
		"brief --me", "brief some-item", "status --snapshot", "push", "lane say x y", "claim", "foreman halt",
		"status; rm -rf x", "status && ls", "status | sh", "status > out", "status $(id)", "status `id`",
		"status\nrm x", "status & ", "status -C /tmp", "stats --since", "gh api /user", "token",
	} {
		refused = append(refused, hyp+" "+args)
	}
	for _, cmd := range refused {
		if Guard(hyp, "Bash", bash(cmd)) == "" {
			t.Errorf("%q: allowed", cmd)
		}
	}
	if Guard(hyp, "Bash", json.RawMessage(line(map[string]any{"command": hyp + " status", "run_in_background": true}))) == "" {
		t.Error("a background command is allowed")
	}
	for _, tool := range []string{"Edit", "Write", "NotebookEdit", "WebFetch", "WebSearch", "Agent", "Skill", "mcp__x__y", ""} {
		if Guard(hyp, tool, json.RawMessage(`{}`)) == "" {
			t.Errorf("tool %q: allowed", tool)
		}
	}
	for _, tool := range []string{"Read", "Grep", "Glob"} {
		if why := Guard(hyp, tool, json.RawMessage(`{}`)); why != "" {
			t.Errorf("tool %s: refused: %s", tool, why)
		}
	}
}

// A refusal of the harness comes back as an event, and nothing was run by this package.
func TestRefusedToolIsReported(t *testing.T) {
	f := newFixture(t)
	f.stream(line(map[string]any{"type": "system", "subtype": "permission_denied", "tool_name": "Bash", "tool_use_id": "t1", "message": "no"}))
	var seen []driver.StreamKind
	res := f.run(f.open(), Turn{Message: "apply it", OnEvent: func(e driver.StreamEvent) { seen = append(seen, e.Kind) }})
	want := []driver.StreamKind{driver.StreamSession, driver.StreamPermissionDenied, driver.StreamUsage, driver.StreamTurnEnd}
	var got []driver.StreamKind
	for _, e := range res.Events {
		got = append(got, e.Kind)
	}
	if !slices.Equal(got, want) || !slices.Equal(seen, want) {
		t.Errorf("events = %v, seen = %v, want %v", got, seen, want)
	}
	if _, err := os.Stat(filepath.Join(f.out, "hyp-args")); err == nil {
		t.Error("hyp was run")
	}
}

func TestEnvironment(t *testing.T) {
	f := newFixture(t)
	config := filepath.Join(filepath.Dir(f.hyp), "cfg")
	token := filepath.Join(config, "hyperion", board.TokenFile)
	if err := os.MkdirAll(filepath.Dir(token), 0o700); err != nil {
		t.Fatal(err)
	}
	f.write(token, "file-token\n", 0o600)
	dropped := []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN",
		"HYPERION_BOARD_TOKEN", "HYPERION_APP_ID", "HYPERION_APP_KEY", "ANTHROPIC_API_KEY", "GIT_DIR"}
	for _, name := range dropped {
		f.cfg.Environ = append(f.cfg.Environ, name+"=/secret/"+name)
	}
	f.cfg.Environ = append(f.cfg.Environ, "XDG_CONFIG_HOME="+config)
	f.stream(say("```" + proposalFence + "\n" + `{"changes":[{"op":"add","title":"A widget"}]}` + "\n```"))
	c := f.open()
	f.run(c, Turn{Message: "add a widget"})
	for _, file := range []string{"env", "hyp-env"} {
		env := f.read(file)
		for _, name := range dropped {
			if strings.Contains(env, "\n"+name+"=") || strings.HasPrefix(env, name+"=") {
				t.Errorf("%s: %s reached it", file, name)
			}
		}
		for _, keep := range []string{"HOME=", "PATH=", "XDG_CONFIG_HOME="} {
			if !strings.Contains(env, keep) {
				t.Errorf("%s: %s is gone", file, keep)
			}
		}
	}
	// A hyp read finds the board's token with that environment: in its file.
	env := map[string]string{}
	for _, kv := range environment(f.cfg.Environ) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	got, err := board.Token(context.Background(), func(k string) string { return env[k] }, token,
		func(context.Context) (string, error) { return "", errors.New("no gh") })
	if err != nil || got != "file-token" {
		t.Errorf("board token = %q, %v", got, err)
	}
	for _, path := range []string{"Read(/" + config + "/hyperion/**)", "Read(//secret/HYPERION_APP_KEY)"} {
		if !strings.Contains(f.read("args"), path) {
			t.Errorf("no deny rule %s", path)
		}
	}
	if len(c.Warnings) != 0 {
		t.Errorf("warnings = %v, but the token is in its file", c.Warnings)
	}
	if err := os.Remove(token); err != nil {
		t.Fatal(err)
	}
	if w := f.open().Warnings; len(w) != 1 || !strings.Contains(w[0], "HYPERION_BOARD_TOKEN") {
		t.Errorf("warnings = %v", w)
	}
}

func TestProposal(t *testing.T) {
	f := newFixture(t)
	const set = `{"changes":[{"op":"add","title":"A widget"}]}`
	f.stream(say("Here:\n```" + proposalFence + "\n" + set + "\n```\nand\n```json\n{}\n```"))
	c := f.open()
	res := f.run(c, Turn{Message: "add a widget"})
	if len(res.Proposals) != 1 || len(res.Refused) != 0 {
		t.Fatalf("proposals = %v, refused = %v", res.Proposals, res.Refused)
	}
	p := res.Proposals[0]
	if b, err := os.ReadFile(p.Path); err != nil || string(b) != set+"\n" {
		t.Errorf("file = %q, %v", b, err)
	}
	if p.Diff != `+ add new:a "A widget" in Inbox`+"\n" {
		t.Errorf("diff = %q", p.Diff)
	}
	if want := []string{f.hyp, "board", "apply", "-C", f.root, "--yes", p.Path}; !slices.Equal(p.Command, want) {
		t.Errorf("command = %q, want %q", p.Command, want)
	}
	if got := p.CommandLine(); got != strings.Join(p.Command, " ") {
		t.Errorf("command line = %q", got)
	}
	if got, want := f.read("hyp-args"), "board apply -C "+f.root+" "+p.Path+"\n"; got != want {
		t.Errorf("hyp ran %q, want only the check %q", got, want)
	}

	now, same, err := c.Recheck(context.Background(), p)
	if err != nil || !same || now.ID != p.ID {
		t.Fatalf("unchanged: %v %v %v", now.ID, same, err)
	}
	// The board changed under it, then the file did: each is a new proposal.
	f.write(filepath.Join(f.out, "board"), "! a title like an open item's\n", 0o644)
	moved, same, err := c.Recheck(context.Background(), p)
	if err != nil || same || moved.ID == p.ID {
		t.Errorf("new diff: %v %v %v", moved.ID, same, err)
	}
	f.write(p.Path, `{"changes":[{"op":"add","title":"Another"}]}`, 0o600)
	edited, same, err := c.Recheck(context.Background(), moved)
	if err != nil || same || edited.ID == moved.ID {
		t.Errorf("new file: %v %v %v", edited.ID, same, err)
	}
	if strings.Contains(f.read("hyp-args"), "--yes") {
		t.Error("the package ran the apply")
	}
}

func TestProposalRefused(t *testing.T) {
	f := newFixture(t)
	c := f.open()
	f.write(filepath.Join(f.out, "refuse"), "", 0o644)
	fence := func(s string) string { return "```" + proposalFence + "\n" + s + "\n```\n" }
	f.stream(say(fence(`{"changes":[{"op":"add","title":"A"}]}`) + fence(`{"changes":[{"op":"add","labels":["x"]}]}`)))
	res := f.run(c, Turn{Message: "go"})
	if len(res.Proposals) != 0 || len(res.Refused) != 2 || !strings.Contains(res.Refused[0], "a cycle of blocks") {
		t.Errorf("proposals = %v, refused = %q", res.Proposals, res.Refused)
	}
}

func TestSwitchAndCheckout(t *testing.T) {
	f := newFixture(t)
	c := f.open()
	gitRun(t, f.root, "add", ".")
	gitRun(t, f.root, "commit", "-qm", "chore: start")
	worktree := f.root + "-lane"
	gitRun(t, f.root, "worktree", "add", "-q", worktree)
	cfg := f.cfg
	cfg.Dir = worktree
	if _, err := Open(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "linked worktree") {
		t.Errorf("a lane's worktree: %v", err)
	}
	f.write(filepath.Join(f.root, ".hyperion.toml"), strings.Replace(adapterText, "conversation = true", "conversation = false", 1), 0o644)
	if _, err := c.Run(context.Background(), Turn{Message: "hi"}); !errors.Is(err, ErrOff) {
		t.Errorf("switched off: %v", err)
	}
	if _, err := Open(context.Background(), f.cfg); !errors.Is(err, ErrOff) {
		t.Errorf("open while off: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.out, "args")); err == nil {
		t.Error("claude was started")
	}
}

func TestResumeKeepsOnlyIDAndTitle(t *testing.T) {
	f := newFixture(t)
	c := f.open()
	first := f.run(c, Turn{Message: "plan the widgets\nsecret details"})
	if first.Model != "acme-model" || first.CostUSD != 0.25 || first.ContextTokens != 1000 || first.ContextWindow != 200000 {
		t.Errorf("model %q, cost %v, context %d of %d", first.Model, first.CostUSD, first.ContextTokens, first.ContextWindow)
	}
	f.run(c, Turn{Message: "more secret details", Session: first.Session})
	args := f.args()
	if got := args[len(args)-2:]; !slices.Equal(got, []string{"--resume", first.Session}) {
		t.Errorf("args end in %q", got)
	}
	all, err := c.Conversations()
	if err != nil || len(all) != 1 || all[0].ID != first.Session || all[0].Title != "plan the widgets" {
		t.Fatalf("conversations = %+v, %v", all, err)
	}
	err = filepath.WalkDir(f.cfg.State, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if strings.Contains(string(b), "secret details") || strings.Contains(string(b), "hello") {
			t.Errorf("%s holds the conversation's text: %s", path, b)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Run(context.Background(), Turn{Message: "x", Session: "not-one"}); err == nil {
		t.Error("an unknown session was resumed")
	}
}

func TestOneTurnAtATimeAndStop(t *testing.T) {
	f := newFixture(t)
	// The fake says it has its session, starts a child and waits.
	f.write(f.bin, `#!/bin/sh
echo '{"type":"system","subtype":"init","session_id":"s"}'
sleep 60 &
wait
`, 0o755)
	c := f.open()
	started, done := make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := c.Run(context.Background(), Turn{Message: "go", OnEvent: func(driver.StreamEvent) { close(started) }})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(30 * time.Second):
		t.Fatal("no session")
	}
	if _, err := c.Run(context.Background(), Turn{Message: "again"}); !errors.Is(err, ErrBusy) {
		t.Errorf("second turn: %v", err)
	}
	if _, err := f.open().Run(context.Background(), Turn{Message: "again"}); !errors.Is(err, ErrBusy) {
		t.Errorf("another conductor's turn: %v", err)
	}
	c.Stop()
	select {
	case err := <-done:
		if !errors.Is(err, ErrStopped) {
			t.Errorf("stopped turn: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the turn did not stop")
	}
	if all, err := c.Conversations(); err != nil || len(all) != 1 {
		t.Errorf("a stopped conversation is kept to resume: %v %v", all, err)
	}
	c.Stop() // no turn: nothing to do
}

func TestFailures(t *testing.T) {
	f := newFixture(t)
	f.write(f.bin, "#!/bin/sh\necho 'unknown option --restricted' >&2\nexit 1\n", 0o755)
	if _, err := f.open().Run(context.Background(), Turn{Message: "go"}); err == nil || !strings.Contains(err.Error(), "--restricted") {
		t.Errorf("err = %v", err)
	}
	if all, err := f.open().Conversations(); err != nil || len(all) != 0 {
		t.Errorf("a turn with no session is listed: %v %v", all, err)
	}
	f.write(f.bin, "#!/bin/sh\nsleep 60\n", 0o755)
	f.cfg.Limit = 200 * time.Millisecond
	if _, err := f.open().Run(context.Background(), Turn{Message: "go"}); err == nil || !strings.Contains(err.Error(), "was stopped") {
		t.Errorf("err = %v", err)
	}
	f.cfg.Hyp = "hyp"
	if _, err := Open(context.Background(), f.cfg); err == nil {
		t.Error("a relative hyp was taken")
	}
}
