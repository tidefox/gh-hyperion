package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/push"
)

// sweepFakeGH serves canned GraphQL answers from testdata/sweep/ keyed by branch name.
type sweepFakeGH struct {
	t      *testing.T
	mu     sync.Mutex
	routes map[string]sweepRoute
	onPR   func(branch string) // optional hook to mutate repo mid-sweep (e.g. move a branch)
}

type sweepRoute struct {
	fixture string // filename in testdata/sweep/
	headSHA string // replaces HEAD_SHA in fixture
	fail    bool   // returns 502 Bad Gateway
}

func newSweepFakeGH(t *testing.T) *sweepFakeGH {
	t.Helper()
	f := &sweepFakeGH{t: t, routes: map[string]sweepRoute{}}
	srv := httptest.NewServer(f)
	oldAPI, oldGh := apiBase, ghToken
	apiBase = srv.URL
	ghToken = func(context.Context) (string, error) { return "", fmt.Errorf("gh must not run") }
	t.Cleanup(func() { srv.Close(); apiBase, ghToken = oldAPI, oldGh })
	t.Setenv("HYPERION_APP_ID", "")
	t.Setenv(board.TokenEnv, boardtest.Token)
	return f
}

func (f *sweepFakeGH) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+boardtest.Token {
		w.WriteHeader(401)
		return
	}
	if r.Method != "POST" || r.URL.Path != "/graphql" {
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
		return
	}
	b, _ := io.ReadAll(r.Body)
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.Unmarshal(b, &req); err != nil {
		f.t.Errorf("bad graphql body: %v", err)
		w.WriteHeader(400)
		return
	}
	if !strings.Contains(req.Query, "pullRequests(") {
		data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "sweep", "repo_default.json"))
		if err != nil {
			f.t.Error(err)
		}
		w.Write(data)
		return
	}
	branch, _ := req.Variables["branch"].(string)
	if f.onPR != nil {
		f.onPR(branch)
	}
	rt, ok := f.routes[branch]
	if !ok {
		rt = sweepRoute{fixture: "pr_none.json"}
	}
	if rt.fail {
		w.WriteHeader(502)
		fmt.Fprint(w, `{"message": "Bad Gateway"}`)
		return
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "sweep", rt.fixture))
	if err != nil {
		f.t.Error(err)
		w.WriteHeader(500)
		return
	}
	if rt.headSHA != "" {
		data = []byte(strings.ReplaceAll(string(data), "HEAD_SHA", rt.headSHA))
	}
	w.Write(data)
}

type sweepCLIEnv struct {
	root   string
	remote string
	gh     *sweepFakeGH
}

func newSweepCLIEnv(t *testing.T) *sweepCLIEnv {
	t.Helper()
	base := t.TempDir()
	remote := filepath.Join(base, "origin.git")
	ctx := context.Background()
	if _, err := lane.Git(ctx, base, "init", "--bare", "-q", "-b", "main", remote); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "acme-widgets")
	if _, err := lane.Git(ctx, base, "clone", "-q", remote, root); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{{"user.name", "Dana"}, {"user.email", "dana@example.com"}, {"commit.gpgsign", "false"}} {
		if _, err := lane.Git(ctx, root, "config", kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
	adapter := "[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\nbase = \"origin/main\"\n[commands]\nverify = \"true\"\n"
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(adapter), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".env\ndist/\n*.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(ctx, root, "add", ".hyperion.toml", ".gitignore"); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(ctx, root, "commit", "-q", "-m", "chore: init"); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(ctx, root, "push", "-q", "-u", "origin", "main"); err != nil {
		t.Fatal(err)
	}
	// Point origin at github.com as a real Hyperion repo does, and route pushURL to the local bare remote.
	if _, err := lane.Git(ctx, root, "remote", "set-url", "origin", "https://github.com/acme/widgets.git"); err != nil {
		t.Fatal(err)
	}
	oldURL := pushURL
	pushURL = func(push.Remote) string { return remote }
	t.Cleanup(func() { pushURL = oldURL })

	return &sweepCLIEnv{root: root, remote: remote, gh: newSweepFakeGH(t)}
}

func (e *sweepCLIEnv) addWT(t *testing.T, branch, msg string) (wt, sha string) {
	t.Helper()
	ctx := context.Background()
	wt = filepath.Join(filepath.Dir(e.root), "wt-"+strings.ReplaceAll(branch, "/", "-"))
	if err := (lane.Repo{Dir: e.root}).AddWorktree(ctx, branch, wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(ctx, wt, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", msg); err != nil {
		t.Fatal(err)
	}
	sha, err := (lane.Repo{Dir: e.root}).BranchTip(ctx, branch)
	if err != nil {
		t.Fatal(err)
	}
	return wt, sha
}

func (e *sweepCLIEnv) pushToRemote(t *testing.T, branch string) {
	t.Helper()
	ctx := context.Background()
	if _, err := lane.Git(ctx, e.root, "push", "-q", e.remote, "refs/heads/"+branch+":refs/heads/"+branch); err != nil {
		t.Fatal(err)
	}
	sha, err := (lane.Repo{Dir: e.root}).BranchTip(ctx, branch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(ctx, e.root, "update-ref", "refs/remotes/origin/"+branch, sha); err != nil {
		t.Fatal(err)
	}
}

func TestLaneSweepEndToEnd(t *testing.T) {
	e := newSweepCLIEnv(t)
	ctx := context.Background()
	repo := lane.Repo{Dir: e.root}

	// Merged and clean (with plain build output): should be removed.
	wtMerged, shaMerged := e.addWT(t, "feat/merged", "feat: merged")
	os.MkdirAll(filepath.Join(wtMerged, "dist"), 0o755)
	os.WriteFile(filepath.Join(wtMerged, "dist", "bundle.js"), []byte("x"), 0o644)
	e.gh.routes["feat/merged"] = sweepRoute{fixture: "pr_merged.json", headSHA: shaMerged}

	// Keep cases:
	wtOpen, shaOpen := e.addWT(t, "feat/open", "feat: open")
	e.gh.routes["feat/open"] = sweepRoute{fixture: "pr_open.json", headSHA: shaOpen}

	wtMergedAndOpen, shaMergedAndOpen := e.addWT(t, "feat/reopened", "feat: reopened")
	e.gh.routes["feat/reopened"] = sweepRoute{fixture: "pr_merged_and_open.json", headSHA: shaMergedAndOpen}

	wtClosed, shaClosed := e.addWT(t, "feat/closed", "feat: closed")
	e.gh.routes["feat/closed"] = sweepRoute{fixture: "pr_closed.json", headSHA: shaClosed}

	wtNoPR, _ := e.addWT(t, "feat/no-pr", "feat: no pr")

	wtAmended, shaAmended := e.addWT(t, "feat/amended", "feat: amended")
	lane.Git(ctx, wtAmended, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "feat: extra")
	e.gh.routes["feat/amended"] = sweepRoute{fixture: "pr_merged.json", headSHA: shaAmended}

	wtDirtyTracked, shaDirtyTracked := e.addWT(t, "feat/dirty-tracked", "feat: dirty tracked")
	os.WriteFile(filepath.Join(wtDirtyTracked, ".gitignore"), []byte("changed\n"), 0o644)
	e.gh.routes["feat/dirty-tracked"] = sweepRoute{fixture: "pr_merged.json", headSHA: shaDirtyTracked}

	wtDirtyIgnored, shaDirtyIgnored := e.addWT(t, "feat/dirty-ignored", "feat: dirty ignored")
	os.WriteFile(filepath.Join(wtDirtyIgnored, ".env"), []byte("KEY=val\n"), 0o644)
	e.gh.routes["feat/dirty-ignored"] = sweepRoute{fixture: "pr_merged.json", headSHA: shaDirtyIgnored}

	wtLocked, shaLocked := e.addWT(t, "feat/locked", "feat: locked")
	lane.Git(ctx, e.root, "worktree", "lock", wtLocked)
	e.gh.routes["feat/locked"] = sweepRoute{fixture: "pr_merged.json", headSHA: shaLocked}

	wtDetached := filepath.Join(filepath.Dir(e.root), "wt-detached")
	lane.Git(ctx, e.root, "worktree", "add", "--detach", wtDetached, "origin/main")

	wtGHFail, _ := e.addWT(t, "feat/gh-fail", "feat: gh fail")
	e.gh.routes["feat/gh-fail"] = sweepRoute{fail: true}

	// Prunable worktree (directory deleted on disk).
	wtPrunable, _ := e.addWT(t, "feat/prunable", "feat: prunable")
	os.RemoveAll(wtPrunable)

	// Stale remote-tracking ref (deleted on bare remote).
	wtStale, _ := e.addWT(t, "feat/stale-ref", "feat: stale")
	e.pushToRemote(t, "feat/stale-ref")
	repo.RemoveWorktree(ctx, wtStale, false)
	repo.DeleteBranch(ctx, "feat/stale-ref")
	lane.Git(ctx, e.remote, "branch", "-D", "feat/stale-ref")

	// Remote branch whose PR merged at the remote head: listed as remote-merged, never deleted.
	wtRem, shaRem := e.addWT(t, "feat/remote-done", "feat: remote done")
	e.pushToRemote(t, "feat/remote-done")
	repo.RemoveWorktree(ctx, wtRem, false)
	repo.DeleteBranch(ctx, "feat/remote-done")
	e.gh.routes["feat/remote-done"] = sweepRoute{fixture: "pr_merged.json", headSHA: shaRem}

	// First run --dry-run: nothing should be removed or pruned.
	code, dryOut, errb := hyp("lane", "sweep", "--dry-run", "-C", e.root)
	if code != 0 {
		t.Fatalf("dry-run code %d, out %q, err %q", code, dryOut, errb)
	}
	if !strings.Contains(dryOut, "would remove  branch feat/merged") {
		t.Errorf("dry-run output missing would remove:\n%s", dryOut)
	}
	if !repo.BranchExists(ctx, "feat/merged") {
		t.Error("dry-run deleted feat/merged")
	}
	if _, err := lane.Git(ctx, e.root, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/feat/stale-ref"); err != nil {
		t.Error("dry-run pruned origin/feat/stale-ref")
	}

	// Now run for real.
	code, out, errb := hyp("lane", "sweep", "-C", e.root)
	if code != 0 {
		t.Fatalf("sweep code %d, out %q, err %q", code, out, errb)
	}

	// Merged & clean branch+worktree removed.
	if repo.BranchExists(ctx, "feat/merged") {
		t.Errorf("feat/merged still exists\nstdout:\n%s", out)
	}
	if _, err := os.Stat(wtMerged); err == nil {
		t.Errorf("wtMerged still exists")
	}
	if !strings.Contains(out, "removed  branch feat/merged") {
		t.Errorf("output missing removed line:\n%s", out)
	}

	// All kept branches and worktrees remain.
	for _, b := range []string{"main", "feat/open", "feat/reopened", "feat/closed", "feat/no-pr", "feat/amended", "feat/dirty-tracked", "feat/dirty-ignored", "feat/locked", "feat/gh-fail", "feat/prunable"} {
		if !repo.BranchExists(ctx, b) {
			t.Errorf("kept branch %s was deleted", b)
		}
	}
	for _, wt := range []string{e.root, wtOpen, wtMergedAndOpen, wtClosed, wtNoPR, wtAmended, wtDirtyTracked, wtDirtyIgnored, wtLocked, wtDetached, wtGHFail} {
		if _, err := os.Stat(wt); err != nil {
			t.Errorf("kept worktree %s was removed: %v", wt, err)
		}
	}

	// Stale remote ref pruned; remote-merged branch listed and NOT deleted on origin.
	if _, err := lane.Git(ctx, e.root, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/feat/stale-ref"); err == nil {
		t.Error("stale remote ref origin/feat/stale-ref was not pruned")
	}
	if _, err := lane.Git(ctx, e.remote, "rev-parse", "--verify", "--quiet", "refs/heads/feat/remote-done"); err != nil {
		t.Errorf("remote branch feat/remote-done was deleted from origin: %v", err)
	}
	for _, want := range []string{
		"PR open",
		"closed unmerged",
		"no PR",
		"unpushed or amended commits",
		"dirty",
		"locked",
		"detached",
		"GitHub read failed",
		"remote-merged  origin/feat/remote-done",
		"summary:",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestLaneSweepBranchMovedAfterCheck(t *testing.T) {
	e := newSweepCLIEnv(t)
	ctx := context.Background()
	repo := lane.Repo{Dir: e.root}

	wt, sha := e.addWT(t, "feat/moved", "feat: merged tip")
	if err := repo.RemoveWorktree(ctx, wt, false); err != nil {
		t.Fatal(err)
	}
	e.gh.routes["feat/moved"] = sweepRoute{fixture: "pr_merged.json", headSHA: sha}
	e.gh.onPR = func(branch string) {
		if branch != "feat/moved" {
			return
		}
		tree, err := lane.Git(ctx, e.root, "rev-parse", branch+"^{tree}")
		if err != nil {
			t.Fatal(err)
		}
		newSHA, err := lane.Git(ctx, e.root, "commit-tree", tree, "-p", sha, "-m", "feat: raced commit")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := lane.Git(ctx, e.root, "update-ref", "refs/heads/"+branch, newSHA); err != nil {
			t.Fatal(err)
		}
	}

	code, out, errb := hyp("lane", "sweep", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	if !repo.BranchExists(ctx, "feat/moved") {
		t.Fatalf("branch that moved after check was deleted!\nout:\n%s", out)
	}
	if !strings.Contains(out, "kept  branch feat/moved") {
		t.Errorf("output did not report moved branch as kept:\n%s", out)
	}
}

func TestLaneSweepSkipsCurrentWorktreeAndJSON(t *testing.T) {
	e := newSweepCLIEnv(t)
	ctx := context.Background()
	repo := lane.Repo{Dir: e.root}

	wtCur, shaCur := e.addWT(t, "feat/cur", "feat: current")
	e.gh.routes["feat/cur"] = sweepRoute{fixture: "pr_merged.json", headSHA: shaCur}

	wtOther, shaOther := e.addWT(t, "feat/other", "feat: other")
	e.gh.routes["feat/other"] = sweepRoute{fixture: "pr_merged.json", headSHA: shaOther}

	code, out, errb := hyp("lane", "sweep", "--json", "-C", wtCur)
	if code != 0 {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	var res lane.SweepResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal json %q: %v", out, err)
	}
	if res.Summary.Removed != 1 {
		t.Errorf("Summary.Removed = %d, want 1; res = %+v", res.Summary.Removed, res)
	}
	if !repo.BranchExists(ctx, "feat/cur") {
		t.Error("current worktree's branch was deleted")
	}
	if _, err := os.Stat(wtCur); err != nil {
		t.Error("current worktree was removed")
	}
	if repo.BranchExists(ctx, "feat/other") {
		t.Error("feat/other was not deleted")
	}
	if _, err := os.Stat(wtOther); err == nil {
		t.Error("wtOther was not removed")
	}
}

func TestLaneSweepUsage(t *testing.T) {
	code, _, errb := hyp("lane", "sweep", "unexpected-arg")
	if code != 2 || !strings.Contains(errb, "lane sweep") {
		t.Errorf("code=%d, stderr=%q; want 2 mentioning lane sweep", code, errb)
	}
}
