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
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

type nextFakePR struct {
	Number         int
	Title          string
	URL            string
	State          string // OPEN, MERGED, CLOSED
	Draft          bool
	Branch         string
	Head           string
	Base           string
	Mergeable      string // MERGEABLE, CONFLICTING, UNKNOWN
	ReviewDecision string // "", APPROVED, CHANGES_REQUESTED, REVIEW_REQUIRED
	Author         string
	CreatedAt      string
	Checks         []map[string]any
}

type nextFakeGitHub struct {
	t         *testing.T
	mu        sync.Mutex
	wantToken string
	appMode   bool
	prs       []nextFakePR
	failOpen  bool
	failPR    map[int]bool
	perms     []map[string]any
	revoked   int
	queries   int
	refs      *fakeRefs // claim locks
}

func (f *nextFakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.appMode {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/widgets/installation":
			fmt.Fprint(w, `{"id": 42, "app_slug": "acme-bot", "repository_selection": "selected"}`)
			return
		case r.Method == http.MethodPost && r.URL.Path == "/app/installations/42/access_tokens":
			var body struct {
				Repositories []string       `json:"repositories"`
				Permissions  map[string]any `json:"permissions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.perms = append(f.perms, body.Permissions)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"token": %q}`, f.wantToken)
			return
		case r.Method == http.MethodDelete && r.URL.Path == "/installation/token":
			if r.Header.Get("Authorization") != "Bearer "+f.wantToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			f.revoked++
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	if r.Header.Get("Authorization") != "Bearer "+f.wantToken {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"message": "Bad credentials"}`)
		return
	}
	if f.refs == nil {
		f.refs = newFakeRefs() // no claim locks unless a test plants some
	}
	if f.refs.serve(w, r, "/repos/acme/widgets") {
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/graphql" {
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	b, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(b, &req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.queries++

	if strings.Contains(req.Query, "pullRequests(states: OPEN") {
		if f.failOpen {
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, `{"message": "Bad Gateway"}`)
			return
		}
		var nodes []map[string]any
		for _, p := range f.prs {
			if p.State != "" && p.State != "OPEN" {
				continue
			}
			nodes = append(nodes, map[string]any{
				"number":         p.Number,
				"title":          p.Title,
				"url":            p.urlOrDefault(),
				"isDraft":        p.Draft,
				"headRefName":    p.Branch,
				"headRefOid":     p.headOrDefault(),
				"baseRefName":    p.baseOrDefault(),
				"mergeable":      p.mergeableOrDefault(),
				"reviewDecision": nilIfEmpty(p.ReviewDecision),
				"createdAt":      p.createdOrDefault(),
				"author":         map[string]any{"login": p.authorOrDefault()},
			})
		}
		if nodes == nil {
			nodes = []map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"pullRequests": map[string]any{"nodes": nodes},
				},
			},
		})
		return
	}

	if strings.Contains(req.Query, "pullRequest(number:") {
		num := int(req.Variables["number"].(float64))
		if f.failPR[num] {
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, `{"message": "Bad Gateway"}`)
			return
		}
		for _, p := range f.prs {
			if p.Number != num {
				continue
			}
			state := p.State
			if state == "" {
				state = "OPEN"
			}
			var rollup any
			if len(p.Checks) > 0 {
				rollup = map[string]any{
					"contexts": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": "c1"},
						"nodes":    p.Checks,
					},
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"pullRequest": map[string]any{
							"number":         p.Number,
							"url":            p.urlOrDefault(),
							"state":          state,
							"isDraft":        p.Draft,
							"mergeable":      p.mergeableOrDefault(),
							"headRefOid":     p.headOrDefault(),
							"baseRefName":    p.baseOrDefault(),
							"createdAt":      p.createdOrDefault(),
							"reviewDecision": nilIfEmpty(p.ReviewDecision),
							"commits": map[string]any{
								"nodes": []map[string]any{{
									"commit": map[string]any{
										"oid":               p.headOrDefault(),
										"committedDate":     p.createdOrDefault(),
										"statusCheckRollup": rollup,
									},
								}},
							},
						},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"repository": map[string]any{"pullRequest": nil}},
		})
		return
	}

	if strings.Contains(req.Query, "query DefaultBranchChecks(") {
		// The brief's look at the default branch: nothing has reported on it.
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"repository": map[string]any{"defaultBranchRef": nil}}})
		return
	}

	f.t.Errorf("unexpected GraphQL query: %s", req.Query)
	w.WriteHeader(http.StatusBadRequest)
}

func (p nextFakePR) urlOrDefault() string {
	if p.URL != "" {
		return p.URL
	}
	return fmt.Sprintf("https://github.com/acme/widgets/pull/%d", p.Number)
}
func (p nextFakePR) headOrDefault() string {
	if p.Head != "" {
		return p.Head
	}
	return "abc123"
}
func (p nextFakePR) baseOrDefault() string {
	if p.Base != "" {
		return p.Base
	}
	return "main"
}
func (p nextFakePR) mergeableOrDefault() string {
	if p.Mergeable != "" {
		return p.Mergeable
	}
	return "MERGEABLE"
}
func (p nextFakePR) authorOrDefault() string {
	if p.Author != "" {
		return p.Author
	}
	return "acme-bot"
}
func (p nextFakePR) createdOrDefault() string {
	if p.CreatedAt != "" {
		return p.CreatedAt
	}
	return "2026-12-12T09:50:00Z"
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func greenCheck(name string) map[string]any {
	return map[string]any{
		"__typename":  "CheckRun",
		"name":        name,
		"status":      "COMPLETED",
		"conclusion":  "SUCCESS",
		"detailsUrl":  "https://github.com/acme/widgets/actions/runs/55/job/9001",
		"startedAt":   "2026-12-12T09:51:00Z",
		"completedAt": "2026-12-12T09:55:00Z",
		"databaseId":  9001,
		"isRequired":  true,
	}
}

func failedCheck(name string) map[string]any {
	return map[string]any{
		"__typename":  "CheckRun",
		"name":        name,
		"status":      "COMPLETED",
		"conclusion":  "FAILURE",
		"detailsUrl":  "https://github.com/acme/widgets/actions/runs/55/job/9002",
		"title":       "2 tests failed",
		"startedAt":   "2026-12-12T09:51:00Z",
		"completedAt": "2026-12-12T09:55:00Z",
		"databaseId":  9002,
		"isRequired":  true,
	}
}

func pendingCheck(name string) map[string]any {
	return map[string]any{
		"__typename": "CheckRun",
		"name":       name,
		"status":     "IN_PROGRESS",
		"conclusion": nil,
		"detailsUrl": "https://github.com/acme/widgets/actions/runs/55/job/9003",
		"startedAt":  "2026-12-12T09:58:00Z",
		"databaseId": 9003,
		"isRequired": true,
	}
}

type nextEnv struct {
	t        *testing.T
	board    *boardtest.Server
	gh       *nextFakeGitHub
	root     string
	stateDir string
	jr       *journal.Journal
	now      time.Time
	foreman  nextForeman
}

func newNextEnv(t *testing.T) *nextEnv {
	t.Helper()
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

	bs := boardtest.New(t).On("Project", "project.json")
	gh := &nextFakeGitHub{t: t, wantToken: boardtest.Token, failPR: map[int]bool{}, refs: newFakeRefs()}
	ghSrv := httptest.NewServer(gh)

	oldBoardAPI, oldAPIBase, oldGhToken, oldClock, oldForeman := boardAPI, apiBase, ghToken, clock, findForeman
	boardAPI = bs.URL
	apiBase = ghSrv.URL
	ghToken = func(context.Context) (string, error) { return "", errors.New("gh must not run") }
	clock = func() time.Time { return now }

	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("XDG_STATE_HOME", stateDir)
	t.Setenv("HYPERION_APP_ID", "")
	t.Setenv("HYPERION_APP_KEY", "")
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv(board.TokenEnv, boardtest.Token)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	root := filepath.Join(t.TempDir(), "acme-widgets")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(claimAdapter), 0o644); err != nil {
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

	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	jr.Now = func() time.Time { return now }

	env := &nextEnv{t: t, board: bs, gh: gh, root: root, stateDir: stateDir, jr: jr, now: now}
	findForeman = func(string, string, time.Time) nextForeman { return env.foreman }
	t.Cleanup(func() {
		ghSrv.Close()
		boardAPI, apiBase, ghToken, clock, findForeman = oldBoardAPI, oldAPIBase, oldGhToken, oldClock, oldForeman
	})
	env.setItems() // default: empty board
	return env
}

func (e *nextEnv) setItems(nodes ...map[string]any) {
	e.t.Helper()
	if nodes == nil {
		nodes = []map[string]any{}
	}
	body, err := json.Marshal(map[string]any{
		"data": map[string]any{
			"node": map[string]any{
				"items": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
					"nodes":    nodes,
				},
			},
		},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.board.Reset("Items").OnRaw("Items", http.StatusOK, string(body))
}

func boardIssue(id, status, title, body, priority, laneSlot string, number int, labels ...string) map[string]any {
	var lbls []map[string]any
	for _, l := range labels {
		lbls = append(lbls, map[string]any{"name": l})
	}
	if lbls == nil {
		lbls = []map[string]any{}
	}
	var laneVal any
	if laneSlot != "" {
		laneVal = map[string]any{"text": laneSlot}
	}
	var prioVal any
	if priority != "" {
		prioVal = map[string]any{"name": priority}
	}
	var statusVal any
	if status != "" {
		statusVal = map[string]any{"name": status}
	}
	if number == 0 {
		return map[string]any{
			"id":         id,
			"type":       "DRAFT_ISSUE",
			"isArchived": false,
			"createdAt":  "2026-12-10T09:00:00Z",
			"content":    map[string]any{"title": title, "body": body},
			"status":     statusVal,
			"priority":   prioVal,
			"size":       nil,
			"lane":       laneVal,
		}
	}
	return map[string]any{
		"id":         id,
		"type":       "ISSUE",
		"isArchived": false,
		"createdAt":  "2026-12-10T09:00:00Z",
		"content": map[string]any{
			"title":      title,
			"body":       body,
			"number":     number,
			"url":        fmt.Sprintf("https://github.com/acme/widgets/issues/%d", number),
			"repository": map[string]any{"nameWithOwner": "acme/widgets"},
			"labels":     map[string]any{"nodes": lbls},
		},
		"status":   statusVal,
		"priority": prioVal,
		"size":     nil,
		"lane":     laneVal,
	}
}

func (e *nextEnv) runText() string {
	e.t.Helper()
	code, out, errb := hyp("next", "-C", e.root)
	if code != 0 {
		e.t.Fatalf("hyp next: code %d, stderr %q", code, errb)
	}
	return out
}

func (e *nextEnv) runJSON() nextReport {
	e.t.Helper()
	code, out, errb := hyp("next", "-C", e.root, "--json")
	if code != 0 {
		e.t.Fatalf("hyp next --json: code %d, stderr %q", code, errb)
	}
	var rep nextReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		e.t.Fatalf("unmarshal %v in %q", err, out)
	}
	return rep
}

func (e *nextEnv) assertReadOnly() {
	e.t.Helper()
	for _, op := range e.board.Ops() {
		if op != "Project" && op != "Items" {
			e.t.Errorf("hyp next sent board write %q", op)
		}
	}
}

func TestNextIdleBoard(t *testing.T) {
	e := newNextEnv(t)
	e.setItems(boardIssue("PVTI_done0001", board.Done, "Finished work", "", "P1", "", 10))

	text := e.runText()
	for _, want := range []string{
		"Next: idle -- no running lanes, no open pull requests, no items in Needs you, and Ready is empty",
		"Project: acme-widgets (acme/widgets)",
		"Foreman: not running",
		"Board: 0 Inbox, 0 Ready, 0 In progress, 0 In review, 0 Needs you",
		"Lanes: none (0/2 slots)",
		"Pull requests: none",
		"Needs you: none",
		"Ready: none",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("plain text lacks %q:\n%s", want, text)
		}
	}
	if lines := strings.Split(strings.TrimSpace(text), "\n"); len(lines) > 12 {
		t.Errorf("idle brief is %d lines, want <= 12:\n%s", len(lines), text)
	}

	rep := e.runJSON()
	if rep.Project != "acme-widgets" || rep.Repo != "acme/widgets" || rep.Foreman.Running || len(rep.Next) != 1 || rep.Next[0].Kind != "idle" {
		t.Fatalf("json report: %+v", rep)
	}
	if rep.Board.Done != 1 || rep.ReadyTotal != 0 || len(rep.Lanes) != 0 || len(rep.PullRequests) != 0 || len(rep.NeedsYou) != 0 {
		t.Fatalf("unexpected counts: %+v", rep)
	}
	e.assertReadOnly()
	// Idle read should not create a state directory on disk.
	if _, err := os.Stat(e.stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("idle hyp next touched state dir: %v", err)
	}
}

func TestNextRunningLane(t *testing.T) {
	e := newNextEnv(t)
	e.foreman = nextForeman{
		Running: true,
		PID:     4242,
		Since:   e.now.Add(-45 * time.Minute).Format(time.RFC3339),
		AgeSecs: 45 * 60,
	}

	// Lane 1 on another host, lane 2 local, plus Ready items (gated P0 + claimable P1).
	e.setItems(
		boardIssue("PVTI_lane0001", board.InProgress, "Other host work", "```hyperion\npaths = [\"internal/board\"]\n```\n", "P1", "1", 12),
		boardIssue("PVTI_lane0002", board.InProgress, "feat(export): Add widget export", "```hyperion\npaths = [\"internal/export\"]\n```\n", "P1", "2", 31),
		boardIssue("PVTI_ready001", board.Ready, "Gated P0 item", "```hyperion\nlabels = [\"risk:high\"]\npaths = [\"internal/gated\"]\n```\n", "P0", "", 0),
		boardIssue("PVTI_ready002", board.Ready, "Next ready item", "```hyperion\npaths = [\"docs\"]\n```\n", "P1", "", 0),
	)
	e.jr.Now = func() time.Time { return e.now.Add(-20 * time.Minute) }
	if _, err := e.jr.Append("acme-widgets", "PVTI_lane0002", lanerec.KindClaim, map[string]any{
		"worktree": filepath.Join(e.root, "..", "wt-export"),
		"branch":   "feat/add-widget-export",
		"lane":     "2",
	}); err != nil {
		t.Fatal(err)
	}
	if err := hook.WriteBeat(e.jr, lanerec.Info{Project: "acme-widgets", Item: "PVTI_lane0002"}, hook.Beat{
		Time:  e.now.Add(-3 * time.Minute),
		Event: "PostToolUse",
		Tool:  "Bash",
	}); err != nil {
		t.Fatal(err)
	}

	// 2/2 slots full, foreman running: should wait for running lanes and report last sign of life.
	text := e.runText()
	for _, want := range []string{
		"Next: let 2 running lanes finish",
		"Foreman: running (pid 4242, up 45m)",
		"Lanes (2/2):",
		"lane 1  acme/widgets#12  In progress  other-host  other host",
		"lane 2  acme/widgets#31  In progress  working  last: PostToolUse (Bash) 3m ago",
		"Ready (2):",
		"PVTI_ready001 [P0] Gated P0 item (blocked: all 2 lane slots are full)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("full lanes plain text lacks %q:\n%s", want, text)
		}
	}
	rep := e.runJSON()
	if len(rep.Next) != 1 || rep.Next[0].Kind != "wait" {
		t.Fatalf("want wait action, got %+v", rep.Next)
	}
	if len(rep.Lanes) != 2 || rep.Lanes[1].LastEvent != "PostToolUse" || rep.Lanes[1].LastTool != "Bash" || rep.Lanes[1].LastAgeSecs != 180 {
		t.Fatalf("lane 2 = %+v", rep.Lanes)
	}

	// Free one slot and stop foreman: should recommend starting the foreman AND claiming P1 (skipping gated P0).
	e.foreman = nextForeman{}
	e.setItems(
		boardIssue("PVTI_lane0002", board.InProgress, "feat(export): Add widget export", "```hyperion\npaths = [\"internal/export\"]\n```\n", "P1", "2", 31),
		boardIssue("PVTI_ready001", board.Ready, "Gated P0 item", "```hyperion\nlabels = [\"risk:high\"]\npaths = [\"internal/gated\"]\n```\n", "P0", "", 0),
		boardIssue("PVTI_ready002", board.Ready, "Next ready item", "```hyperion\npaths = [\"docs\"]\n```\n", "P1", "", 0),
	)
	rep = e.runJSON()
	if len(rep.Next) != 2 || rep.Next[0].Kind != "start-foreman" || rep.Next[1].Kind != "claim" || rep.Next[1].Item != "PVTI_ready002" {
		t.Fatalf("free slot + no foreman: %+v", rep.Next)
	}
	if len(rep.Ready) != 2 || rep.Ready[0].Claimable || !strings.Contains(rep.Ready[0].Blocked, "human-gated") || !rep.Ready[1].Claimable {
		t.Fatalf("ready = %+v", rep.Ready)
	}

	// Lane ended its turn with an unpushed commit and no foreman: recommends push-lane.
	wt := filepath.Join(t.TempDir(), "wt-unpushed")
	if _, err := lane.Git(context.Background(), e.root, "worktree", "add", "-q", "-b", "feat/add-widget-export", wt, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(context.Background(), wt, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-q", "--allow-empty", "-m", "feat: export"); err != nil {
		t.Fatal(err)
	}
	e.jr.Now = func() time.Time { return e.now.Add(-5 * time.Minute) }
	if _, err := e.jr.Append("acme-widgets", "PVTI_lane0002", lanerec.KindClaim, map[string]any{
		"worktree": wt, "branch": "feat/add-widget-export", "lane": "2",
	}); err != nil {
		t.Fatal(err)
	}
	if err := hook.WriteBeat(e.jr, lanerec.Info{Project: "acme-widgets", Item: "PVTI_lane0002"}, hook.Beat{
		Time:  e.now.Add(-1 * time.Minute),
		Event: "Stop",
	}); err != nil {
		t.Fatal(err)
	}
	rep = e.runJSON()
	if len(rep.Next) == 0 || rep.Next[0].Kind != "push-lane" || rep.Lanes[0].UnpushedCommits != 1 {
		t.Fatalf("unpushed lane: next=%+v lanes=%+v", rep.Next, rep.Lanes)
	}

	// Merged PR on a running lane with no foreman: recommends close-lane.
	head, _ := lane.Git(context.Background(), wt, "rev-parse", "HEAD")
	e.jr.Now = func() time.Time { return e.now.Add(-30 * time.Second) }
	if _, err := e.jr.Append("acme-widgets", "PVTI_lane0002", lanerec.KindPush, map[string]any{
		"sha": head, "branch": "feat/add-widget-export", "pr": 9,
	}); err != nil {
		t.Fatal(err)
	}
	e.gh.prs = []nextFakePR{{Number: 9, Title: "feat(export): Add widget export", State: "MERGED", Branch: "feat/add-widget-export", Head: head}}
	rep = e.runJSON()
	if len(rep.Next) == 0 || rep.Next[0].Kind != "close-lane" || rep.Next[0].PR != 9 || rep.Lanes[0].Verdict != "merged" {
		t.Fatalf("merged lane: next=%+v lanes=%+v", rep.Next, rep.Lanes)
	}
	e.assertReadOnly()
}

func TestNextPullRequestAwaitingReview(t *testing.T) {
	e := newNextEnv(t)
	e.foreman = nextForeman{Running: true, PID: 777, Since: e.now.Add(-15 * time.Minute).Format(time.RFC3339), AgeSecs: 900}
	e.setItems(
		boardIssue("PVTI_rev00001", board.InReview, "feat(export): Add widget export", "", "P1", "2", 31),
	)
	e.jr.Now = func() time.Time { return e.now.Add(-20 * time.Minute) }
	_, _ = e.jr.Append("acme-widgets", "PVTI_rev00001", lanerec.KindClaim, map[string]any{
		"worktree": "/tmp/nonexistent-wt", "branch": "feat/add-widget-export", "lane": "2",
	})
	e.jr.Now = func() time.Time { return e.now.Add(-10 * time.Minute) }
	_, _ = e.jr.Append("acme-widgets", "PVTI_rev00001", lanerec.KindPush, map[string]any{
		"sha": "abc123", "branch": "feat/add-widget-export", "pr": 7,
	})
	_ = hook.WriteBeat(e.jr, lanerec.Info{Project: "acme-widgets", Item: "PVTI_rev00001"}, hook.Beat{
		Time:  e.now.Add(-10 * time.Minute),
		Event: "Stop",
	})
	e.gh.prs = []nextFakePR{
		{
			Number: 7,
			Title:  "feat(export): Add widget export",
			Branch: "feat/add-widget-export",
			Checks: []map[string]any{greenCheck("build"), greenCheck("lint")},
		},
	}

	text := e.runText()
	for _, want := range []string{
		"Next: review PR #7 (feat(export): Add widget export) -- CI is green (all 2 checks passed), awaiting review",
		"Pull requests (1):",
		"#7  awaiting-review  CI: green (all 2 checks passed)  lane 2  feat(export): Add widget export  https://github.com/acme/widgets/pull/7",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("awaiting review text lacks %q:\n%s", want, text)
		}
	}
	rep := e.runJSON()
	if len(rep.Next) != 1 || rep.Next[0].Kind != "review" || rep.Next[0].PR != 7 {
		t.Fatalf("next = %+v", rep.Next)
	}
	if len(rep.PullRequests) != 1 || rep.PullRequests[0].State != "awaiting-review" || rep.PullRequests[0].Lane != "2" {
		t.Fatalf("prs = %+v", rep.PullRequests)
	}

	// Cover the other PR states: ready-to-merge, changes-requested, conflict, waiting-on-ci, draft.
	e.setItems()
	e.gh.prs = []nextFakePR{
		{Number: 11, Title: "Approved PR", ReviewDecision: "APPROVED", Checks: []map[string]any{greenCheck("build")}},
		{Number: 12, Title: "Needs changes", ReviewDecision: "CHANGES_REQUESTED", Checks: []map[string]any{greenCheck("build")}},
		{Number: 13, Title: "Conflicting PR", Mergeable: "CONFLICTING", Checks: []map[string]any{greenCheck("build")}},
		{Number: 14, Title: "Pending CI PR", Checks: []map[string]any{pendingCheck("build")}},
		{Number: 15, Title: "Draft PR", Draft: true, Checks: []map[string]any{greenCheck("build")}},
	}
	rep = e.runJSON()
	gotStates := map[int]string{}
	for _, pr := range rep.PullRequests {
		gotStates[pr.Number] = pr.State
	}
	wantStates := map[int]string{
		11: "ready-to-merge",
		12: "changes-requested",
		13: "conflict",
		14: "waiting-on-ci",
		15: "draft",
	}
	if !reflect.DeepEqual(gotStates, wantStates) {
		t.Fatalf("PR states = %v, want %v", gotStates, wantStates)
	}
	if len(rep.Next) != 3 || rep.Next[0].Kind != "merge" || rep.Next[1].Kind != "changes-requested" || rep.Next[2].Kind != "fix-ci" {
		t.Fatalf("PR actions = %+v", rep.Next)
	}

	// Only a pending PR: Next waits for CI.
	e.gh.prs = []nextFakePR{{Number: 14, Title: "Pending CI PR", Checks: []map[string]any{pendingCheck("build")}}}
	rep = e.runJSON()
	if len(rep.Next) != 1 || rep.Next[0].Kind != "wait" || rep.Next[0].PR != 14 {
		t.Fatalf("pending CI only: %+v", rep.Next)
	}
	e.assertReadOnly()
}

func TestNextItemInNeedsYou(t *testing.T) {
	e := newNextEnv(t)
	e.foreman = nextForeman{Running: true, PID: 888, Since: e.now.Add(-30 * time.Minute).Format(time.RFC3339), AgeSecs: 1800}
	e.setItems(
		boardIssue("PVTI_ny000001", board.NeedsYou, "feat(export): Add widget export", "", "P1", "2", 31),
		boardIssue("PVTI_ny000002", board.NeedsYou, "Risky migration", "```hyperion\nlabels = [\"risk:high\"]\n```\n", "P0", "", 40, "risk:high"),
		boardIssue("PVTI_ny000003", board.NeedsYou, "Manually moved item", "", "P2", "", 41),
	)
	e.jr.Now = func() time.Time { return e.now.Add(-25 * time.Minute) }
	_, _ = e.jr.Append("acme-widgets", "PVTI_ny000001", lanerec.KindClaim, map[string]any{
		"worktree": "/tmp/nonexistent-wt", "branch": "feat/add-widget-export", "lane": "2",
	})
	e.jr.Now = func() time.Time { return e.now.Add(-20 * time.Minute) }
	_, _ = e.jr.Append("acme-widgets", "PVTI_ny000001", lanerec.KindPush, map[string]any{
		"sha": "abc123", "branch": "feat/add-widget-export", "pr": 7,
	})
	e.jr.Now = func() time.Time { return e.now.Add(-15 * time.Minute) }
	_, _ = e.jr.Append("acme-widgets", "PVTI_ny000001", lanerec.KindNeedsYou, map[string]any{
		"failure_kind": "ci_failed",
		"reason":       "1 of 2 checks failed: build (failure)",
		"commented":    true,
		"screen":       "PVTI_ny000001.screen.txt",
	})
	e.gh.prs = []nextFakePR{
		{
			Number: 7,
			Title:  "feat(export): Add widget export",
			Branch: "feat/add-widget-export",
			Checks: []map[string]any{failedCheck("build"), greenCheck("lint")},
		},
	}

	text := e.runText()
	for _, want := range []string{
		"unblock acme/widgets#31 (feat(export): Add widget export) -- Needs you (ci_failed): 1 of 2 checks failed: build (failure)",
		"Needs you (3):",
		"acme/widgets#31  lane 2  [ci_failed] 1 of 2 checks failed: build (failure)  feat(export): Add widget export",
		`acme/widgets#40  [gate] under human gate "risk:high"  Risky migration`,
		"acme/widgets#41  no reason recorded in local journal  Manually moved item",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("needs-you text lacks %q:\n%s", want, text)
		}
	}

	rep := e.runJSON()
	if len(rep.NeedsYou) != 3 {
		t.Fatalf("needs_you = %+v", rep.NeedsYou)
	}
	if rep.NeedsYou[0].Kind != "ci_failed" || rep.NeedsYou[0].PR != 7 || rep.NeedsYou[0].Screen != "PVTI_ny000001.screen.txt" {
		t.Fatalf("needs_you[0] = %+v", rep.NeedsYou[0])
	}
	if rep.NeedsYou[1].Kind != "gate" || rep.NeedsYou[1].Gated != "risk:high" {
		t.Fatalf("needs_you[1] = %+v", rep.NeedsYou[1])
	}
	if rep.NeedsYou[2].Reason != "no reason recorded in local journal" {
		t.Fatalf("needs_you[2] = %+v", rep.NeedsYou[2])
	}
	// PR #7 belongs to PVTI_ny000001, so it must not also generate a duplicate fix-ci action.
	for _, a := range rep.Next {
		if a.Kind == "fix-ci" && a.PR == 7 {
			t.Errorf("duplicate fix-ci action for Needs you PR #7: %+v", rep.Next)
		}
	}
	e.assertReadOnly()
}

func TestNextUsesAppReadTokenWithoutGhLogin(t *testing.T) {
	e := newNextEnv(t)
	e.gh.appMode = true
	e.gh.wantToken = "ghs_app_read_only_token"
	e.gh.prs = []nextFakePR{
		{Number: 5, Title: "App-read PR", Checks: []map[string]any{greenCheck("build")}},
	}

	// Mint a temporary RSA key and enable App auth; ghToken fails if called.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "app.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if err := os.WriteFile(keyPath, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HYPERION_APP_ID", "12345")
	t.Setenv("HYPERION_APP_KEY", keyPath)

	rep := e.runJSON()
	if len(rep.PullRequests) != 1 || rep.PullRequests[0].Number != 5 || rep.PullRequests[0].State != "awaiting-review" {
		t.Fatalf("prs = %+v", rep.PullRequests)
	}
	wantPerms := []map[string]any{{
		"pull_requests": "read",
		"checks":        "read",
		"statuses":      "read",
		"contents":      "read",
		"metadata":      "read",
	}}
	if !reflect.DeepEqual(e.gh.perms, wantPerms) {
		t.Fatalf("minted permissions = %v, want %v", e.gh.perms, wantPerms)
	}
	if e.gh.revoked != 1 {
		t.Fatalf("revoked %d tokens, want 1", e.gh.revoked)
	}
	e.assertReadOnly()
}

func TestDetectForemanProc(t *testing.T) {
	proc := t.TempDir()
	proj := filepath.Join(t.TempDir(), "acme-main")
	wt := filepath.Join(t.TempDir(), "acme-wt")
	other := filepath.Join(t.TempDir(), "other-proj")
	for _, d := range []string{proj, wt, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(proj, ".hyperion.toml"), []byte(claimAdapter), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".hyperion.toml"), []byte(claimAdapter), 0o644); err != nil {
		t.Fatal(err)
	}

	addProc := func(base, pid string, argv []string, cwd string, mtime time.Time) {
		t.Helper()
		d := filepath.Join(base, pid)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		raw := strings.Join(argv, "\x00") + "\x00"
		if err := os.WriteFile(filepath.Join(d, "cmdline"), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		if cwd != "" {
			if err := os.Symlink(cwd, filepath.Join(d, "cwd")); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.Chtimes(d, mtime, mtime)
	}

	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	addProc(proc, "100", []string{"grep", "foreman.lua"}, proj, now.Add(-1*time.Minute))
	addProc(proc, "101", []string{"sh", "-c", "rex do rex/foreman.lua project=" + proj}, proj, now.Add(-2*time.Minute))
	addProc(proc, "102", []string{"rex", "do", "rex/foreman.lua", "project=" + other}, other, now.Add(-3*time.Minute))
	addProc(proc, "103", []string{"rex", "do", "rex/foreman.lua", "project=" + proj, "lane=rex/lane.lua"}, proj, now.Add(-10*time.Minute))

	// Exact project match (ignores grep, sh, and other-proj).
	got := detectForemanProc(proc, proj, "acme-widgets", 999, now)
	if !got.Running || got.PID != 103 || got.AgeSecs != 600 {
		t.Fatalf("exact match: %+v", got)
	}
	// Sibling worktree of the same project matches via adapter project.name.
	got = detectForemanProc(proc, wt, "acme-widgets", 999, now)
	if !got.Running || got.PID != 103 {
		t.Fatalf("worktree match: %+v", got)
	}
	// Self PID is skipped.
	got = detectForemanProc(proc, proj, "acme-widgets", 103, now)
	if got.Running {
		t.Fatalf("matched self PID: %+v", got)
	}
	// Process without project= matches via its cwd symlink.
	proc2 := t.TempDir()
	addProc(proc2, "205", []string{"rex", "do", "rex/foreman.lua"}, proj, now.Add(-2*time.Minute))
	got = detectForemanProc(proc2, proj, "acme-widgets", 999, now)
	if !got.Running || got.PID != 205 {
		t.Fatalf("cwd match: %+v", got)
	}
}

func TestNextUsageInboxAndDegradedGitHub(t *testing.T) {
	e := newNextEnv(t)

	if !strings.Contains(usage, "gh-hyperion next ") {
		t.Error("usage lacks gh-hyperion next")
	}
	for _, args := range [][]string{{"next", "extra"}, {"next", "--unknown"}} {
		code, _, _ := hyp(args...)
		if code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
	if code, _, errb := hyp("next", "-C", t.TempDir()); code != 1 || !strings.Contains(errb, ".hyperion.toml") {
		t.Errorf("missing adapter: code %d, err %q", code, errb)
	}

	// Inbox-only board suggests triaging Inbox.
	e.setItems(boardIssue("PVTI_inbox001", board.Inbox, "New idea", "", "", "", 0))
	rep := e.runJSON()
	if len(rep.Next) != 1 || rep.Next[0].Kind != "triage-inbox" || rep.Board.Inbox != 1 {
		t.Fatalf("inbox only: %+v", rep)
	}

	// Degraded GitHub PR fetch reports the warning without hiding board state.
	e.gh.failOpen = true
	text := e.runText()
	if !strings.Contains(text, "Pull requests: unavailable (pull requests:") || !strings.Contains(text, "Board: 1 Inbox") {
		t.Fatalf("degraded output:\n%s", text)
	}
	rep = e.runJSON()
	if len(rep.Errors) != 1 || !strings.Contains(rep.Errors[0], "502") {
		t.Fatalf("degraded json errors: %+v", rep.Errors)
	}
}

// A red pull request on a launched lane is the foreman's to answer (it wakes the lane); on an
// operator-run lane nothing wakes, so it stays on the operator's list.
func TestNextOperatorLaneIsNotChokedAndItsRedPRIsNotHandedToTheForeman(t *testing.T) {
	for _, mode := range []string{"", lanerec.ModeOperator} {
		t.Run("mode "+mode, func(t *testing.T) {
			e := newNextEnv(t)
			e.foreman = nextForeman{Running: true, PID: 777, Since: e.now.Add(-15 * time.Minute).Format(time.RFC3339), AgeSecs: 900}
			e.setItems(boardIssue("PVTI_lane0002", board.InProgress, "feat(export): Add widget export", "", "P1", "2", 31))
			claim := map[string]any{"worktree": "/tmp/nonexistent-wt", "branch": "feat/add-widget-export", "lane": "2"}
			if mode != "" {
				claim["mode"] = mode
			}
			e.jr.Now = func() time.Time { return e.now.Add(-2 * time.Hour) } // no heartbeat for hours
			_, _ = e.jr.Append("acme-widgets", "PVTI_lane0002", lanerec.KindClaim, claim)
			_, _ = e.jr.Append("acme-widgets", "PVTI_lane0002", lanerec.KindPush, map[string]any{"sha": "abc123", "branch": "feat/add-widget-export", "pr": 7})
			e.gh.prs = []nextFakePR{{Number: 7, Title: "feat(export): Add widget export", Branch: "feat/add-widget-export", Checks: []map[string]any{failedCheck("build")}}}
			rep := e.runJSON()
			if len(rep.Lanes) != 1 {
				t.Fatalf("lanes = %+v", rep.Lanes)
			}
			wantActivity, wantFix := "working", false
			if mode != "" {
				wantActivity, wantFix = "operator", true
			}
			if got := rep.Lanes[0].Activity; got == "choked" || (mode != "" && got != wantActivity) {
				t.Errorf("activity = %q", got)
			}
			var fix bool
			for _, n := range rep.Next {
				fix = fix || n.Kind == "fix-ci"
			}
			if fix != wantFix {
				t.Errorf("fix-ci in next = %v, want %v: %+v", fix, wantFix, rep.Next)
			}
			if mode != "" && !strings.Contains(e.runText(), "operator") {
				t.Errorf("text does not say the lane is operator-run:\n%s", e.runText())
			}
		})
	}
}
