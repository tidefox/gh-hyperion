package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const widgetTrailer = "\n\nAssisted-by: claude-code:claude-sonnet-5-5"

// rebaseEnv is a lane on feat/x, whose author gitIn writes as dana@example.com and the
// adapter lists as a bot, one commit ahead of main and already pushed (pull request 5), with
// a lane record and journal. Dana's commit holds a.txt.
type rebaseEnv struct {
	t       *testing.T
	lane    string
	remote  string
	api     *fakeAPI
	jr      *journal.Journal
	rec     lanerec.Info
	pushedA string // the lane's head when it was pushed
}

func newRebaseEnv(t *testing.T, verify string) *rebaseEnv {
	t.Helper()
	lane, remote, api := setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	toml := "[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\n[commands]\nverify = " + quote(verify) + "\n" +
		"[attribution]\nbots = [\"dana@example.com\"]\n"
	os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(toml), 0o644)
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Root: root, Worktree: lane, Branch: "feat/x"}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	e := &rebaseEnv{t: t, lane: lane, remote: remote, api: api, jr: jr, rec: rec}
	gitIn(t, lane, "reset", "-q", "--hard", "main")
	e.commit("a.txt", "one\n", "feat: add a"+widgetTrailer)
	passHead(t, jr, rec.Project, rec.Item, lane)
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", lane}, &out, &errb); code != 0 {
		t.Fatalf("push: %s", &errb)
	}
	e.pushedA = gitIn(t, lane, "rev-parse", "HEAD")
	api.perms, api.revoked = nil, 0
	return e
}

func quote(s string) string { b, _ := json.Marshal(s); return string(b) }

// commit writes a file in the lane and commits it.
func (e *rebaseEnv) commit(file, content, msg string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.lane, file), []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
	gitIn(e.t, e.lane, "add", file)
	gitIn(e.t, e.lane, "commit", "-q", "-m", msg)
}

// mainMoves puts a commit on the default branch of the local "GitHub", as a merge would.
func (e *rebaseEnv) mainMoves(file, content string) string {
	return pushFile(e.t, e.remote, "main", file, content, "feat: change "+file)
}

func pushFile(t *testing.T, remote, branch, file, content, msg string) string {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, filepath.Dir(other), "clone", "-q", "-b", branch, remote, other)
	os.WriteFile(filepath.Join(other, file), []byte(content), 0o644)
	gitIn(t, other, "add", file)
	gitIn(t, other, "commit", "-q", "-m", msg)
	gitIn(t, other, "push", "-q", "origin", branch)
	return gitIn(t, other, "rev-parse", "HEAD")
}

func (e *rebaseEnv) rebase() (rebaseResult, int, string) {
	e.t.Helper()
	var out, errb bytes.Buffer
	code := run([]string{"rebase", "-C", e.lane, "--json"}, &out, &errb)
	var res rebaseResult
	if code == 0 || code == rebaseFailedExit {
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			e.t.Fatalf("code %d, out %q, err %q: %v", code, &out, &errb, err)
		}
	}
	if strings.Contains(out.String()+errb.String(), fakeToken) {
		e.t.Fatal("the token reached the output")
	}
	return res, code, errb.String()
}

func (e *rebaseEnv) head() string { return gitIn(e.t, e.lane, "rev-parse", "HEAD") }
func (e *rebaseEnv) remoteBranch() string {
	return gitIn(e.t, e.remote, "rev-parse", "refs/heads/feat/x")
}

func (e *rebaseEnv) kinds() []string {
	es, _ := e.jr.Read(e.rec.Project, e.rec.Item)
	var out []string
	for _, x := range es {
		out = append(out, x.Kind)
	}
	return out
}

// notMidRebase fails if git thinks a rebase is in progress, which a lane must never be woken into.
func (e *rebaseEnv) notMidRebase() {
	e.t.Helper()
	for _, d := range []string{"rebase-merge", "rebase-apply"} {
		p := gitIn(e.t, e.lane, "rev-parse", "--git-path", d)
		if !filepath.IsAbs(p) {
			p = filepath.Join(e.lane, p)
		}
		if _, err := os.Stat(p); err == nil {
			e.t.Fatalf("%s exists: the branch was left mid-rebase", d)
		}
	}
	if gitIn(e.t, e.lane, "status", "--porcelain", "--untracked-files=no") != "" {
		e.t.Fatal("the worktree was left dirty")
	}
}

// Main moved without touching the lane's files: the branch is rebased, verified, pushed over
// the old one, and keeps its trailer. The verify sees the rebased tree and no credential, and
// a hook of the lane's does not run.
func TestRebaseCleanPushesTheRebasedBranch(t *testing.T) {
	e := newRebaseEnv(t, `test -f main.txt && test -f a.txt && test -z "$HYPERION_APP_KEY$HYPERION_APP_ID$GH_TOKEN"`)
	t.Setenv("GH_TOKEN", "ghp_not_for_verify")
	hooks := filepath.Join(e.lane, ".git", "hooks")
	os.MkdirAll(hooks, 0o755)
	for _, h := range []string{"pre-rebase", "post-rewrite", "post-checkout", "reference-transaction"} {
		os.WriteFile(filepath.Join(hooks, h), []byte("#!/bin/sh\necho hook ran >&2\nexit 1\n"), 0o755)
	}
	main := e.mainMoves("main.txt", "main\n")

	res, code, errs := e.rebase()
	if code != 0 || res.Outcome != rebaseDone {
		t.Fatalf("code %d, result %+v, err %q", code, res, errs)
	}
	if res.From != e.pushedA || res.Head != e.head() || res.Head == e.pushedA {
		t.Fatalf("result %+v, head %s", res, e.head())
	}
	if gitIn(t, e.lane, "rev-parse", "HEAD~1") != main {
		t.Fatal("the branch is not on the new main")
	}
	if got := e.remoteBranch(); got != e.head() {
		t.Fatalf("GitHub's branch is at %s, want %s", got, e.head())
	}
	msg := gitIn(t, e.lane, "log", "-1", "--format=%B")
	if !strings.Contains(msg, "Assisted-by: claude-code:claude-sonnet-5-5") || strings.Contains(msg, "Signed-off-by") {
		t.Fatalf("message after the rebase: %q", msg)
	}
	if gitIn(t, e.lane, "log", "-1", "--format=%ae") != "dana@example.com" {
		t.Fatal("the author changed")
	}
	// One token to read main, one to push, one for the pull request, each revoked.
	if len(e.api.perms) != 3 || e.api.perms[0]["contents"] != "read" || e.api.perms[1]["contents"] != "write" || e.api.revoked != 3 {
		t.Fatalf("tokens %v, revoked %d", e.api.perms, e.api.revoked)
	}
	es, _ := e.jr.Read(e.rec.Project, e.rec.Item)
	var push, rebase journal.Entry
	for _, x := range es {
		switch x.Kind {
		case "push":
			push = x
		case "rebase":
			rebase = x
		}
	}
	if push.Fields["sha"] != res.Head || push.Fields["pr"] != float64(5) || rebase.Fields["sha"] != res.Head ||
		rebase.Fields["from"] != e.pushedA || rebase.Fields["onto"] != main {
		t.Fatalf("journal %+v", es)
	}
	if foreman.PRNumber(es) != 5 {
		t.Fatal("the foreman cannot find the pull request after the rebase")
	}
	if since, ok := foreman.SinceFor(es, res.Head); !ok || since.Source != "push" {
		t.Fatalf("the clock for the new head: %+v, %v", since, ok)
	}

	// Run again: nothing left to do, and no force push.
	e.api.perms = nil
	res, code, _ = e.rebase()
	if code != 0 || res.Outcome != rebaseUpToDate || len(e.api.perms) != 1 {
		t.Fatalf("again: code %d, %+v, tokens %v", code, res, e.api.perms)
	}
}

// A branch that already holds main is left alone: no rewrite, no push, no restarted CI.
func TestRebaseUpToDateDoesNothing(t *testing.T) {
	e := newRebaseEnv(t, "false") // would fail if it ran
	res, code, errs := e.rebase()
	if code != 0 || res.Outcome != rebaseUpToDate || res.Head != e.pushedA {
		t.Fatalf("code %d, %+v, err %q", code, res, errs)
	}
	if e.head() != e.pushedA || e.remoteBranch() != e.pushedA {
		t.Fatal("the branch moved")
	}
	if len(e.api.perms) != 1 || e.api.perms[0]["contents"] != "read" {
		t.Fatalf("tokens %v: only the fetch's read token is wanted", e.api.perms)
	}
	if got := strings.Join(e.kinds(), ","); got != "verify_passed,push" {
		t.Fatalf("journal %s", got)
	}
}

// A conflict is not resolved: the branch is as it was, nothing is pushed or minted for a
// push, the files are named, and the journal says what a woken lane should read.
func TestRebaseConflictLeavesTheBranchAndNamesTheFiles(t *testing.T) {
	e := newRebaseEnv(t, "true")
	before, onGitHub := e.head(), e.remoteBranch()
	e.mainMoves("a.txt", "theirs\n") // the lane added a.txt too

	res, code, errs := e.rebase()
	if code != rebaseFailedExit || res.Outcome != "failed" || res.Kind != "conflict" || res.Next != "wake" {
		t.Fatalf("code %d, %+v, err %q", code, res, errs)
	}
	if strings.Join(res.Files, ",") != "a.txt" || !strings.Contains(res.Reason, "conflicts in a.txt") {
		t.Fatalf("files %v, reason %q", res.Files, res.Reason)
	}
	if e.head() != before || e.remoteBranch() != onGitHub {
		t.Fatal("the branch moved")
	}
	e.notMidRebase()
	if len(e.api.perms) != 1 {
		t.Fatalf("tokens %v: a conflict mints only the read token", e.api.perms)
	}
	es, _ := e.jr.Read(e.rec.Project, e.rec.Item)
	last := es[len(es)-1]
	if last.Kind != "rebase_failed" || last.Fields["failure_kind"] != "conflict" || last.Fields["files"] != "a.txt" ||
		!strings.Contains(last.Fields["output"].(string), "CONFLICT") {
		t.Fatalf("journal %+v", last)
	}

	// Two wakes spent: the next answer is a human.
	for i := 0; i < 2; i++ {
		if _, err := foreman.RecordWake(e.jr, e.rec.Project, e.rec.Item, "conflict", "test"); err != nil {
			t.Fatal(err)
		}
	}
	res, code, _ = e.rebase()
	if code != rebaseFailedExit || res.Next != "needs-you" {
		t.Fatalf("after the budget: code %d, %+v", code, res)
	}
}

// A rebase that is clean but breaks the build is not pushed, and the branch is put back.
func TestRebaseVerifyFailureRestoresTheBranch(t *testing.T) {
	e := newRebaseEnv(t, "echo the build is broken; exit 7")
	e.mainMoves("main.txt", "main\n")
	res, code, errs := e.rebase()
	if code != rebaseFailedExit || res.Kind != "verify_failed" || res.Next != "wake" || !strings.Contains(res.Reason, "exit code 7") {
		t.Fatalf("code %d, %+v, err %q", code, res, errs)
	}
	if e.head() != e.pushedA || e.remoteBranch() != e.pushedA {
		t.Fatal("the branch moved")
	}
	e.notMidRebase()
	if len(e.api.perms) != 1 {
		t.Fatalf("tokens %v: nothing may be pushed after a failed verify", e.api.perms)
	}
	es, _ := e.jr.Read(e.rec.Project, e.rec.Item)
	last := es[len(es)-1]
	if last.Kind != "rebase_failed" || !strings.Contains(last.Fields["output"].(string), "the build is broken") {
		t.Fatalf("journal %+v", last)
	}
	for _, k := range e.kinds() {
		if k == "verify_failed" {
			t.Fatal("a failed rebase verify was counted as the Stop hook's tries")
		}
	}
}

// A bot's commit with no trailer is not pushed by a rebase either.
func TestRebaseChecksAttributionAfterwards(t *testing.T) {
	e := newRebaseEnv(t, "true")
	e.commit("c.txt", "c\n", "feat: add c without a trailer")
	e.mainMoves("main.txt", "main\n")
	res, code, errs := e.rebase()
	if code != rebaseFailedExit || res.Kind != "attribution" || res.Next != "needs-you" {
		t.Fatalf("code %d, %+v, err %q", code, res, errs)
	}
	if e.remoteBranch() != e.pushedA || e.head() == "" || len(e.api.perms) != 1 {
		t.Fatalf("pushed: tokens %v", e.api.perms)
	}
	e.notMidRebase()
	if !strings.Contains(gitIn(t, e.lane, "log", "--format=%s", "main..HEAD"), "without a trailer") ||
		gitIn(t, e.lane, "rev-list", "--count", "main..HEAD") != "2" {
		t.Fatal("the branch was not put back")
	}
}

// Someone added a commit to the pull request: the force is refused, the branch is put back
// so it matches what hyp last pushed, and the failed push is journaled.
func TestRebasePushRefusedRestoresTheBranch(t *testing.T) {
	e := newRebaseEnv(t, "true")
	e.mainMoves("main.txt", "main\n")
	theirs := pushFile(t, e.remote, "feat/x", "review.txt", "r\n", "fix: review suggestion")
	_, code, errs := e.rebase()
	if code != 1 || !strings.Contains(errs, "moved on GitHub") {
		t.Fatalf("code %d, err %q", code, errs)
	}
	if e.head() != e.pushedA || e.remoteBranch() != theirs {
		t.Fatal("the branches are not as they were")
	}
	e.notMidRebase()
	if es := e.kinds(); es[len(es)-1] != "push_failed" {
		t.Fatalf("journal %v", es)
	}
}

// The push landed but GitHub failed the pull request step: the branch stays at what is on
// GitHub, not at the head before the rebase, and the rebase is journaled.
func TestRebasePushedThenPullRequestStepFailsKeepsTheBranch(t *testing.T) {
	e := newRebaseEnv(t, "true")
	e.mainMoves("main.txt", "main\n")
	e.api.failPRs = true
	_, code, errs := e.rebase()
	if code != 1 || !strings.Contains(errs, "was pushed at") {
		t.Fatalf("code %d, err %q", code, errs)
	}
	if e.head() == e.pushedA || e.head() != e.remoteBranch() || e.head() != gitIn(t, e.lane, "rev-parse", "refs/remotes/origin/feat/x") {
		t.Fatal("the branch is not where it was pushed")
	}
	e.notMidRebase()
	if got := strings.Join(e.kinds(), ","); !strings.Contains(got, "rebase") || strings.Contains(got, "rebase_failed") {
		t.Fatalf("journal %s", got)
	}
}

func TestRebaseRefuses(t *testing.T) {
	e := newRebaseEnv(t, "true")
	e.mainMoves("main.txt", "main\n")
	// Uncommitted work.
	os.WriteFile(filepath.Join(e.lane, "a.txt"), []byte("edited\n"), 0o644)
	if _, code, errs := e.rebase(); code != 1 || !strings.Contains(errs, "uncommitted") {
		t.Fatalf("dirty: code %d, err %q", code, errs)
	}
	gitIn(t, e.lane, "checkout", "-q", "--", "a.txt")

	// Another branch than the lane's.
	gitIn(t, e.lane, "switch", "-q", "-c", "feat/other")
	if _, code, errs := e.rebase(); code != 1 || !strings.Contains(errs, "lane's branch is feat/x") {
		t.Fatalf("other branch: code %d, err %q", code, errs)
	}
	gitIn(t, e.lane, "switch", "-q", "feat/x")

	// A rebase already under way.
	os.MkdirAll(filepath.Join(e.lane, ".git", "rebase-merge"), 0o755)
	if _, code, errs := e.rebase(); code != 1 || !strings.Contains(errs, "middle of a git operation") {
		t.Fatalf("mid-rebase: code %d, err %q", code, errs)
	}
	os.Remove(filepath.Join(e.lane, ".git", "rebase-merge"))

	// A branch hyp never pushed has no pull request to bring up to date.
	gitIn(t, e.lane, "update-ref", "-d", "refs/remotes/origin/feat/x")
	if _, code, errs := e.rebase(); code != 1 || !strings.Contains(errs, "not been pushed") {
		t.Fatalf("never pushed: code %d, err %q", code, errs)
	}
	if e.head() != e.pushedA || e.remoteBranch() != e.pushedA || len(e.api.perms) != 0 {
		t.Fatal("a refused rebase touched something")
	}
}

func TestRebaseOutsideALane(t *testing.T) {
	e := newRebaseEnv(t, "true")
	lanerec.RemoveState(e.jr, e.rec.Project, e.rec.Item)
	if _, code, errs := e.rebase(); code != 1 || !strings.Contains(errs, "not in a lane") {
		t.Fatalf("code %d, err %q", code, errs)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"rebase", "extra"}, &out, &errb); code != 2 {
		t.Fatalf("usage: code %d", code)
	}
}

func TestRebaseRefusesRecentHeartbeat(t *testing.T) {
	e := newRebaseEnv(t, "true")
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })
	e.mainMoves("main.txt", "main\n")

	beat := func(b hook.Beat) {
		t.Helper()
		if err := hook.WriteBeat(e.jr, e.rec, b); err != nil {
			t.Fatal(err)
		}
	}

	// Active PostToolUse heartbeat: refused before any token is minted.
	beat(hook.Beat{Time: now.Add(-30 * time.Second), Event: "PostToolUse", Tool: "Edit"})
	if _, code, errs := e.rebase(); code != 1 || !strings.Contains(errs, "appears to be working") || len(e.api.perms) != 0 {
		t.Fatalf("recent PostToolUse: code %d, err %q, perms %v", code, errs, e.api.perms)
	}

	// Active verify_start stays refused across lane_turn_minutes (default 30m).
	beat(hook.Beat{Time: now.Add(-15 * time.Minute), Event: "verify_start"})
	if _, code, errs := e.rebase(); code != 1 || !strings.Contains(errs, "appears to be working") || len(e.api.perms) != 0 {
		t.Fatalf("recent verify_start: code %d, err %q, perms %v", code, errs, e.api.perms)
	}

	// Corrupt heartbeat file fails closed.
	p, err := e.jr.File(e.rec.Project, e.rec.Item, ".heartbeat")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, code, errs := e.rebase(); code != 1 || !strings.Contains(errs, "heartbeat cannot be read") || len(e.api.perms) != 0 {
		t.Fatalf("corrupt beat: code %d, err %q, perms %v", code, errs, e.api.perms)
	}

	// A Stop beat followed by a recent wake means the lane is starting a new turn: refused.
	beat(hook.Beat{Time: now.Add(-2 * time.Minute), Event: "Stop"})
	e.jr.Now = func() time.Time { return now.Add(-time.Minute) }
	if _, err := e.jr.Append(e.rec.Project, e.rec.Item, lanerec.KindWake, map[string]any{"failure_kind": "conflict"}); err != nil {
		t.Fatal(err)
	}
	if _, code, errs := e.rebase(); code != 1 || !strings.Contains(errs, "was woken") || len(e.api.perms) != 0 {
		t.Fatalf("woken after Stop: code %d, err %q, perms %v", code, errs, e.api.perms)
	}

	// A fresh Stop after the wake says the turn ended: rebase proceeds.
	beat(hook.Beat{Time: now.Add(-5 * time.Second), Event: "Stop"})
	res, code, errs := e.rebase()
	if code != 0 || res.Outcome != rebaseDone {
		t.Fatalf("after Stop: code %d, %+v, err %q", code, res, errs)
	}

	// Stale PostToolUse past the frozen window is allowed.
	e.mainMoves("main2.txt", "main2\n")
	beat(hook.Beat{Time: now.Add(-foreman.DefaultFrozen - time.Minute), Event: "PostToolUse", Tool: "Edit"})
	res, code, errs = e.rebase()
	if code != 0 || res.Outcome != rebaseDone {
		t.Fatalf("stale beat: code %d, %+v, err %q", code, res, errs)
	}

	// Recent idle_prompt notification is allowed.
	e.mainMoves("main3.txt", "main3\n")
	beat(hook.Beat{Time: now.Add(-5 * time.Second), Event: "Notification", NotificationType: hook.IdlePrompt})
	res, code, errs = e.rebase()
	if code != 0 || res.Outcome != rebaseDone {
		t.Fatalf("idle_prompt: code %d, %+v, err %q", code, res, errs)
	}
}

// After hyp rebase fails with a conflict, origin/main in the worktree is already fetched so
// the woken lane can rebase and resolve the conflict itself; plain hyp push is refused as
// non-fast-forward, and the foreman's leased hyp push --force updates the remote branch.
func TestRebaseConflictLaneResolvesAndForcePushSucceeds(t *testing.T) {
	e := newRebaseEnv(t, "true")
	main2 := e.mainMoves("a.txt", "theirs\n")

	res, code, errs := e.rebase()
	if code != rebaseFailedExit || res.Kind != "conflict" {
		t.Fatalf("rebase conflict: code %d, %+v, err %q", code, res, errs)
	}
	if got := gitIn(t, e.lane, "rev-parse", "refs/remotes/origin/main"); got != main2 {
		t.Fatalf("origin/main was not fetched for the lane: got %s, want %s", got, main2)
	}

	// Lane runs git rebase origin/main, resolves a.txt, and continues.
	if out, err := lane.Git(context.Background(), e.lane, "rebase", "origin/main"); err == nil {
		t.Fatalf("expected conflict during lane rebase, got success:\n%s", out)
	}
	if err := os.WriteFile(filepath.Join(e.lane, "a.txt"), []byte("resolved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, e.lane, "add", "a.txt")
	t.Setenv("GIT_EDITOR", "true")
	gitIn(t, e.lane, "rebase", "--continue")
	rebasedHead := e.head()
	if rebasedHead == e.pushedA || gitIn(t, e.lane, "rev-parse", "HEAD~1") != main2 {
		t.Fatalf("lane did not rebase onto main2: head %s", rebasedHead)
	}
	passHead(t, e.jr, e.rec.Project, e.rec.Item, e.lane)

	// Plain push is refused as non-fast-forward.
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", e.lane}, &out, &errb); code == 0 {
		t.Fatalf("plain push should be refused as non-fast-forward, out %q", &out)
	}

	// Leased force push succeeds and updates the remote branch.
	out.Reset()
	errb.Reset()
	if code := run([]string{"push", "-C", e.lane, "--force"}, &out, &errb); code != 0 {
		t.Fatalf("forced push: code %d, out %q, err %q", code, &out, &errb)
	}
	if got := e.remoteBranch(); got != rebasedHead {
		t.Fatalf("remote branch is %s, want %s", got, rebasedHead)
	}
}
