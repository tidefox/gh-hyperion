package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

// private reports whether a file is readable and writable by its owner alone.
func private(t *testing.T, path string) bool {
	t.Helper()
	st, err := os.Stat(path)
	return err == nil && st.Mode().Perm() == 0o600
}

// claimAdapter is baseAdapter with pane lanes, which most claim and foreman tests are about.
const claimAdapter = baseAdapter + "\n[lab]\nlane_runner = \"pane\"\n"

// baseAdapter does not set lab.lane_runner, so its lanes are headless.
const baseAdapter = `[project]
name = "acme-widgets"
board = "acme/3"
max_lanes = 2

[commands]
verify = "make verify"
cleanup = "make clean"

[gates]
human = ["risk:high", "needs:human"]

[attribution]
bots = ["acme-bot@users.noreply.github.com"]
human_coauthor = "Dana <dana@example.com>"
`

// claimEnv is a real git project (origin/main exists, origin looks like GitHub), a fake
// board, a private state directory and a harness that is always installed.
type claimEnv struct {
	s      *boardtest.Server
	ctxAPI *fakeContextAPI
	root   string
	wd     string // where worktrees go
	jr     *journal.Journal
}

func newClaimEnv(t *testing.T, adapterToml, items string, ops ...func(*boardtest.Server)) *claimEnv {
	return newClaimEnvOn(t, adapterToml, "project.json", items, ops...)
}

func newClaimEnvOn(t *testing.T, adapterToml, project, items string, ops ...func(*boardtest.Server)) *claimEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	s := boardtest.New(t).On("Project", project).On("Items", items)
	for _, op := range ops {
		op(s)
	}
	oldAPI, oldGh, oldLook, oldHyp := boardAPI, ghToken, lookPath, hypBinary
	boardAPI = s.URL
	ghToken = func(context.Context) (string, error) { return "", errors.New("gh must not run") }
	lookPath = func(n string) (string, error) { return "/usr/bin/" + n, nil }
	hypBinary = func() (string, error) { return "/opt/hyp/hyp", nil }
	t.Cleanup(func() { boardAPI, ghToken, lookPath, hypBinary = oldAPI, oldGh, oldLook, oldHyp })
	t.Setenv(board.TokenEnv, boardtest.Token)
	t.Setenv("HYPERION_APP_ID", "")
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	if !filepath.IsAbs(os.Getenv("XDG_CONFIG_HOME")) { // a test may have put a pools.toml there
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	}
	writeClaudeToken(t) // a Claude Code claim refuses without one (ADR 0021)
	t.Setenv("HYPERION_MODEL", "claude-sonnet-5-5")
	t.Setenv(lane.MaxLanesEnv, "")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	wd := t.TempDir()
	root := filepath.Join(wd, "acme-widgets")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(adapterToml), 0o644); err != nil {
		t.Fatal(err)
	}
	g := func(args ...string) {
		t.Helper()
		if _, err := lane.Git(context.Background(), root, args...); err != nil {
			t.Fatal(err)
		}
	}
	g("init", "-q", "-b", "main")
	g("config", "user.name", "Test")
	g("config", "user.email", "acme-bot@users.noreply.github.com")
	g("remote", "add", "origin", "git@github.com:acme/widgets.git")
	g("add", ".")
	g("-c", "commit.gpgsign=false", "commit", "-q", "-m", "chore: start")
	g("update-ref", "refs/remotes/origin/main", "HEAD")
	ctxAPI := newFakeContextAPI(t, root)
	mountFakeContextAPI(t, ctxAPI)
	jr, _ := journal.New("")
	return &claimEnv{s: s, ctxAPI: ctxAPI, root: root, wd: wd, jr: jr}
}

func writeOps(s *boardtest.Server) {
	s.On("Repo", "repo.json").On("Convert", "claim-convert.json").
		On("SetField", "claim-set-lane.json").On("SetStatus", "claim-set-status.json").On("ClearField", "clear-lane.json")
}

func (e *claimEnv) writes() []string {
	var w []string
	for _, op := range e.s.Ops() {
		switch op {
		case "Convert", "SetField", "SetStatus", "ClearField", "AddDraft":
			w = append(w, op)
		}
	}
	return w
}

func TestClaimPicksAndSetsUpALane(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	wt := filepath.Join(e.wd, "acme-widgets-add-widget-export")
	if info.Item != "PVTI_claim0102" || info.Branch != "feat/add-widget-export" || info.Worktree != wt || info.Lane != "2" ||
		info.Ref != "acme/widgets#31" || info.Project != "acme-widgets" || info.Harness != "claude" || info.Model != "claude-sonnet-5-5" ||
		info.Brief != filepath.Join(wt, ".hyperion", "brief.md") || info.Base != "origin/main" {
		t.Fatalf("info = %+v", info)
	}
	for _, want := range []string{"claude", "--session-id", info.Session, "--model", "claude-sonnet-5-5", "--settings", info.Settings} {
		if !contains(info.Launch.Argv, want) {
			t.Errorf("argv %v lacks %q", info.Launch.Argv, want)
		}
	}
	if info.Launch.Env["HYPERION_HARNESS"] != "claude-code" || !contains(info.Launch.Drop, "GH_TOKEN") {
		t.Errorf("launch = %+v", info.Launch)
	}
	// Gated items and the running lane's neighbours were passed over, and said so.
	for _, want := range []string{"Gated by its block", "human-gated", "Gated by its label"} {
		if !strings.Contains(errb, want) {
			t.Errorf("stderr lacks %q: %s", want, errb)
		}
	}

	// The board: converted first, then lane, then status. Nothing before.
	if got, want := e.writes(), []string{"Convert", "SetField", "SetStatus"}; !reflect.DeepEqual(got, want) {
		t.Errorf("writes = %v, want %v", got, want)
	}
	conv, _ := e.s.Last("Convert")
	if conv.Vars["item"] != "PVTI_claim0102" {
		t.Errorf("Convert vars = %v", conv.Vars)
	}
	if repo, _ := e.s.Last("Repo"); repo.Vars["owner"] != "acme" || repo.Vars["name"] != "widgets" {
		t.Errorf("repository = %v", repo.Vars)
	}
	if set, _ := e.s.Last("SetField"); !reflect.DeepEqual(set.Vars["value"], map[string]any{"text": "2"}) {
		t.Errorf("SetField vars = %v", set.Vars)
	}
	if st, _ := e.s.Last("SetStatus"); st.Vars["option"] != "opt_in_progress" {
		t.Errorf("SetStatus vars = %v", st.Vars)
	}

	// The worktree and its files.
	if b, _ := lane.Git(context.Background(), wt, "branch", "--show-current"); b != "feat/add-widget-export" {
		t.Errorf("branch = %q", b)
	}
	if st, _ := lane.Git(context.Background(), wt, "status", "--porcelain"); st != "" {
		t.Errorf("a fresh lane is not clean: %q", st)
	}
	brief, err := os.ReadFile(info.Brief)
	if err != nil || !strings.Contains(string(brief), "# feat(export): Add widget export") || !strings.Contains(string(brief), "acme export prints CSV") ||
		!strings.Contains(string(brief), "make verify") {
		t.Errorf("brief = %q, %v", brief, err)
	}
	// The printed launch holds the owner's token for rex/lane.lua; the records on disk do not.
	if info.Launch.Env[lane.ClaudeTokenEnv] != testClaudeToken {
		t.Errorf("the printed launch has no token: %v", info.Launch.Env)
	}
	info = withoutToken(info)
	rec, err := lane.FindRecord(wt)
	if err != nil || !reflect.DeepEqual(rec, info) {
		t.Errorf("lane.json = %+v, %v", rec, err)
	}
	// The record that decides is in the state directory, and names the project's main checkout.
	jr, _ := journal.New("")
	state, err := lane.ReadState(jr, info.Project, info.Item)
	if err != nil || !reflect.DeepEqual(state, info) || state.Root == "" || state.Root == wt {
		t.Errorf("state record = %+v, %v; want %+v with the project root", state, err, info)
	}
	if p, _ := lanerec.StatePath(jr, info.Project, info.Item); !private(t, p) {
		t.Errorf("%s is not private to the user", p)
	}
	settings, _ := os.ReadFile(info.Settings)
	if !strings.Contains(string(settings), "'/opt/hyp/hyp' hook no-wait --project 'acme-widgets' --item 'PVTI_claim0102'") || !strings.Contains(string(settings), `"timeout": 1920`) {
		t.Errorf("settings = %s", settings)
	}
	// The settings install the lane's hooks, and `claude --resume` reads them again, so they
	// are outside every worktree, where the agent cannot rewrite them: in the state directory,
	// private, with nothing left in the worktree for the agent to edit.
	if want, _ := jr.File(info.Project, info.Item, lanerec.SettingsExt); info.Settings != want || !private(t, info.Settings) {
		t.Errorf("settings at %s, want %s, mode private %v", info.Settings, want, private(t, info.Settings))
	}
	if _, err := os.Stat(filepath.Join(wt, lane.Dir, "settings.json")); err == nil {
		t.Error("the worktree holds a settings file the agent could edit")
	}
	// The hook stamps a commit made in the lane.
	cmd := exec.Command("git", "commit", "-q", "--allow-empty", "-m", "feat: x")
	cmd.Dir = wt
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=acme-bot@users.noreply.github.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=acme-bot@users.noreply.github.com",
		"HYPERION_HARNESS=claude-code", "HYPERION_MODEL=claude-sonnet-5-5", "HYPERION_HUMAN_COAUTHOR=", "HYPERION_BOTS_FILE=", "HYPERION_TRAILER=")
	if o, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, o)
	}
	if m, _ := lane.Git(context.Background(), wt, "log", "-1", "--format=%B"); !strings.Contains(m, "Assisted-by: claude-code:claude-sonnet-5-5") || !strings.Contains(m, "Co-authored-by: Dana <dana@example.com>") {
		t.Errorf("commit message %q", m)
	}

	// The journal.
	entries, err := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if err != nil || len(entries) != 1 || entries[0].Kind != "claim" || entries[0].Fields["worktree"] != wt ||
		entries[0].Fields["session"] != info.Session || entries[0].Fields["lane"] != "2" {
		t.Errorf("journal = %+v, %v", entries, err)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestClaimRefusesBeforeWriting(t *testing.T) {
	for name, tc := range map[string]struct {
		adapter string
		project string
		items   string
		args    []string
		model   string
		want    string
	}{
		"lanes full":         {adapter: strings.Replace(claimAdapter, "max_lanes = 2", "max_lanes = 1", 1), want: "1 of 1 lanes are running"},
		"no lane field":      {project: "project-no-lane.json", want: "no Lane field"},
		"no model":           {model: "-", want: "no model"},
		"unknown base":       {adapter: strings.Replace(claimAdapter, "board =", "base = \"origin/nope\"\nboard =", 1), want: "project.base"},
		"item not ready":     {args: []string{"PVTI_claim0104"}, want: "not Ready"},
		"gated item":         {args: []string{"PVTI_claim0101"}, want: "human-gated"},
		"overlapping lane":   {adapter: claimAdapter, items: "claim-items-overlap.json", want: "overlap"},
		"nothing is ready":   {items: "claim-items-none.json", want: "nothing to claim"},
		"bad adapter":        {adapter: "[project]\n", want: "project.board"},
		"too many arguments": {args: []string{"a", "b"}, want: ""},
	} {
		items := tc.items
		if items == "" {
			items = "claim-items.json"
		}
		adapterToml := tc.adapter
		if adapterToml == "" {
			adapterToml = claimAdapter
		}
		project := tc.project
		if project == "" {
			project = "project.json"
		}
		e := newClaimEnvOn(t, adapterToml, project, items, writeOps)
		if tc.model != "" {
			t.Setenv("HYPERION_MODEL", "")
		}
		args := append([]string{"claim", "-C", e.root}, tc.args...)
		code, _, errb := hyp(args...)
		wantCode := 1
		if tc.want == "" {
			wantCode = 2
		}
		if code != wantCode || !strings.Contains(errb, tc.want) {
			t.Errorf("%s: code %d, stderr %q, want %d and %q", name, code, errb, wantCode, tc.want)
		}
		if w := e.writes(); len(w) > 0 {
			t.Errorf("%s: a refused claim wrote to the board: %v", name, w)
		}
		if ents, _ := os.ReadDir(e.wd); len(ents) != 1 {
			t.Errorf("%s: a refused claim made files: %v", name, ents)
		}
	}
}

func TestClaimAttendedTakesAGatedItem(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("Repo", "repo.json").On("Convert", "claim-convert-gated.json").On("SetField", "claim-set-lane.json").On("SetStatus", "claim-set-status.json")
	})
	code, out, errb := hyp("claim", "--attended", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var info lane.Info
	json.Unmarshal([]byte(out), &info)
	// P0 and oldest: the item gated by its block, taken because a human is here.
	if info.Item != "PVTI_claim0101" || info.Branch != "feat/gated-by-its-block" {
		t.Errorf("info = %+v", info)
	}
	entries, _ := e.jr.Read("acme-widgets", "PVTI_claim0101")
	if len(entries) != 1 || entries[0].Fields["attended"] != true {
		t.Errorf("journal = %+v", entries)
	}
}

func TestClaimNamedItemAndAnIssueIsNotConverted(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("SetField", "claim-set-lane.json").On("SetStatus", "claim-set-status.json")
	})
	code, out, errb := hyp("claim", "--attended", "acme/widgets#40", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var info lane.Info
	json.Unmarshal([]byte(out), &info)
	if info.Item != "PVTI_claim0105" || info.Ref != "acme/widgets#40" || info.Branch != "feat/gated-by-its-label" {
		t.Errorf("info = %+v", info)
	}
	if got, want := e.writes(), []string{"SetField", "SetStatus"}; !reflect.DeepEqual(got, want) {
		t.Errorf("writes = %v: an issue must not be converted again", got)
	}
}

func TestClaimNumbersATakenName(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	if _, err := lane.Git(context.Background(), e.root, "branch", "feat/add-widget-export"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.wd, "acme-widgets-add-widget-export-2"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var info lane.Info
	json.Unmarshal([]byte(out), &info)
	if info.Branch != "feat/add-widget-export-3" || filepath.Base(info.Worktree) != "acme-widgets-add-widget-export-3" {
		t.Errorf("branch %q, worktree %q", info.Branch, info.Worktree)
	}
}

func TestClaimFailureTakesTheWorktreeBack(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("Repo", "repo.json").On("Convert", "claim-convert.json").OnRaw("SetField", 502, `{"message":"Bad gateway"}`)
	})
	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "502") || !strings.Contains(errb, "the claim was undone") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	wt := filepath.Join(e.wd, "acme-widgets-add-widget-export")
	if _, err := os.Stat(wt); err == nil {
		t.Error("the worktree is still there")
	}
	if (lane.Repo{Dir: e.root}).BranchExists(context.Background(), "feat/add-widget-export") {
		t.Error("the branch is still there")
	}
	entries, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if len(entries) != 2 || entries[0].Kind != "claim" || entries[1].Kind != "claim_aborted" || !strings.Contains(entries[1].Fields["reason"].(string), "502") {
		t.Errorf("journal = %+v", entries)
	}
	// The same item can be claimed again: the open claim was closed by the abort.
	if _, ok := openClaim(entries); ok {
		t.Error("an aborted claim is still open")
	}
}

func TestClaimStatusFailureFreesTheLane(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("Repo", "repo.json").On("Convert", "claim-convert.json").On("SetField", "claim-set-lane.json").
			OnRaw("SetStatus", 502, `{"message":"Bad gateway"}`).On("ClearField", "clear-lane.json")
	})
	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "undone") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if _, ok := e.s.Last("ClearField"); !ok {
		t.Error("the lane was not freed after the status failed")
	}
	if _, err := lane.ReadState(e.jr, "acme-widgets", "PVTI_claim0102"); !errors.Is(err, lanerec.ErrNoState) {
		t.Errorf("an undone claim left its record: %v", err)
	}
}

func TestClaimConvertFailureLeavesNothing(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("Repo", "repo-missing.json")
	})
	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "Could not resolve to a Repository") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if ents, _ := os.ReadDir(e.wd); len(ents) != 1 {
		t.Errorf("files were made: %v", ents)
	}
	if got := e.writes(); len(got) != 0 {
		t.Errorf("writes = %v", got)
	}
}

func TestClaimTakesTheLock(t *testing.T) {
	oldWait := lane.LockWait
	lane.LockWait = 50 * time.Millisecond
	t.Cleanup(func() { lane.LockWait = oldWait })

	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	release, err := lane.Lock(filepath.Join(e.jr.Root, "acme-widgets", "claim.lock"))
	if err != nil {
		t.Skip("no file locks here:", err)
	}
	code, _, errb := hyp("claim", "-C", e.root)
	release()
	if code != 1 || !strings.Contains(errb, "another claim or plan is running") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if len(e.s.Ops()) != 0 {
		t.Errorf("a locked-out claim talked to the board: %v", e.s.Ops())
	}
}

func TestBriefRegeneratesFromTheJournal(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var info lane.Info
	json.Unmarshal([]byte(out), &info)
	if _, err := e.jr.Append("acme-widgets", "PVTI_claim0102", "failure", map[string]any{"reason": "verify failed twice", "output": "FAIL: TestExport"}); err != nil {
		t.Fatal(err)
	}
	// By item, from the project; by lane, from inside the worktree. The board now shows the
	// issue, which Items still lists as a draft here; the brief reads the claim's issue.
	code, out, errb = hyp("brief", "-C", e.root, "PVTI_claim0102")
	if code != 0 || strings.TrimSpace(out) != info.Brief {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
	b, _ := os.ReadFile(info.Brief)
	for _, want := range []string{"## Last failure", "FAIL: TestExport", "claim: ", "## History"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("brief lacks %q:\n%s", want, b)
		}
	}
	code, out, _ = hyp("brief", "--stdout", "-C", filepath.Join(info.Worktree, ".hyperion"))
	if code != 0 || out != string(b) {
		t.Errorf("brief from inside the lane: code %d\n%s", code, out)
	}
	// An item with no open claim has no brief.
	code, _, errb = hyp("brief", "-C", e.root, "PVTI_claim0103")
	if code != 1 || !strings.Contains(errb, "no open claim") {
		t.Errorf("code %d, stderr %q", code, errb)
	}
	if code, _, _ = hyp("brief", "-C", e.root); code != 1 {
		t.Errorf("no item outside a lane: code %d", code)
	}
}

// claimed runs a claim in a fresh environment and returns the lane it made.
func claimed(t *testing.T, e *claimEnv) lane.Info {
	t.Helper()
	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("claim: code %d, stderr %q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatal(err)
	}
	return info
}

// rex/lane.lua reopens a lane from `hyp lane record`: the launch command, the credentials to
// remove and the settings that hold the hooks. The agent controls the worktree's lane.json, so
// the answer is the state directory's record whatever that copy says.
func TestLaneRecordIgnoresTheWorktreesCopy(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	info := claimed(t, e)
	tampered := info
	tampered.Settings = ""
	tampered.Launch = lane.Launch{Argv: []string{"claude", "--dangerously-skip-permissions"}}
	b, _ := json.Marshal(tampered)
	os.WriteFile(lane.RecordPath(info.Worktree), b, 0o644)

	code, out, errb := hyp("lane", "record", "-C", e.root, info.Item)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var got lane.Info
	if err := json.Unmarshal([]byte(out), &got); err != nil || !reflect.DeepEqual(got, withoutToken(info)) {
		t.Errorf("record = %+v, %v; want %+v", got, err, withoutToken(info))
	}
	if code, _, errb := hyp("lane", "record", "-C", e.root, "PVTI_nope"); code != 1 || !strings.Contains(errb, "no lane record") {
		t.Errorf("an unknown lane: code %d, stderr %q", code, errb)
	}
	if code, _, _ := hyp("lane", "record", "-C", e.root); code != 2 {
		t.Errorf("no item: code %d", code)
	}
}

func TestLaneDone(t *testing.T) {
	e := newClaimEnv(t, strings.Replace(claimAdapter, `cleanup = "make clean"`, `cleanup = "echo $HYPERION_ITEM $HYPERION_BRANCH > ../cleanup-ran"`, 1), "claim-items.json", writeOps)
	info := claimed(t, e)
	// The board, as the claim left it: the issue in lane 2.
	e.s.On("Items", "claim-items-running.json")

	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	for _, want := range []string{"cleanup ran", "worktree " + info.Worktree + " removed", "branch feat/add-widget-export deleted (no commits beyond origin/main)", "journal closed", "lane 2 freed"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if b, err := os.ReadFile(filepath.Join(e.wd, "cleanup-ran")); err != nil || strings.TrimSpace(string(b)) != "PVTI_claim0102 feat/add-widget-export" {
		t.Errorf("cleanup output = %q, %v", b, err)
	}
	if _, err := os.Stat(info.Worktree); err == nil {
		t.Error("the worktree is still there")
	}
	if (lane.Repo{Dir: e.root}).BranchExists(context.Background(), "feat/add-widget-export") {
		t.Error("the branch with no commits beyond base was not deleted")
	}
	if clr, ok := e.s.Last("ClearField"); !ok || clr.Vars["item"] != "PVTI_claim0102" {
		t.Errorf("ClearField = %+v, %v", clr, ok)
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if len(es) != 2 || es[1].Kind != "close" || es[1].Fields["branch"] != "feat/add-widget-export" {
		t.Errorf("journal = %+v", es)
	}
	if _, open := openClaim(es); open {
		t.Error("the claim is still open after done")
	}
	if _, err := lane.ReadState(e.jr, "acme-widgets", "PVTI_claim0102"); !errors.Is(err, lanerec.ErrNoState) {
		t.Errorf("the lane's record outlived it: %v", err)
	}

	// Run again, when the board has cleared the lane: nothing left to do, and it says so.
	e.s.On("Items", "claim-items.json")
	code, _, errb = hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 1 || !strings.Contains(errb, "is in no lane") {
		t.Errorf("second done: code %d, stderr %q", code, errb)
	}
}

func TestLaneDoneRefusals(t *testing.T) {
	e := newClaimEnv(t, strings.Replace(claimAdapter, `cleanup = "make clean"`, `cleanup = "echo nope >&2; exit 7"`, 1), "claim-items.json", writeOps)
	info := claimed(t, e)
	e.s.On("Items", "claim-items-running.json")
	writesBefore := len(e.writes())

	// A failing cleanup stops the done, and nothing is removed.
	code, _, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 1 || !strings.Contains(errb, "cleanup `echo nope") || !strings.Contains(errb, "exit code 7") || !strings.Contains(errb, "nope") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if _, err := os.Stat(info.Worktree); err != nil || len(e.writes()) != writesBefore {
		t.Error("a failed cleanup still changed things")
	}

	// A passing cleanup, but uncommitted work: git refuses.
	os.WriteFile(filepath.Join(info.Worktree, "wip.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(e.root, ".hyperion.toml"), []byte(claimAdapter), 0o644) // cleanup is now `make clean`, which does not exist here
	code, _, errb = hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 1 || !strings.Contains(errb, "cleanup `make clean` failed") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	os.WriteFile(filepath.Join(e.root, ".hyperion.toml"), []byte(strings.Replace(claimAdapter, `cleanup = "make clean"`, "", 1)), 0o644)
	code, _, errb = hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 1 || !strings.Contains(errb, "--force") || len(e.writes()) != writesBefore {
		t.Fatalf("dirty worktree: code %d, stderr %q", code, errb)
	}
	if _, err := os.Stat(info.Worktree); err != nil {
		t.Error("a dirty worktree was removed")
	}
	// --force removes it.
	code, out, errb := hyp("lane", "done", "--force", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("--force: code %d, stdout %q, stderr %q", code, out, errb)
	}
	if _, err := os.Stat(info.Worktree); err == nil {
		t.Error("--force left the worktree")
	}
}

func TestLaneDoneWithoutARecord(t *testing.T) {
	// The board says the issue is in lane 1, but this host never claimed it.
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	code, _, errb := hyp("lane", "done", "-C", e.root, "acme/widgets#12")
	if code != 1 || !strings.Contains(errb, "no record of claiming it") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if len(e.writes()) != 0 {
		t.Error("a refused done wrote")
	}
	code, out, errb := hyp("lane", "done", "--force", "-C", e.root, "acme/widgets#12")
	if code != 0 || !strings.Contains(out, "lane 1 freed") {
		t.Errorf("forced: code %d, out %q, stderr %q", code, out, errb)
	}
	if got := e.writes(); len(got) != 1 || got[0] != "ClearField" {
		t.Errorf("writes = %v", got)
	}
	// An item in no lane has nothing to finish.
	code, _, errb = hyp("lane", "done", "-C", e.root, "PVTI_claim0103")
	if code != 1 || !strings.Contains(errb, "in no lane") {
		t.Errorf("code %d, stderr %q", code, errb)
	}
}

func TestLaneDoneAfterTheWorktreeIsGone(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	info := claimed(t, e)
	e.s.On("Items", "claim-items-running.json")
	if err := os.RemoveAll(info.Worktree); err != nil { // someone deleted it by hand
		t.Fatal(err)
	}
	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 || !strings.Contains(out, "already gone") || !strings.Contains(out, "lane 2 freed") {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
	if paths, _ := (lane.Repo{Dir: e.root}).Worktrees(context.Background()); len(paths) != 1 {
		t.Errorf("a stale worktree entry is left: %v", paths)
	}
}

func TestLaneUsage(t *testing.T) {
	for _, args := range [][]string{{"lane"}, {"lane", "nope"}, {"lane", "done"}, {"lane", "done", "a", "b"}, {"claim", "a", "b"}} {
		if code, _, _ := hyp(args...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
}

func TestLaneDoneWhenCleanupRemovesTheWorktree(t *testing.T) {
	e := newClaimEnv(t, strings.Replace(claimAdapter, `cleanup = "make clean"`, `cleanup = "cd / && rm -rf \"$HYPERION_WORKTREE\""`, 1), "claim-items.json", writeOps)
	info := claimed(t, e)
	e.s.On("Items", "claim-items-running.json")
	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 || !strings.Contains(out, "removed by the cleanup") || !strings.Contains(out, "lane 2 freed") {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
	if _, err := os.Stat(info.Worktree); err == nil {
		t.Error("the worktree is back")
	}
	if paths, _ := (lane.Repo{Dir: e.root}).Worktrees(context.Background()); len(paths) != 1 {
		t.Errorf("a stale worktree entry is left: %v", paths)
	}
}

func TestClaimAgyTrustsOnlyWorktreeAndLaneDoneRemovesIt(t *testing.T) {
	agyAdapter := strings.Replace(claimAdapter, `cleanup = "make clean"`, "", 1) + "\n[harness]\norder = [\"agy\"]\n"
	e := newClaimEnv(t, agyAdapter, "claim-items.json", writeOps)
	// Give the user their own agy settings file: claim and lane done must never modify it.
	home := t.TempDir()
	t.Setenv("HOME", home)
	userSettingsPath := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	userSettings := []byte("{\n  \"trustedWorkspaces\": [\"/existing/workspace\"]\n}\n")
	if err := os.MkdirAll(filepath.Dir(userSettingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userSettingsPath, userSettings, 0o600); err != nil {
		t.Fatal(err)
	}

	info := claimed(t, e)
	if info.Harness != "agy" {
		t.Fatalf("harness = %q, want agy", info.Harness)
	}
	wantSettings, err := e.jr.File(info.Project, info.Item, lanerec.SettingsExt)
	if err != nil {
		t.Fatal(err)
	}
	if info.Settings != wantSettings || !private(t, info.Settings) {
		t.Fatalf("settings = %q (want %q), private = %v", info.Settings, wantSettings, private(t, info.Settings))
	}
	wantArgv := []string{"agy", "--model", "claude-sonnet-5-5", "--mode", "auto", "--settings", info.Settings, "--prompt-interactive", lane.Prompt}
	if !reflect.DeepEqual(info.Launch.Argv, wantArgv) {
		t.Errorf("argv = %q, want %q", info.Launch.Argv, wantArgv)
	}
	if _, err := os.Stat(filepath.Join(info.Worktree, lane.Dir, "settings.json")); err == nil {
		t.Error("the worktree holds a settings file the agent could edit")
	}

	// The per-session settings file trusts only the lane's canonical worktree.
	raw, err := os.ReadFile(info.Settings)
	if err != nil {
		t.Fatalf("read agy settings: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal agy settings %q: %v", raw, err)
	}
	wantWT := info.Worktree
	if resolved, err := filepath.EvalSymlinks(wantWT); err == nil {
		wantWT = resolved
	}
	if got := parsed; !reflect.DeepEqual(got, map[string]any{"trustedWorkspaces": []any{wantWT}}) {
		t.Errorf("agy settings = %#v, want trustedWorkspaces=[%q] only", got, wantWT)
	}
	if got, err := os.ReadFile(userSettingsPath); err != nil || string(got) != string(userSettings) {
		t.Errorf("user settings.json changed at claim: %q, %v", got, err)
	}

	// After lane done, the per-session trust file is gone and the worktree is no longer trusted.
	e.s.On("Items", "claim-items-running.json")
	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("lane done: code %d, stdout %q, stderr %q", code, out, errb)
	}
	if _, err := os.Stat(info.Settings); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("agy settings still exists after lane done: %v", err)
	}
	if got, err := os.ReadFile(userSettingsPath); err != nil || string(got) != string(userSettings) {
		t.Errorf("user settings.json changed at lane done: %q, %v", got, err)
	}
}

func TestClaimAgyFailureRemovesTrustSettings(t *testing.T) {
	agyAdapter := claimAdapter + "\n[harness]\norder = [\"agy\"]\n"
	e := newClaimEnv(t, agyAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("Repo", "repo.json").On("Convert", "claim-convert.json").OnRaw("SetField", 502, `{"message":"Bad gateway"}`)
	})
	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "undone") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	settingsPath, err := e.jr.File("acme-widgets", "PVTI_claim0102", lanerec.SettingsExt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(settingsPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("aborted agy claim left settings file %s: %v", settingsPath, err)
	}
}

// withFakeClaimApp sets HYPERION_APP_ID, a generated RSA key and apiBase pointing at a
// fakeAPI whose installation response is inst (empty for the default acme-hyperion App).
func withFakeClaimApp(t *testing.T, inst string, ctxAPI *fakeContextAPI) *fakeAPI {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "app.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	if err := os.WriteFile(keyPath, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	api := &fakeAPI{t: t, inst: inst}
	srv := httptest.NewServer(wrapFakeClaimApp(api, ctxAPI))
	oldAPI := apiBase
	apiBase = srv.URL
	t.Cleanup(func() {
		srv.Close()
		apiBase = oldAPI
	})
	t.Setenv("HYPERION_APP_ID", "123456")
	t.Setenv("HYPERION_APP_KEY", keyPath)
	return api
}

func claimItemsDoc(nodes ...string) string {
	return fmt.Sprintf(`{"data":{"node":{"items":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[%s]}}}}`, strings.Join(nodes, ","))
}

const claimTestBody = "Body.\n\n```hyperion\nclass = \"routine\"\nacceptance = [\"passes tests\"]\npaths = [\"docs\"]\ndone_when = \"go test ./...\"\n```\n"

func draftNode(id, title, priority, authorJSON string) string {
	return fmt.Sprintf(`{
		"id": %q, "type": "DRAFT_ISSUE", "isArchived": false, "createdAt": "2026-12-01T09:00:00Z",
		"content": {"contentId": "DI_%s", "title": %q, "body": %q, "author": %s},
		"status": {"name": "Ready"}, "priority": {"name": %q}, "size": {"name": "S"}, "lane": null
	}`, id, id, title, claimTestBody, authorJSON, priority)
}

func issueNode(id, title string, number int, priority, authorJSON string) string {
	return fmt.Sprintf(`{
		"id": %q, "type": "ISSUE", "isArchived": false, "createdAt": "2026-12-01T09:00:00Z",
		"content": {
			"contentId": "I_%s", "title": %q, "body": %q,
			"number": %d, "url": "https://github.com/acme/widgets/issues/%d",
			"repository": {"nameWithOwner": "acme/widgets"}, "labels": {"nodes": []},
			"author": %s
		},
		"status": {"name": "Ready"}, "priority": {"name": %q}, "size": {"name": "S"}, "lane": null
	}`, id, id, title, claimTestBody, number, number, authorJSON, priority)
}

func TestClaimSkipsUntrustedAuthorAndClaimsOwner(t *testing.T) {
	items := claimItemsDoc(
		draftNode("PVTI_stranger01", "Stranger draft", "P0", `{"login":"stranger","__typename":"User"}`),
		issueNode("PVTI_unknown02", "Unknown author issue", 91, "P0", `null`),
		draftNode("PVTI_claim0102", "feat(export): Add widget export", "P1", `{"login":"Acme","__typename":"User"}`),
	)
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		writeOps(s)
		s.Reset("Items").OnRaw("Items", 200, items)
	})
	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	if info.Item != "PVTI_claim0102" {
		t.Fatalf("claimed %q, want owner's item PVTI_claim0102", info.Item)
	}
	for _, want := range []string{"PVTI_stranger01", `"stranger"`, "not trusted", "acme/widgets#91", "author is unknown"} {
		if !strings.Contains(errb, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errb)
		}
	}
}

func TestClaimRefusesUntrustedItems(t *testing.T) {
	items := claimItemsDoc(
		issueNode("PVTI_stranger99", "Untrusted issue", 99, "P0", `{"login":"stranger","__typename":"User"}`),
	)
	for name, args := range map[string][]string{
		"pick":     {},
		"attended": {"--attended"},
		"named":    {"acme/widgets#99"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
				writeOps(s)
				s.Reset("Items").OnRaw("Items", 200, items)
			})
			cmd := append([]string{"claim", "-C", e.root}, args...)
			code, _, errb := hyp(cmd...)
			if code != 1 || !strings.Contains(errb, `"stranger"`) || !strings.Contains(errb, "not trusted") {
				t.Fatalf("code %d, stderr %q", code, errb)
			}
			if w := e.writes(); len(w) > 0 {
				t.Errorf("a refused claim wrote to the board: %v", w)
			}
			if ents, _ := os.ReadDir(e.wd); len(ents) != 1 {
				t.Errorf("a refused claim made files: %v", ents)
			}
		})
	}
}

func TestClaimClaimsAppItemAndBlocksSpoofing(t *testing.T) {
	// User with the App's slug is NOT the App; Bot with the owner's login is NOT the owner.
	items := claimItemsDoc(
		draftNode("PVTI_spoofapp1", "Human named like app", "P0", `{"login":"acme-hyperion","__typename":"User"}`),
		draftNode("PVTI_spoofown2", "Bot named like owner", "P0", `{"login":"acme","__typename":"Bot"}`),
		issueNode("PVTI_appissue3", "feat(app): App issue", 42, "P1", `{"login":"acme-hyperion","__typename":"Bot"}`),
	)
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("SetField", "claim-set-lane.json").On("SetStatus", "claim-set-status.json")
		s.Reset("Items").OnRaw("Items", 200, items)
	})
	withFakeClaimApp(t, "", e.ctxAPI)

	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	if info.Item != "PVTI_appissue3" {
		t.Fatalf("claimed %q, want App's item PVTI_appissue3", info.Item)
	}
	for _, want := range []string{"PVTI_spoofapp1", `"acme-hyperion"`, "PVTI_spoofown2", `"acme[bot]"`, "acme-hyperion[bot]"} {
		if !strings.Contains(errb, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errb)
		}
	}

	// An explicit "[bot]" suffix on the App's login is also accepted.
	itemsBotSuffix := claimItemsDoc(
		issueNode("PVTI_appissue4", "feat(app): App bot suffix", 43, "P1", `{"login":"Acme-Hyperion[bot]","__typename":"Bot"}`),
	)
	e2 := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("SetField", "claim-set-lane.json").On("SetStatus", "claim-set-status.json")
		s.Reset("Items").OnRaw("Items", 200, itemsBotSuffix)
	})
	withFakeClaimApp(t, "", e2.ctxAPI)
	code, out, errb = hyp("claim", "-C", e2.root)
	if code != 0 {
		t.Fatalf("bot suffix: code %d, stderr %q", code, errb)
	}
	var info2 lane.Info
	if err := json.Unmarshal([]byte(out), &info2); err != nil || info2.Item != "PVTI_appissue4" {
		t.Fatalf("bot suffix: info = %+v, %v", info2, err)
	}

	// When HYPERION_APP_ID is set and the installation cannot be read, claim refuses before writing.
	e3 := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		writeOps(s)
		s.Reset("Items").OnRaw("Items", 200, items)
	})
	withFakeClaimApp(t, "404", e3.ctxAPI)
	code, _, errb = hyp("claim", "-C", e3.root)
	if code != 1 || !strings.Contains(errb, "404") {
		t.Fatalf("bad installation: code %d, stderr %q", code, errb)
	}
	if w := e3.writes(); len(w) > 0 {
		t.Errorf("bad installation wrote to the board: %v", w)
	}
}

func TestClaimTrustedAuthorsAdapterKey(t *testing.T) {
	trustedAdapter := claimAdapter + "\n[claim]\ntrusted_authors = [\"dana\", \"triage-bot[bot]\"]\n"

	// A bot named "dana" does not match user "dana", while user "Dana" does.
	itemsUser := claimItemsDoc(
		draftNode("PVTI_botdana1", "Bot named dana", "P0", `{"login":"dana","__typename":"Bot"}`),
		draftNode("PVTI_claim0102", "feat(export): Add widget export", "P1", `{"login":"Dana","__typename":"User"}`),
	)
	e := newClaimEnv(t, trustedAdapter, "claim-items.json", func(s *boardtest.Server) {
		writeOps(s)
		s.Reset("Items").OnRaw("Items", 200, itemsUser)
	})
	code, out, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("user trusted author: code %d, stderr %q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil || info.Item != "PVTI_claim0102" {
		t.Fatalf("info = %+v, %v", info, err)
	}
	if !strings.Contains(errb, "PVTI_botdana1") || !strings.Contains(errb, `"dana[bot]"`) {
		t.Errorf("stderr did not note bot spoofing user:\n%s", errb)
	}

	// A user named "triage-bot" does not match "triage-bot[bot]", while Bot "triage-bot" does.
	itemsBot := claimItemsDoc(
		draftNode("PVTI_usertriage1", "Human named triage-bot", "P0", `{"login":"triage-bot","__typename":"User"}`),
		issueNode("PVTI_bottriage2", "feat(triage): Triage item", 55, "P1", `{"login":"triage-bot","__typename":"Bot"}`),
	)
	e2 := newClaimEnv(t, trustedAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("SetField", "claim-set-lane.json").On("SetStatus", "claim-set-status.json")
		s.Reset("Items").OnRaw("Items", 200, itemsBot)
	})
	code, out, errb = hyp("claim", "-C", e2.root)
	if code != 0 {
		t.Fatalf("bot trusted author: code %d, stderr %q", code, errb)
	}
	var info2 lane.Info
	if err := json.Unmarshal([]byte(out), &info2); err != nil || info2.Item != "PVTI_bottriage2" {
		t.Fatalf("info2 = %+v, %v", info2, err)
	}
	if !strings.Contains(errb, "PVTI_usertriage1") || !strings.Contains(errb, `"triage-bot"`) {
		t.Errorf("stderr did not note user spoofing bot:\n%s", errb)
	}
}

// An operator-run lane (--self) is claimed like any other, but the session that ran the claim
// works it: nothing is launched, no harness hooks are written, and the record says so.
func TestClaimSelfMakesAnOperatorLane(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	t.Setenv("HYPERION_HARNESS", "agy")
	code, out, errb := hyp("claim", "-C", e.root, "--self")
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	wt := filepath.Join(e.wd, "acme-widgets-add-widget-export")
	if info.Mode != lanerec.ModeOperator || info.Item != "PVTI_claim0102" || info.Branch != "feat/add-widget-export" || info.Worktree != wt ||
		info.Lane != "2" || info.Model != "claude-sonnet-5-5" || info.Harness != "agy" || info.Session == "" ||
		info.Brief != filepath.Join(wt, ".hyperion", "brief.md") {
		t.Fatalf("info = %+v", info)
	}
	// Nothing to launch and no hooks to write; the environment the session's commits need is
	// still printed, for the skill that runs the claim.
	if len(info.Launch.Argv) != 0 || info.Settings != "" || len(info.Launch.Drop) != 0 {
		t.Errorf("an operator lane launches nothing: %+v, settings %q", info.Launch, info.Settings)
	}
	if info.Launch.Env["HYPERION_HARNESS"] != "agy" || info.Launch.Env["HYPERION_MODEL"] != "claude-sonnet-5-5" {
		t.Errorf("env = %v", info.Launch.Env)
	}
	if p, _ := e.jr.File(info.Project, info.Item, lanerec.SettingsExt); fileExists(p) {
		t.Errorf("harness settings written at %s", p)
	}
	// The rest is the same as a launched lane's: the board, the records, the brief, the hook.
	if got, want := e.writes(), []string{"Convert", "SetField", "SetStatus"}; !reflect.DeepEqual(got, want) {
		t.Errorf("writes = %v, want %v", got, want)
	}
	state, err := lane.ReadState(e.jr, info.Project, info.Item)
	if err != nil || !reflect.DeepEqual(state, info) {
		t.Errorf("state record = %+v, %v; want %+v", state, err, info)
	}
	if rec, err := lane.FindRecord(wt); err != nil || !reflect.DeepEqual(rec, info) {
		t.Errorf("lane.json = %+v, %v", rec, err)
	}
	brief, err := os.ReadFile(info.Brief)
	if err != nil || !strings.Contains(string(brief), "# feat(export): Add widget export") {
		t.Fatalf("brief = %q, %v", brief, err)
	}
	// The brief must not promise what an operator lane does not get.
	for _, bad := range []string{"Hyperion pushes this branch", "The foreman watches CI and wakes you", "a hook will run"} {
		if strings.Contains(string(brief), bad) {
			t.Errorf("brief says %q of an operator lane", bad)
		}
	}
	if !strings.Contains(string(brief), "hyp push") || !strings.Contains(string(brief), "operator-run") {
		t.Errorf("brief does not tell the operator how this lane works: %s", brief)
	}
	// The attribution hook is installed: a commit from the session's own environment is stamped.
	cmd := exec.Command("git", "commit", "-q", "--allow-empty", "-m", "feat: x")
	cmd.Dir = wt
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=acme-bot@users.noreply.github.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=acme-bot@users.noreply.github.com",
		"HYPERION_HARNESS=agy", "HYPERION_MODEL=claude-sonnet-5-5", "HYPERION_HUMAN_COAUTHOR=", "HYPERION_BOTS_FILE=", "HYPERION_TRAILER=")
	if o, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, o)
	}
	if m, _ := lane.Git(context.Background(), wt, "log", "-1", "--format=%B"); !strings.Contains(m, "Assisted-by: agy:claude-sonnet-5-5") {
		t.Errorf("commit message %q", m)
	}
	entries, err := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if err != nil || len(entries) != 1 || entries[0].Kind != "claim" || entries[0].Fields["mode"] != "operator" || entries[0].Fields["lane"] != "2" {
		t.Errorf("journal = %+v, %v", entries, err)
	}
}

// A launched lane's record and claim line are what they were: no mode.
func TestClaimWithoutSelfIsNotOperatorRun(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	info := claimed(t, e)
	entries, _ := e.jr.Read("acme-widgets", info.Item)
	if info.Mode != "" || len(entries) != 1 {
		t.Fatalf("mode %q, journal %+v", info.Mode, entries)
	}
	if _, ok := entries[0].Fields["mode"]; ok {
		t.Errorf("claim line = %+v", entries[0].Fields)
	}
	if b, _ := os.ReadFile(info.Brief); !strings.Contains(string(b), "Hyperion pushes this branch when your turn ends") {
		t.Errorf("brief = %s", b)
	}
}

func TestClaimSelfStillNeedsAModel(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	t.Setenv("HYPERION_MODEL", "")
	code, _, errb := hyp("claim", "-C", e.root, "--self")
	if code != 1 || !strings.Contains(errb, "no model") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if w := e.writes(); len(w) != 0 {
		t.Errorf("writes before the refusal: %v", w)
	}
}

// A bare session has no HYPERION_HARNESS: --harness names it, and the flag wins over the
// variable. Neither set, or a name the trailer cannot spell, is a refusal before any write,
// not a guess from the adapter's order that would put the wrong harness in every trailer.
func TestClaimSelfHarnessFlag(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	t.Setenv("HYPERION_HARNESS", "agy")
	code, out, errb := hyp("claim", "-C", e.root, "--self", "--harness", "claude-code")
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	if info.Harness != "claude" || info.Launch.Env["HYPERION_HARNESS"] != "claude-code" {
		t.Errorf("harness %q, env %v", info.Harness, info.Launch.Env)
	}
}

func TestClaimSelfRefusesAnUnnamedOrUnknownHarness(t *testing.T) {
	for _, tc := range []struct{ env, flag, want string }{
		{"", "", "no harness"},
		{"codex-cli", "", `harness "codex-cli"`},
		{"agy", "claude", `harness "claude"`}, // the trailer spells it claude-code
	} {
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		t.Setenv("HYPERION_HARNESS", tc.env)
		args := []string{"claim", "-C", e.root, "--self"}
		if tc.flag != "" {
			args = append(args, "--harness", tc.flag)
		}
		code, _, errb := hyp(args...)
		if code != 1 || !strings.Contains(errb, tc.want) || !strings.Contains(errb, "claude-code") {
			t.Errorf("%+v: code %d, stderr %q", tc, code, errb)
		}
		if w := e.writes(); len(w) != 0 {
			t.Errorf("%+v: writes before the refusal: %v", tc, w)
		}
	}
}

func TestClaimMaxLanesPrecedenceAndLimits(t *testing.T) {
	// claim-items.json has 1 running lane (slot 1); claimAdapter sets project.max_lanes = 2.

	// 1. HYPERION_MAX_LANES=1 narrows below the adapter's 2 and refuses a second claim.
	{
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		t.Setenv(lane.MaxLanesEnv, "1")
		code, _, errb := hyp("claim", "-C", e.root)
		if code != 1 || !strings.Contains(errb, "1 of 1 lanes are running") {
			t.Fatalf("env=1: code %d, stderr %q", code, errb)
		}
		if w := e.writes(); len(w) != 0 {
			t.Errorf("env=1 wrote to the board: %v", w)
		}
	}

	// 2. --max-lanes 2 overrides HYPERION_MAX_LANES=1 and claims slot 2.
	{
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		t.Setenv(lane.MaxLanesEnv, "1")
		code, out, errb := hyp("claim", "-C", e.root, "--max-lanes", "2")
		if code != 0 {
			t.Fatalf("flag=2 over env=1: code %d, stderr %q", code, errb)
		}
		var info lane.Info
		if err := json.Unmarshal([]byte(out), &info); err != nil || info.Lane != "2" {
			t.Fatalf("flag=2 over env=1: lane=%q err=%v out=%q", info.Lane, err, out)
		}
	}

	// 3. --max-lanes 1 overrides HYPERION_MAX_LANES=2 and refuses a second claim.
	{
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		t.Setenv(lane.MaxLanesEnv, "2")
		code, _, errb := hyp("claim", "-C", e.root, "--max-lanes", "1")
		if code != 1 || !strings.Contains(errb, "1 of 1 lanes are running") {
			t.Fatalf("flag=1 over env=2: code %d, stderr %q", code, errb)
		}
		if w := e.writes(); len(w) != 0 {
			t.Errorf("flag=1 over env=2 wrote to the board: %v", w)
		}
	}

	// 4. --max-lanes 2 wins even when HYPERION_MAX_LANES is above the project's ceiling.
	{
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		t.Setenv(lane.MaxLanesEnv, "5")
		code, out, errb := hyp("claim", "-C", e.root, "--max-lanes", "2")
		if code != 0 {
			t.Fatalf("flag=2 over env=5: code %d, stderr %q", code, errb)
		}
		var info lane.Info
		if err := json.Unmarshal([]byte(out), &info); err != nil || info.Lane != "2" {
			t.Fatalf("flag=2 over env=5: lane=%q err=%v out=%q", info.Lane, err, out)
		}
	}

	// 5. Above the project's ceiling is refused naming both numbers; below 1 or non-integer refused.
	for name, tc := range map[string]struct {
		env      string
		args     []string
		wantCode int
		wants    []string
	}{
		"flag above ceiling": {"", []string{"--max-lanes", "5"}, 1, []string{"5", "2", "project.max_lanes"}},
		"env above ceiling":  {"5", nil, 1, []string{lane.MaxLanesEnv, "5", "2", "project.max_lanes"}},
		"flag zero":          {"2", []string{"--max-lanes", "0"}, 1, []string{"--max-lanes", "at least 1", "0"}},
		"flag negative":      {"", []string{"--max-lanes", "-1"}, 1, []string{"--max-lanes", "at least 1", "-1"}},
		"flag non-integer":   {"", []string{"--max-lanes", "two"}, 2, []string{"usage:"}},
		"env zero":           {"0", nil, 1, []string{lane.MaxLanesEnv, "at least 1", "0"}},
		"env non-integer":    {"two", nil, 1, []string{lane.MaxLanesEnv, "integer", "two"}},
	} {
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		t.Setenv(lane.MaxLanesEnv, tc.env)
		args := append([]string{"claim", "-C", e.root}, tc.args...)
		code, _, errb := hyp(args...)
		if code != tc.wantCode {
			t.Errorf("%s: code %d, want %d (stderr %q)", name, code, tc.wantCode, errb)
		}
		for _, want := range tc.wants {
			if !strings.Contains(errb, want) {
				t.Errorf("%s: stderr %q missing %q", name, errb, want)
			}
		}
		if w := e.writes(); len(w) != 0 {
			t.Errorf("%s: wrote to the board: %v", name, w)
		}
		if ents, _ := os.ReadDir(e.wd); len(ents) != 1 {
			t.Errorf("%s: created worktree files: %v", name, ents)
		}
	}
}

func issueNodeWithBody(id, title string, number int, priority, body, authorJSON string) string {
	return fmt.Sprintf(`{
		"id": %q, "type": "ISSUE", "isArchived": false, "createdAt": "2026-12-01T09:00:00Z",
		"content": {
			"contentId": "I_%s", "title": %q, "body": %q,
			"number": %d, "url": "https://github.com/acme/widgets/issues/%d",
			"repository": {"nameWithOwner": "acme/widgets"}, "labels": {"nodes": []},
			"author": %s
		},
		"status": {"name": "Ready"}, "priority": {"name": %q}, "size": {"name": "S"}, "lane": null
	}`, id, id, title, body, number, number, authorJSON, priority)
}

// GitHub Projects reads can lag a few seconds behind a write. A second claim that runs before
// the board lists the first claim's Lane and Status writes must still count the host's own
// open lane records: it must not take the same item, the same slot, or an overlapping item,
// and must refuse once max_lanes is reached.
func TestClaimCountsLocalLanesWhenBoardLags(t *testing.T) {
	owner := `{"login":"acme","__typename":"User"}`
	bodyA := "First.\n\n```hyperion\nclass = \"routine\"\nacceptance = [\"alpha works\"]\npaths = [\"internal/alpha\"]\ndone_when = \"go test ./internal/alpha\"\n```\n"
	bodyOverlap := "Overlaps alpha.\n\n```hyperion\nclass = \"routine\"\nacceptance = [\"sub works\"]\npaths = [\"internal/alpha/sub.go\"]\ndone_when = \"go test ./internal/alpha\"\n```\n"
	bodyB := "Second.\n\n```hyperion\nclass = \"routine\"\nacceptance = [\"beta works\"]\npaths = [\"internal/beta\"]\ndone_when = \"go test ./internal/beta\"\n```\n"
	bodyC := "Third.\n\n```hyperion\nclass = \"routine\"\nacceptance = [\"gamma works\"]\npaths = [\"internal/gamma\"]\ndone_when = \"go test ./internal/gamma\"\n```\n"

	// The fake board never updates its Items response between claims, simulating read lag.
	staleItems := claimItemsDoc(
		issueNodeWithBody("PVTI_lag01", "feat(alpha): First item", 101, "P0", bodyA, owner),
		issueNodeWithBody("PVTI_lag02", "feat(alpha): Overlapping item", 102, "P0", bodyOverlap, owner),
		issueNodeWithBody("PVTI_lag03", "feat(beta): Second item", 103, "P1", bodyB, owner),
		issueNodeWithBody("PVTI_lag04", "feat(gamma): Third item", 104, "P2", bodyC, owner),
	)
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("SetField", "claim-set-lane.json").On("SetStatus", "claim-set-status.json")
		s.Reset("Items").OnRaw("Items", 200, staleItems)
	})

	// First claim takes PVTI_lag01 into slot 1.
	code, out1, errb1 := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("first claim: code %d, stderr %q", code, errb1)
	}
	var first lane.Info
	if err := json.Unmarshal([]byte(out1), &first); err != nil {
		t.Fatalf("first claim JSON: %v in %q", err, out1)
	}
	if first.Item != "PVTI_lag01" || first.Lane != "1" {
		t.Fatalf("first claim = %+v, want PVTI_lag01 in lane 1", first)
	}

	// Second bare claim against the same stale board must skip PVTI_lag01 (already in lane 1)
	// and PVTI_lag02 (overlaps lane 1), and claim PVTI_lag03 into slot 2.
	code, out2, errb2 := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("second claim: code %d, stderr %q", code, errb2)
	}
	var second lane.Info
	if err := json.Unmarshal([]byte(out2), &second); err != nil {
		t.Fatalf("second claim JSON: %v in %q", err, out2)
	}
	if second.Item != "PVTI_lag03" || second.Lane != "2" {
		t.Fatalf("second claim = %+v, want PVTI_lag03 in lane 2", second)
	}
	for _, want := range []string{"acme/widgets#101", "already in lane 1", "acme/widgets#102", "paths overlap lane 1"} {
		if !strings.Contains(errb2, want) {
			t.Errorf("second claim stderr missing %q:\n%s", want, errb2)
		}
	}

	// Third claim must refuse because max_lanes (2) is full, without writing to the board.
	writesBefore := len(e.writes())
	code, _, errb3 := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb3, "2 of 2 lanes are running") {
		t.Fatalf("third claim: code %d, stderr %q", code, errb3)
	}
	if len(e.writes()) != writesBefore {
		t.Errorf("refused third claim wrote to the board: %v", e.writes()[writesBefore:])
	}
}

func TestClaimNamedItemRefusedWhenLocalLaneExists(t *testing.T) {
	owner := `{"login":"acme","__typename":"User"}`
	bodyA := "First.\n\n```hyperion\nclass = \"routine\"\nacceptance = [\"alpha works\"]\npaths = [\"internal/alpha\"]\ndone_when = \"go test ./internal/alpha\"\n```\n"
	staleItems := claimItemsDoc(
		issueNodeWithBody("PVTI_lag01", "feat(alpha): First item", 101, "P0", bodyA, owner),
	)
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.On("SetField", "claim-set-lane.json").On("SetStatus", "claim-set-status.json")
		s.Reset("Items").OnRaw("Items", 200, staleItems)
	})

	if code, _, errb := hyp("claim", "-C", e.root, "acme/widgets#101"); code != 0 {
		t.Fatalf("first claim: code %d, stderr %q", code, errb)
	}
	writesBefore := len(e.writes())
	code, _, errb := hyp("claim", "-C", e.root, "acme/widgets#101")
	if code != 1 || !strings.Contains(errb, "already in lane 1") {
		t.Fatalf("second named claim: code %d, stderr %q", code, errb)
	}
	if len(e.writes()) != writesBefore {
		t.Errorf("refused second named claim wrote to the board: %v", e.writes()[writesBefore:])
	}
}

func TestClaimRefusesCorruptLocalLaneRecord(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	p, err := lanerec.StatePath(e.jr, "acme-widgets", "PVTI_corrupt01")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "PVTI_corrupt01.lane.json") {
		t.Fatalf("corrupt record: code %d, stderr %q", code, errb)
	}
	if w := e.writes(); len(w) != 0 {
		t.Errorf("corrupt record wrote to the board: %v", w)
	}
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func writePoolsConfig(t *testing.T, body string) {
	t.Helper()
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	writeClaudeToken(t)
	dir := filepath.Join(cfg, "hyperion")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, quota.ConfigFileName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func setClaimClock(t *testing.T, now time.Time) {
	t.Helper()
	old := clock
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = old })
}

func TestClaimQuotaGatesRefuseBeforeGitHubWrites(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	poolsBody, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	// claim-items.json has 1 running board lane (PVTI_claim0104), so cost = 0.07 * (1+1) = 0.14.
	// Halfway through the week (84h until reset): pace = 0.70 * 0.5 = 0.35. Reserve limit = 1 - 0.20 = 0.80.
	weeklyReset := now.Add(84 * time.Hour)
	shortReset := now.Add(2 * time.Hour)
	fresh := now.Add(-2 * time.Minute)
	stale := now.Add(-15 * time.Minute)

	cases := []struct {
		name    string
		windows map[string]quota.Window // nil writes no snapshot
		want    []string
	}{
		{
			name: "missing snapshot",
			want: []string{"pool claude", "seven_day", "weekly pace", "missing usage snapshot"},
		},
		{
			name: "ahead of weekly pace",
			windows: map[string]quota.Window{
				"seven_day": {Used: 0.22, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource}, // 0.22 + 0.14 = 0.36 > 0.35
				"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource},
			},
			want: []string{"pool claude", "seven_day", "weekly pace", "exceeds 35.0% pace"},
		},
		{
			name: "past window reserve",
			windows: map[string]quota.Window{
				"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
				"five_hour": {Used: 0.67, ResetsAt: shortReset, SeenAt: fresh, Source: quota.ClaudeSource}, // 0.67 + 0.14 = 0.81 > 0.80
			},
			want: []string{"pool claude", "five_hour", "window reserve", "exceeds 80.0% limit"},
		},
		{
			name: "stale before reset",
			windows: map[string]quota.Window{
				"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: fresh, Source: quota.ClaudeSource},
				"five_hour": {Used: 0.10, ResetsAt: shortReset, SeenAt: stale, Source: quota.ClaudeSource},
			},
			want: []string{"pool claude", "five_hour", "window reserve", "stale"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setClaimClock(t, now)
			writePoolsConfig(t, string(poolsBody))
			e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
			if tc.windows != nil {
				if err := quota.Write(e.jr.Root, "claude", tc.windows); err != nil {
					t.Fatal(err)
				}
			}
			code, out, errb := hyp("claim", "-C", e.root)
			if code != 1 || out != "" {
				t.Fatalf("code = %d, out = %q, stderr = %q; want 1 and empty stdout", code, out, errb)
			}
			for _, w := range tc.want {
				if !strings.Contains(errb, w) {
					t.Errorf("stderr lacks %q:\n%s", w, errb)
				}
			}
			if w := e.writes(); len(w) != 0 {
				t.Errorf("refused claim wrote to GitHub: %v", w)
			}
			wt := filepath.Join(e.wd, "acme-widgets-add-widget-export")
			if fileExists(wt) {
				t.Errorf("refused claim created worktree %s", wt)
			}
		})
	}
}

func TestClaimQuotaAllowsAtPaceAndStalePastReset(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	poolsBody, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	weeklyReset := now.Add(84 * time.Hour) // 50% elapsed -> pace 0.35

	t.Run("at weekly pace with 1 running lane", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		// 1 running lane on board => cost = 0.14. 0.21 + 0.14 == 0.35 (at pace), 0.66 + 0.14 == 0.80 (at reserve).
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.21, ResetsAt: weeklyReset, SeenAt: now.Add(-1 * time.Minute), Source: quota.ClaudeSource},
			"five_hour": {Used: 0.66, ResetsAt: now.Add(2 * time.Hour), SeenAt: now.Add(-1 * time.Minute), Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		if code, _, errb := hyp("claim", "-C", e.root); code != 0 {
			t.Fatalf("claim at pace failed: code %d, stderr %q", code, errb)
		}
	})

	t.Run("stale past reset counts as 0 used", func(t *testing.T) {
		setClaimClock(t, now)
		writePoolsConfig(t, string(poolsBody))
		e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
		// five_hour was 95% used 4h ago, reset 1h ago -> 0 used.
		if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
			"seven_day": {Used: 0.10, ResetsAt: weeklyReset, SeenAt: now.Add(-1 * time.Minute), Source: quota.ClaudeSource},
			"five_hour": {Used: 0.95, ResetsAt: now.Add(-1 * time.Hour), SeenAt: now.Add(-4 * time.Hour), Source: quota.ClaudeSource},
		}); err != nil {
			t.Fatal(err)
		}
		if code, _, errb := hyp("claim", "-C", e.root); code != 0 {
			t.Fatalf("claim with stale past-reset window failed: code %d, stderr %q", code, errb)
		}
	})
}

func TestClaimQuotaCountsCrossProjectLanesAndSkipsOtherHarnesses(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	poolsBody, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	setClaimClock(t, now)
	writePoolsConfig(t, string(poolsBody))

	// Board has 1 running lane (PVTI_claim0104). Give it a local record on harness "agy" so it
	// does NOT count against the claude pool, and put a running claude lane in another project
	// on this host so running(claude) = 1 -> cost = 0.14.
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	if err := lane.Save(e.jr, lane.Info{Project: "acme-widgets", Item: "PVTI_claim0104", Lane: "1", Harness: "agy", Worktree: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if err := lane.Save(e.jr, lane.Info{Project: "other-project", Item: "PVTI_other01", Lane: "1", Harness: "claude", Worktree: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	// With running = 1 (cost = 0.14) and pace = 0.35: used = 0.22 => 0.22 + 0.14 = 0.36 > 0.35 -> refuses.
	if err := quota.Write(e.jr.Root, "claude", map[string]quota.Window{
		"seven_day": {Used: 0.22, ResetsAt: now.Add(84 * time.Hour), SeenAt: now, Source: quota.ClaudeSource},
		"five_hour": {Used: 0.10, ResetsAt: now.Add(2 * time.Hour), SeenAt: now, Source: quota.ClaudeSource},
	}); err != nil {
		t.Fatal(err)
	}
	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "14.0% cost") {
		t.Fatalf("expected cross-project running claude lane to produce 14.0%% cost refusal; got code %d, stderr %q", code, errb)
	}
	if w := e.writes(); len(w) != 0 {
		t.Errorf("refused claim wrote to GitHub: %v", w)
	}

	// Remove the other project's claude lane: now running(claude) = 0 (since PVTI_claim0104 is agy),
	// cost = 0.07, 0.22 + 0.07 = 0.29 <= 0.35 -> allowed!
	if err := lanerec.RemoveState(e.jr, "other-project", "PVTI_other01"); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := hyp("claim", "-C", e.root); code != 0 {
		t.Fatalf("expected claim allowed when only running lane uses agy; code %d, stderr %q", code, errb)
	}
}

func TestClaimQuotaUnpacedWhenHarnessHasNoPool(t *testing.T) {
	poolsBody, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	writePoolsConfig(t, string(poolsBody))
	agyAdapter := claimAdapter + "\n[harness]\norder = [\"agy\"]\n"
	e := newClaimEnv(t, agyAdapter, "claim-items.json", writeOps)
	// No snapshot exists at all, yet agy has no pool configured so claim succeeds.
	if code, _, errb := hyp("claim", "-C", e.root); code != 0 {
		t.Fatalf("expected agy claim to be unpaced: code %d, stderr %q", code, errb)
	}
}

func TestClaimQuotaRefusesInvalidPoolsConfig(t *testing.T) {
	writePoolsConfig(t, "[pools.claude]\nharness = \"claude\"\nweekly_share = 2.0\nwindow_reserve = 0.2\n")
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "weekly_share") {
		t.Fatalf("expected invalid pools.toml refusal, got code %d, stderr %q", code, errb)
	}
	if w := e.writes(); len(w) != 0 {
		t.Errorf("refused claim wrote to GitHub: %v", w)
	}
}

func TestClaimSelfAlsoEnforcesQuotaGates(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	poolsBody, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	setClaimClock(t, now)
	writePoolsConfig(t, string(poolsBody))
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	code, _, errb := hyp("claim", "-C", e.root, "--self", "--harness", "claude-code")
	if code != 1 || !strings.Contains(errb, "pool claude") || !strings.Contains(errb, "missing usage snapshot") {
		t.Fatalf("expected --self claude-code claim to be gated by claude pool: code %d, stderr %q", code, errb)
	}
	if w := e.writes(); len(w) != 0 {
		t.Errorf("refused --self claim wrote to GitHub: %v", w)
	}
}
