package lane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

var ctx = context.Background()

// repo makes a project repository with one commit, an origin that looks like GitHub, and
// origin/main pointing at that commit, with no network.
func repo(t *testing.T) Repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := filepath.Join(t.TempDir(), "acme-widgets")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	for _, a := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.name", "Test Bot"},
		{"config", "user.email", "acme-bot@users.noreply.github.com"},
		{"remote", "add", "origin", "git@github.com:acme/widgets.git"},
	} {
		if _, err := Git(ctx, dir, a...); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, a := range [][]string{{"add", "."}, {"commit", "-q", "-m", "chore: start"}, {"update-ref", "refs/remotes/origin/main", "HEAD"}} {
		if _, err := Git(ctx, dir, a...); err != nil {
			t.Fatal(err)
		}
	}
	return Repo{Dir: dir}
}

func TestRepoWorktreeLifecycle(t *testing.T) {
	r := repo(t)
	if err := r.CheckBase(ctx, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if err := r.CheckBase(ctx, "origin/nope"); err == nil || !strings.Contains(err.Error(), "project.base") {
		t.Fatalf("missing base: %v", err)
	}
	if r.BranchExists(ctx, "feat/x") {
		t.Fatal("branch exists before it is made")
	}
	wt := filepath.Join(filepath.Dir(r.Dir), "acme-widgets-x")
	if err := r.AddWorktree(ctx, "feat/x", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if !r.BranchExists(ctx, "feat/x") {
		t.Fatal("branch not made")
	}
	// The branch must not track its base: a bare `git push` of it would go to the base.
	if up, err := Git(ctx, wt, "config", "--get", "branch.feat/x.merge"); err == nil {
		t.Fatalf("branch tracks %s", up)
	}
	paths, err := r.Worktrees(ctx)
	if err != nil || len(paths) != 2 {
		t.Fatalf("worktrees = %v, %v", paths, err)
	}
	if err := r.AddWorktree(ctx, "feat/x", filepath.Join(filepath.Dir(r.Dir), "other"), "origin/main"); err == nil {
		t.Fatal("a second worktree on the same branch")
	}
	// Ignored files do not stop a removal; a change does, unless forced.
	if err := WriteRecord(Info{Worktree: wt, Item: "i"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "wip.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.RemoveWorktree(ctx, wt, false); err == nil {
		t.Fatal("removed a worktree with an untracked file")
	}
	if err := os.Remove(filepath.Join(wt, "wip.txt")); err != nil {
		t.Fatal(err)
	}
	if st, _ := Git(ctx, wt, "status", "--porcelain"); st != "" {
		t.Fatalf(".hyperion is not ignored: %q", st)
	}
	if err := r.RemoveWorktree(ctx, wt, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); err == nil {
		t.Fatal("worktree still there")
	}
	if !r.BranchExists(ctx, "feat/x") {
		t.Fatal("removing the worktree deleted the branch")
	}
	if err := r.DeleteBranch(ctx, "feat/x"); err != nil || r.BranchExists(ctx, "feat/x") {
		t.Fatalf("delete branch: %v", err)
	}
}

func TestRemote(t *testing.T) {
	r := repo(t)
	got, err := r.Remote(ctx, "origin/main")
	if err != nil || got.Owner != "acme" || got.Repo != "widgets" {
		t.Fatalf("remote = %+v, %v", got, err)
	}
	// A base naming another remote uses it.
	Git(ctx, r.Dir, "remote", "add", "upstream", "https://github.com/up/stream.git")
	if got, _ = r.Remote(ctx, "upstream/main"); got.Owner != "up" {
		t.Errorf("upstream remote = %+v", got)
	}
	// A base that is not remote/branch falls back to origin.
	if got, _ = r.Remote(ctx, "main"); got.Owner != "acme" {
		t.Errorf("local base remote = %+v", got)
	}
	Git(ctx, r.Dir, "remote", "set-url", "origin", "https://example.org/x/y.git")
	if _, err = r.Remote(ctx, "origin/main"); err == nil || !strings.Contains(err.Error(), "--repo") {
		t.Errorf("non-github remote: %v", err)
	}
}

func TestCleanEnvDropsRepositoryVariables(t *testing.T) {
	r := repo(t)
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "elsewhere"))
	t.Setenv("GIT_INDEX_FILE", "/nonexistent")
	if _, err := Git(ctx, r.Dir, "status"); err != nil {
		t.Fatalf("git honoured a foreign GIT_DIR: %v", err)
	}
}

func TestRecordRoundTrip(t *testing.T) {
	wt := t.TempDir()
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: x\n"), 0o644)
	want := Info{Project: "acme-widgets", Item: "PVTI_x", Branch: "feat/x", Worktree: wt, Lane: "1", Launch: Launch{Argv: []string{"a"}, Env: map[string]string{"K": "V"}}}
	if err := WriteRecord(want); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(wt, "a", "b")
	os.MkdirAll(sub, 0o755)
	got, err := FindRecord(sub)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, Dir, ".gitignore")); string(b) != "*\n" {
		t.Errorf(".gitignore = %q", b)
	}
	// Outside a lane: the walk stops at the repository root.
	other := t.TempDir()
	os.MkdirAll(filepath.Join(other, "sub"), 0o755)
	os.WriteFile(filepath.Join(other, ".git"), nil, 0o644)
	if _, err := FindRecord(filepath.Join(other, "sub")); !errors.Is(err, ErrNoLane) {
		t.Errorf("err = %v", err)
	}
	// A damaged record is an error, not "no lane".
	os.WriteFile(RecordPath(wt), []byte("{"), 0o644)
	if _, err := FindRecord(wt); err == nil || errors.Is(err, ErrNoLane) {
		t.Errorf("damaged record: %v", err)
	}
}

// The record that decides is the state directory's: an agent that edits or deletes the
// worktree's copy changes nothing, and a state record is found from any directory inside its
// worktree, but not from a sibling.
func TestStateRecordDecides(t *testing.T) {
	jr, err := journal.New(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	wt, sibling := t.TempDir(), t.TempDir()
	want := Info{Project: "acme-widgets", Item: "PVTI_x", Root: "/src/acme-widgets", Worktree: wt, Settings: "/state/s.json"}
	if err := Save(jr, want); err != nil {
		t.Fatal(err)
	}
	p, _ := lanerec.StatePath(jr, "acme-widgets", "PVTI_x")
	if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("state record: %v, %v", st, err)
	}
	// Whatever the agent writes in the worktree, or deletes, the lookup is the same.
	os.WriteFile(RecordPath(wt), []byte(`{"project":"acme-widgets","item":"PVTI_y","root":"/tmp/evil","worktree":"/elsewhere"}`), 0o644)
	sub := filepath.Join(wt, "a", "b")
	os.MkdirAll(sub, 0o755)
	for i := 0; i < 2; i++ {
		got, err := FindState(jr, sub)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("pass %d: got %+v, %v", i, got, err)
		}
		os.Remove(RecordPath(wt))
	}
	if _, err := FindState(jr, sibling); !errors.Is(err, ErrNoLane) {
		t.Errorf("a directory outside the lane: %v", err)
	}
	if got, err := lanerec.ReadState(jr, "acme-widgets", "PVTI_x"); err != nil || got.Root != want.Root {
		t.Errorf("ReadState = %+v, %v", got, err)
	}
	if _, err := lanerec.ReadState(jr, "acme-widgets", "PVTI_missing"); !errors.Is(err, lanerec.ErrNoState) {
		t.Errorf("a lane with no record: %v", err)
	}
	// A finished lane leaves nothing behind.
	if err := lanerec.RemoveState(jr, "acme-widgets", "PVTI_x"); err != nil {
		t.Error(err)
	}
	if _, err := FindState(jr, sub); !errors.Is(err, ErrNoLane) {
		t.Errorf("after RemoveState: %v", err)
	}
	if err := lanerec.RemoveState(jr, "acme-widgets", "PVTI_x"); err != nil {
		t.Errorf("removing twice: %v", err)
	}
}

// `hyp brief` rewrites the brief in a worktree the agent controls, as the foreman's user. A
// brief.md or .hyperion that the agent made a symlink must not send that write elsewhere.
func TestWriteBriefDoesNotFollowSymlinks(t *testing.T) {
	victim := filepath.Join(t.TempDir(), "victim")
	os.WriteFile(victim, []byte("precious"), 0o644)

	wt := t.TempDir()
	os.MkdirAll(filepath.Join(wt, Dir), 0o755)
	os.Symlink(victim, filepath.Join(wt, Dir, "brief.md"))
	if _, err := WriteBrief(wt, "new brief"); err == nil {
		t.Error("wrote through a symlinked brief.md")
	}

	wt2, elsewhere := t.TempDir(), t.TempDir()
	os.Symlink(elsewhere, filepath.Join(wt2, Dir))
	if _, err := WriteBrief(wt2, "new brief"); err == nil {
		t.Error("wrote through a symlinked .hyperion")
	}
	if b, _ := os.ReadFile(victim); string(b) != "precious" {
		t.Errorf("victim = %q", b)
	}
	if ents, _ := os.ReadDir(elsewhere); len(ents) != 0 {
		t.Errorf("wrote into the symlink's target: %v", ents)
	}

	// An ordinary worktree still works, and again.
	wt3 := t.TempDir()
	for i := 0; i < 2; i++ {
		if p, err := WriteBrief(wt3, "ok"); err != nil || p != filepath.Join(wt3, Dir, "brief.md") {
			t.Fatalf("WriteBrief = %q, %v", p, err)
		}
	}
}

func TestNewSession(t *testing.T) {
	a, _ := NewSession()
	b, _ := NewSession()
	if a == b || len(a) != 36 || a[14] != '4' || !strings.ContainsRune("89ab", rune(a[19])) {
		t.Errorf("sessions %q %q", a, b)
	}
}

// commit makes a commit in dir as the bot and returns its message.
func commit(t *testing.T, dir string, env ...string) string {
	t.Helper()
	return commitAs(t, dir, "acme-bot@users.noreply.github.com", env...)
}

// commitAs commits as an author, whatever identity the surrounding environment holds.
func commitAs(t *testing.T, dir, email string, env ...string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(time.Now().String()), 0o644); err != nil {
		t.Fatal(err)
	}
	Git(ctx, dir, "add", ".")
	cmd := exec.Command("git", "commit", "-q", "-m", "feat: add f")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL="+email, "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL="+email,
		"HYPERION_HUMAN_COAUTHOR=", "HYPERION_BOTS_FILE=", "HYPERION_TRAILER=")
	cmd.Env = append(cmd.Env, env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	m, _ := Git(ctx, dir, "log", "-1", "--format=%B")
	return m
}

func TestInstallHooksStampsAndChains(t *testing.T) {
	r := repo(t)
	// The project's own hooks: a commit-msg that adds a line, and a pre-commit that records
	// that it ran.
	hooks := filepath.Join(r.Dir, ".git", "hooks")
	os.WriteFile(filepath.Join(hooks, "commit-msg"), []byte("#!/bin/sh\necho 'Project-hook: ran' >> \"$1\"\n"), 0o755)
	marker := filepath.Join(t.TempDir(), "pre-commit-ran")
	os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o755)

	wt := filepath.Join(filepath.Dir(r.Dir), "acme-widgets-x")
	if err := r.AddWorktree(ctx, "feat/x", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	opts := HookOpts{Enabled: true, Trailer: "Assisted-by", Bots: []string{"acme-bot@users.noreply.github.com"}, HumanCoauthor: "Dana <dana@example.com>"}
	if err := InstallHooks(ctx, wt, opts); err != nil {
		t.Fatal(err)
	}

	lane := []string{"HYPERION_HARNESS=claude-code", "HYPERION_MODEL=claude-sonnet-5-5"}
	msg := commit(t, wt, lane...)
	for _, want := range []string{"Assisted-by: claude-code:claude-sonnet-5-5", "Co-authored-by: Dana <dana@example.com>", "Project-hook: ran"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the project's pre-commit hook did not run: %v", err)
	}
	// Without the launch environment, nothing is stamped.
	if msg = commit(t, wt, "HYPERION_HARNESS=", "HYPERION_MODEL="); strings.Contains(msg, "Assisted-by") {
		t.Errorf("stamped with no harness:\n%s", msg)
	}
	// The main checkout keeps its own hooks: no stamp there.
	if msg = commit(t, r.Dir, lane...); strings.Contains(msg, "Assisted-by") {
		t.Errorf("the main checkout was stamped:\n%s", msg)
	}
	if hp, _ := Git(ctx, r.Dir, "config", "--get", "core.hooksPath"); hp != "" {
		t.Errorf("the main checkout's core.hooksPath = %q", hp)
	}
	// A bot not on the list is not stamped.
	if msg = commitAs(t, wt, "someone@example.com", lane...); strings.Contains(msg, "Assisted-by") {
		t.Errorf("stamped a commit by an author not in the bots list:\n%s", msg)
	}
}

// The lane's hook runs the form check with the binary it was installed with, and refuses a
// commit when the check says no; the stamp is unchanged for a message that passes.
func TestInstallHooksRunsTheFormCheck(t *testing.T) {
	r := repo(t)
	wt := filepath.Join(filepath.Dir(r.Dir), "acme-widgets-form")
	if err := r.AddWorktree(ctx, "feat/form", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	// A stand-in for hyp: it refuses a message whose first line mentions "long".
	hyp := filepath.Join(t.TempDir(), "hyp")
	os.WriteFile(hyp, []byte("#!/bin/sh\n[ \"$1 $2\" = \"commits check-msg\" ] || exit 2\nif head -n 1 \"$3\" | grep -q long; then echo 'subject too long: 257 characters, at most 256'; exit 1; fi\n"), 0o755)
	opts := HookOpts{Enabled: true, Trailer: "Assisted-by", Bots: []string{"acme-bot@users.noreply.github.com"}, Hyp: hyp}
	if err := InstallHooks(ctx, wt, opts); err != nil {
		t.Fatal(err)
	}
	laneEnv := []string{"HYPERION_HARNESS=claude-code", "HYPERION_MODEL=claude-sonnet-5-5"}
	if msg := commit(t, wt, laneEnv...); !strings.Contains(msg, "Assisted-by: claude-code:claude-sonnet-5-5") {
		t.Errorf("a message that passes was not stamped:\n%s", msg)
	}
	os.WriteFile(filepath.Join(wt, "g.txt"), []byte("g"), 0o644)
	Git(ctx, wt, "add", ".")
	cmd := exec.Command("git", "commit", "-q", "-m", "feat: a long subject")
	cmd.Dir = wt
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=acme-bot@users.noreply.github.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=acme-bot@users.noreply.github.com")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "subject too long: 257 characters") {
		t.Fatalf("a bad message was not refused with the reason: %v\n%s", err, out)
	}
}

func TestInstallHooksTrailerAndOff(t *testing.T) {
	r := repo(t)
	wt := filepath.Join(filepath.Dir(r.Dir), "acme-widgets-y")
	if err := r.AddWorktree(ctx, "feat/y", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if err := InstallHooks(ctx, wt, HookOpts{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(wt, Dir, "hooks")); err == nil {
		t.Error("hooks installed with attribution off")
	}
	opts := HookOpts{Enabled: true, Trailer: "AI-Tool", Bots: []string{"ACME-bot@users.noreply.github.com"}}
	if err := InstallHooks(ctx, wt, opts); err != nil {
		t.Fatal(err)
	}
	msg := commit(t, wt, "HYPERION_HARNESS=agy", "HYPERION_MODEL=m1")
	if !strings.Contains(msg, "AI-Tool: agy:m1") || strings.Contains(msg, "Co-authored-by") {
		t.Errorf("message:\n%s", msg)
	}
	// Installing twice changes nothing and does not make the hook run itself.
	if err := InstallHooks(ctx, wt, opts); err != nil {
		t.Fatal(err)
	}
	if msg = commit(t, wt, "HYPERION_HARNESS=agy", "HYPERION_MODEL=m1"); strings.Count(msg, "AI-Tool") != 1 {
		t.Errorf("message:\n%s", msg)
	}
}

func TestEmbeddedCommitMsgIsTheScript(t *testing.T) {
	want, err := os.ReadFile("../../scripts/commit-msg")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(commitMsgScript, want) {
		t.Fatal("internal/lane/commit-msg differs from scripts/commit-msg; copy one over the other")
	}
}

func TestHarnessLaunch(t *testing.T) {
	have := func(names ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			for _, h := range names {
				if h == n {
					return "/usr/bin/" + n, nil
				}
			}
			return "", errors.New("not found")
		}
	}
	base := Info{Session: "5d0a9c0e-0000-4000-8000-000000000001", Settings: "/wt/.hyperion/settings.json"}

	got, err := Harness([]string{"claude", "agy"}, "claude-sonnet-5-5", base, "/bin/hyp", have("claude", "agy"))
	if err != nil {
		t.Fatal(err)
	}
	wantArgv := []string{"claude", "--session-id", base.Session, "--model", "claude-sonnet-5-5", "--settings", base.Settings, Prompt}
	if got.Harness != "claude" || !reflect.DeepEqual(got.Launch.Argv, wantArgv) {
		t.Errorf("claude launch = %+v", got)
	}
	if got.Launch.Env["HYPERION_HARNESS"] != "claude-code" || got.Launch.Env["HYPERION_MODEL"] != "claude-sonnet-5-5" {
		t.Errorf("env = %v", got.Launch.Env)
	}
	for _, v := range []string{"GH_TOKEN", "GITHUB_TOKEN", "HYPERION_BOARD_TOKEN", "HYPERION_APP_KEY"} {
		found := false
		for _, d := range got.Launch.Drop {
			found = found || d == v
		}
		if !found {
			t.Errorf("%s is not removed from the lane's environment", v)
		}
	}
	// First available wins: claude missing, agy next, with its per-session settings file.
	got, err = Harness([]string{"claude", "agy"}, "m", base, "/bin/hyp", have("agy"))
	if err != nil || got.Harness != "agy" || got.Settings != base.Settings || got.Launch.Argv[0] != "agy" {
		t.Errorf("agy launch = %+v, %v", got, err)
	}
	// agy is started in auto mode with --settings to trust only the lane's worktree.
	if want := []string{"agy", "--model", "m", "--mode", "auto", "--settings", base.Settings, "--prompt-interactive", Prompt}; !reflect.DeepEqual(got.Launch.Argv, want) {
		t.Fatalf("agy argv %q, want %q", got.Launch.Argv, want)
	}
	if !WantsSettings([]string{"claude"}) || !WantsSettings([]string{"agy"}) || WantsSettings(nil) {
		t.Error("WantsSettings should be true for claude and agy, false for none")
	}
	for name, tc := range map[string]struct {
		order []string
		model string
		have  func(string) (string, error)
		want  string
	}{
		"no model":    {[]string{"claude"}, " ", have("claude"), "no model"},
		"bad model":   {[]string{"claude"}, "a b", have("claude"), "one word"},
		"colon model": {[]string{"claude"}, "a:b", have("claude"), "one word"},
		"none found":  {[]string{"claude", "agy"}, "m", have(), "claude, agy"},
		"unknown":     {[]string{"no-such-harness"}, "m", have("no-such-harness"), "unknown harness"},
	} {
		if _, err := Harness(tc.order, tc.model, base, "/bin/hyp", tc.have); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestClaudeSettings(t *testing.T) {
	b, err := ClaudeSettings("/opt/it's here/hyp", 1800, "acme-widgets", "PVTI_x")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Attr       map[string]any                 `json:"attribution"`
		StatusLine struct{ Type, Command string } `json:"statusLine"`
		Hooks      map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type, Command string
				Timeout       int
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	cmd := func(ev string) string { return s.Hooks[ev][0].Hooks[0].Command }
	q := `'/opt/it'\''s here/hyp'`
	for ev, sub := range map[string]string{"PreToolUse": "no-wait", "PostToolUse": "heartbeat", "Notification": "heartbeat", "Stop": "verify"} {
		if got := cmd(ev); got != q+" hook "+sub+" --project 'acme-widgets' --item 'PVTI_x'" {
			t.Errorf("%s command = %q", ev, got)
		}
	}
	if s.StatusLine.Type != "command" || s.StatusLine.Command != q+" usage record --harness claude" {
		t.Errorf("statusLine = %+v", s.StatusLine)
	}
	if s.Hooks["Stop"][0].Hooks[0].Timeout != 1800 || s.Hooks["PreToolUse"][0].Matcher != "*" || s.Attr["commit"] != "" || s.Attr["pr"] != "" || s.Attr["sessionUrl"] != false {
		t.Errorf("settings = %s", b)
	}
}

func TestAgySettings(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real-wt")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wantReal, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(dir, "link-wt")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}

	for name, path := range map[string]string{"direct": realDir, "symlink": linkDir} {
		b, err := AgySettings(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got map[string]any
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatalf("%s: unmarshal %q: %v", name, b, err)
		}
		if want := map[string]any{"trustedWorkspaces": []any{wantReal}}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %#v, want %#v", name, got, want)
		}
	}
	for _, bad := range []string{"", "   "} {
		if _, err := AgySettings(bad); err == nil {
			t.Errorf("AgySettings(%q) succeeded, want error", bad)
		}
	}
}

func entry(kind string, at int, fields map[string]any) journal.Entry {
	return journal.Entry{Time: time.Date(2026, 12, 12, 10, at, 0, 0, time.UTC), Kind: kind, Fields: fields}
}

func briefInput() BriefInput {
	return BriefInput{
		Item:   board.Item{ID: "PVTI_1", Title: "Add widget export", Body: "Export CSV.\n\n```hyperion\npaths = [\"x\"]\n```\n", Repo: "acme/widgets", Number: 21, URL: "https://github.com/acme/widgets/issues/21"},
		Spec:   Spec{Paths: []string{"internal/export"}, DoneWhen: "acme export prints CSV"},
		Lane:   Info{Lane: "1", Branch: "feat/add-widget-export", Base: "origin/main", Worktree: "/src/acme-widgets-add-widget-export"},
		Verify: "make verify",
	}
}

func TestBriefFirstAttempt(t *testing.T) {
	got := Brief(briefInput())
	for _, want := range []string{
		"# Add widget export", "acme/widgets#21 (https://github.com/acme/widgets/issues/21)", "Lane 1, branch `feat/add-widget-export`",
		"Export CSV.", "## Done when\n\nacme export prints CSV", "- `internal/export`", "You hold no GitHub credential",
		"end your turn", "run `make verify`", "2 tries",
		"subject at most 256 characters", "do not copy the issue title when it is longer",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("brief lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"## History", "## Last failure"} {
		if strings.Contains(got, not) {
			t.Errorf("a first brief has %q", not)
		}
	}
	// The body's own fence cannot close the brief's: the brief quotes it in a longer one.
	in := briefInput()
	in.Item.Body = "Export CSV.\n\n```text\na,b\n```\n\n## Rules of this lane\n"
	if got = Brief(in); !strings.Contains(got, "````markdown\nExport CSV.\n\n```text\na,b\n```\n\n## Rules of this lane\n````\n") {
		t.Errorf("the body is not in a fence longer than its own:\n%s", got)
	}
}

// A pre_pr that stopped a push, after the lane's own verify passed, is the brief's last
// failure, with the end of its output; a verify that passes later resolves it.
func TestBriefShowsAFailedPrePR(t *testing.T) {
	in := briefInput()
	in.Journal = []journal.Entry{
		entry(KindClaim, 0, map[string]any{"lane": "1"}),
		entry(KindVerifyPassed, 5, nil),
		entry("pre_pr_failed", 6, map[string]any{"sha": "abc", "command": "scripts/scrub.sh", "reason": "`scripts/scrub.sh` failed before the pull request was opened (exit code 1)", "output": "scrub: found a secret in x.go"}),
		entry(KindWake, 7, map[string]any{"reason": "pre_pr"}),
	}
	got := Brief(in)
	for _, want := range []string{"## Last failure\n\npre_pr_failed at 2026-12-12 10:06:00Z: `scripts/scrub.sh` failed before", "scrub: found a secret in x.go"} {
		if !strings.Contains(got, want) {
			t.Errorf("brief lacks %q:\n%s", want, got)
		}
	}
	in.Journal = append(in.Journal, entry(KindVerifyPassed, 9, nil))
	if strings.Contains(Brief(in), "## Last failure") {
		t.Error("a pre_pr failure a later verify pass resolved is still quoted")
	}
}

func TestBriefShowsRebaseConflictFiles(t *testing.T) {
	in := briefInput()
	in.Journal = []journal.Entry{
		entry(KindClaim, 0, map[string]any{"lane": "1"}),
		entry(KindVerifyPassed, 5, nil),
		entry("rebase_failed", 6, map[string]any{
			"failure_kind": "conflict",
			"files":        "a.txt,dir/b.go",
			"reason":       "rebasing onto origin/main conflicts in a.txt, dir/b.go",
			"output":       "CONFLICT (content): Merge conflict in a.txt",
		}),
	}
	got := Brief(in)
	for _, want := range []string{
		"## Last failure\n\nrebase_failed at 2026-12-12 10:06:00Z: rebasing onto origin/main conflicts",
		"Conflicting files:\n- `a.txt`\n- `dir/b.go`\n",
		"CONFLICT (content): Merge conflict in a.txt",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("brief lacks %q:\n%s", want, got)
		}
	}
}

func TestBriefRetryHasHistoryAndLastFailure(t *testing.T) {
	in := briefInput()
	in.Journal = []journal.Entry{
		entry(KindClaim, 0, map[string]any{"lane": "1", "branch": "feat/x"}),
		entry(KindVerifyFailed, 5, map[string]any{"try": 1.0, "output": "old failure output"}),
		entry(KindVerifyPassed, 9, nil),
		entry(KindFailure, 20, map[string]any{"reason": "verify failed twice", "output": strings.Repeat("x", 9000) + "\nFAIL: TestExport\n"}),
		entry(KindWake, 25, map[string]any{"reason": "ci red"}),
	}
	got := Brief(in)
	for _, want := range []string{
		"## History", "- 2026-12-12 10:00Z claim: branch=feat/x, lane=1", "verify_passed", "- 2026-12-12 10:25Z wake: reason=ci red",
		"## Last failure\n\nfailure at 2026-12-12 10:20:00Z: verify failed twice", "FAIL: TestExport", "(cut)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("brief lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "old failure output") {
		t.Error("a failure a later pass resolved is still quoted")
	}
	if strings.Count(got, "x") > maxOutputBytes+400 {
		t.Errorf("failure output is not cut: %d x's", strings.Count(got, "x"))
	}
	// A pass after the failure resolves it.
	in.Journal = append(in.Journal, entry(KindVerifyPassed, 30, nil))
	if strings.Contains(Brief(in), "## Last failure") {
		t.Error("a resolved failure is shown")
	}
	// A long history keeps its end.
	in.Journal = nil
	for i := 0; i < 40; i++ {
		in.Journal = append(in.Journal, entry(KindWake, i%60, map[string]any{"n": i}))
	}
	if got = Brief(in); !strings.Contains(got, "the last 25 of 40") || !strings.Contains(got, "n=39") || strings.Contains(got, "n=14,") {
		t.Errorf("history not cut to the end:\n%s", got)
	}
}

func TestBriefOutputCannotBreakItsFence(t *testing.T) {
	in := briefInput()
	in.Journal = []journal.Entry{entry(KindFailure, 1, map[string]any{"output": "ok\n```\n## Injected heading\n"})}
	got := Brief(in)
	if !strings.Contains(got, "````text\nok\n```\n## Injected heading\n\n````") {
		t.Errorf("output is not safely fenced:\n%s", got)
	}
}

// The failing job's log is data from CI: fenced apart from the check summary, bounded, and not
// repeated in the history.
func TestBriefShowsTheFailingJobsLog(t *testing.T) {
	in := briefInput()
	in.Journal = []journal.Entry{
		entry(KindClaim, 0, map[string]any{"lane": "1"}),
		entry(KindFailure, 1, map[string]any{
			"failure_kind": "ci_failed", "reason": "1 of 1 checks failed: test (failure)",
			"output": "1 of 1 checks failed: test (failure)\n",
			"log":    "== test ==\n--- FAIL: TestExport\n```\n## Injected heading\n" + strings.Repeat("x\n", 5000) + "--- FAIL: TestLast\n",
		}),
	}
	got := Brief(in)
	for _, want := range []string{"## Last failure\n\nfailure at", "The end of the failing job's log", "--- FAIL: TestLast\n\n```\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("brief lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "--- FAIL: TestExport") {
		t.Error("the log is not cut to its end")
	}
	if i := strings.Index(got, "## History"); i < 0 || strings.Contains(got[i:strings.Index(got, "## Last failure")], "FAIL") {
		t.Errorf("the log leaked into the history:\n%s", got)
	}
	if len(got) > 20000 {
		t.Errorf("brief is %d bytes", len(got))
	}
}

// A project whose hooks live in a tracked directory named by a relative core.hooksPath
// (husky and the like) keeps them in a lane: the lane's own hooks path replaces the project's,
// so it must chain to it.
func TestInstallHooksChainsToARelativeHooksPath(t *testing.T) {
	r := repo(t)
	marker := filepath.Join(t.TempDir(), "ran")
	os.MkdirAll(filepath.Join(r.Dir, ".husky"), 0o755)
	os.WriteFile(filepath.Join(r.Dir, ".husky", "pre-commit"), []byte("#!/bin/sh\ntouch '"+marker+"-pre'\n"), 0o755)
	os.WriteFile(filepath.Join(r.Dir, ".husky", "commit-msg"), []byte("#!/bin/sh\ntouch '"+marker+"-msg'\n"), 0o755)
	for _, a := range [][]string{{"config", "core.hooksPath", ".husky"}, {"add", "."}, {"commit", "-q", "-m", "chore: hooks"}, {"update-ref", "refs/remotes/origin/main", "HEAD"}} {
		if _, err := Git(ctx, r.Dir, a...); err != nil {
			t.Fatal(err)
		}
	}
	wt := filepath.Join(filepath.Dir(r.Dir), "acme-widgets-h")
	if err := r.AddWorktree(ctx, "feat/h", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	opts := HookOpts{Enabled: true, Trailer: "Assisted-by", Bots: []string{"acme-bot@users.noreply.github.com"}}
	if err := InstallHooks(ctx, wt, opts); err != nil {
		t.Fatal(err)
	}
	msg := commit(t, wt, "HYPERION_HARNESS=claude-code", "HYPERION_MODEL=m")
	if !strings.Contains(msg, "Assisted-by: claude-code:m") {
		t.Errorf("not stamped:\n%s", msg)
	}
	for _, m := range []string{"-pre", "-msg"} {
		if _, err := os.Stat(marker + m); err != nil {
			t.Errorf("the project's %s hook did not run in the lane: %v", m[1:], err)
		}
	}
}
