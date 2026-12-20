package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// contextPushAPI wraps fakeAPI to record PR label additions and GraphQL calls (such as
// auto-merge mutations) without modifying push_test.go.
type contextPushAPI struct {
	*fakeAPI
	cmu       sync.Mutex
	labels    [][]string
	graphql   int
	failLabel bool
}

func (c *contextPushAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.URL.Path == "/repos/acme/widgets/issues/5/labels" {
		if r.Header.Get("Authorization") != "Bearer "+fakeToken {
			w.WriteHeader(401)
			return
		}
		c.cmu.Lock()
		defer c.cmu.Unlock()
		if c.failLabel {
			w.WriteHeader(422)
			fmt.Fprint(w, `{"message": "Validation Failed"}`)
			return
		}
		var body struct {
			Labels []string `json:"labels"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			c.fakeAPI.t.Errorf("decode labels: %v", err)
		}
		c.labels = append(c.labels, body.Labels)
		w.WriteHeader(200)
		fmt.Fprint(w, `[]`)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/graphql" {
		c.cmu.Lock()
		c.graphql++
		c.cmu.Unlock()
		c.fakeAPI.t.Errorf("unexpected GraphQL call (auto-merge must never arm on context-gated push)")
		w.WriteHeader(500)
		return
	}
	c.fakeAPI.ServeHTTP(w, r)
}

func contextLane(t *testing.T, adapterText string, mainFiles map[string]string) (laneDir, root, remote string, jr *journal.Journal, api *contextPushAPI) {
	t.Helper()
	laneDir, remote, baseAPI := setup(t)
	capi := &contextPushAPI{fakeAPI: baseAPI}
	srv := httptest.NewServer(capi)
	t.Cleanup(srv.Close)
	oldAPI := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = oldAPI })

	if len(mainFiles) > 0 {
		gitIn(t, laneDir, "switch", "-q", "main")
		for rel, content := range mainFiles {
			p := filepath.Join(laneDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		gitIn(t, laneDir, "add", ".")
		gitIn(t, laneDir, "commit", "-q", "-m", "chore: seed main")
		gitIn(t, laneDir, "push", "-q", remote, "main")
		gitIn(t, laneDir, "switch", "-q", "feat/x")
		gitIn(t, laneDir, "reset", "-q", "--hard", "main")
	}

	root = t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(adapterText), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	if err := lanerec.Save(jr, lanerec.Info{
		Project:  "acme-widgets",
		Item:     "PVTI_ctx",
		Ref:      "acme/widgets#167",
		Lane:     "1",
		Branch:   "feat/x",
		Base:     "main",
		Root:     root,
		Worktree: laneDir,
	}); err != nil {
		t.Fatal(err)
	}
	return laneDir, root, remote, jr, capi
}

func contextAdapter(gates, merge, extra string) string {
	text := scanAdapterFile("")
	if gates != "" {
		text += "\n[gates]\n" + gates + "\n"
	}
	if merge != "" {
		text += "\n[merge]\n" + merge + "\n"
	}
	if extra != "" {
		text += "\n[context]\n" + extra + "\n"
	}
	return text
}

func TestPushGatesPRTouchingAgentsMD(t *testing.T) {
	ad := contextAdapter(`human = ["risk:high", "needs:human"]`, `auto = "squash"`, "")
	laneDir, _, _, jr, api := contextLane(t, ad, map[string]string{
		".hyperion.toml": ad,
		"AGENTS.md":      "# Rules\n",
	})
	commitFile(t, laneDir, "AGENTS.md", "# Rules\n- new rule\n", "docs: update AGENTS.md")
	passHead(t, jr, "acme-widgets", "PVTI_ctx", laneDir)

	out, errb := pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "opened #5") || !strings.Contains(out, "context-gated #5") {
		t.Fatalf("out=%q err=%q", out, errb)
	}
	if strings.Contains(errb, "human-gate") {
		t.Fatalf("unexpected human-gate warning: %q", errb)
	}
	if !reflect.DeepEqual(api.labels, [][]string{{"risk:high"}}) {
		t.Fatalf("labels added = %v, want [[risk:high]]", api.labels)
	}
	if api.graphql != 0 {
		t.Fatalf("graphql calls = %d, want 0 (merge.auto must never arm)", api.graphql)
	}
	if got := api.perms[len(api.perms)-1]["issues"]; got != "write" {
		t.Errorf("PR token perms = %v, want issues=write", api.perms[len(api.perms)-1])
	}
	if api.revoked != len(api.perms) {
		t.Errorf("revoked %d of %d tokens", api.revoked, len(api.perms))
	}

	es, err := jr.Read("acme-widgets", "PVTI_ctx")
	if err != nil {
		t.Fatal(err)
	}
	es = nonVerifyEntries(es)
	if len(es) != 2 || es[0].Kind != lanerec.KindPush || es[1].Kind != lanerec.KindContextGated {
		t.Fatalf("journal = %+v, want [push, context_gated]", es)
	}
	cg := es[1].Fields
	if cg["label"] != "risk:high" || cg["pr"] != float64(5) || !reflect.DeepEqual(cg["files"], []any{"AGENTS.md"}) {
		t.Fatalf("context_gated fields = %+v", cg)
	}
}

func TestPushLeavesNormalLaneUnchanged(t *testing.T) {
	ad := contextAdapter(`human = ["risk:high", "needs:human"]`, `auto = "squash"`, "")
	laneDir, _, _, jr, api := contextLane(t, ad, map[string]string{
		".hyperion.toml": ad,
		"AGENTS.md":      "# Rules\n",
	})
	commitFile(t, laneDir, "internal/widget.go", "package internal\n", "feat: add widget")
	passHead(t, jr, "acme-widgets", "PVTI_ctx", laneDir)

	out, errb := pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "opened #5") || strings.Contains(out, "context-gated") {
		t.Fatalf("out=%q err=%q", out, errb)
	}
	if strings.Contains(errb, "human-gate") {
		t.Fatalf("unexpected human-gate warning: %q", errb)
	}
	if len(api.labels) != 0 {
		t.Fatalf("labels added = %v, want none", api.labels)
	}
	if api.graphql != 0 {
		t.Fatalf("graphql calls = %d, want 0", api.graphql)
	}
	if _, hasIssues := api.perms[len(api.perms)-1]["issues"]; hasIssues {
		t.Errorf("normal push requested issues perm unnecessarily: %v", api.perms[len(api.perms)-1])
	}
	es, err := jr.Read("acme-widgets", "PVTI_ctx")
	if err != nil {
		t.Fatal(err)
	}
	es = nonVerifyEntries(es)
	if len(es) != 1 || es[0].Kind != lanerec.KindPush {
		t.Fatalf("journal = %+v, want only [push]", es)
	}
}

func TestPushGatesExtraContextGlobFromRemoteBaseIgnoringBranchTampering(t *testing.T) {
	ad := contextAdapter(`human = ["security:gate"]`, `auto = "squash"`, `extra = ["prompts/**"]`)
	laneDir, _, _, jr, api := contextLane(t, ad, map[string]string{
		".hyperion.toml":    ad,
		"prompts/system.md": "hello\n",
	})
	// Lane edits a file matched by context.extra AND attempts to clear gates.human and
	// context.extra in its own branch's .hyperion.toml. Remote main's adapter must govern.
	commitFile(t, laneDir, "prompts/system.md", "changed\n", "feat: edit prompt")
	commitFile(t, laneDir, ".hyperion.toml", scanAdapterFile(""), "chore: try clearing gates")
	passHead(t, jr, "acme-widgets", "PVTI_ctx", laneDir)

	pushOK(t, "-C", laneDir)
	if !reflect.DeepEqual(api.labels, [][]string{{"security:gate"}}) {
		t.Fatalf("labels added = %v, want [[security:gate]]", api.labels)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_ctx")
	es = nonVerifyEntries(es)
	if len(es) != 2 || es[1].Kind != lanerec.KindContextGated {
		t.Fatalf("journal = %+v", es)
	}
	if !reflect.DeepEqual(es[1].Fields["files"], []any{".hyperion.toml", "prompts/system.md"}) {
		t.Fatalf("context_gated files = %v, want [.hyperion.toml prompts/system.md]", es[1].Fields["files"])
	}
}

func TestPushGatesRenameOutOfAgentsMD(t *testing.T) {
	ad := contextAdapter(`human = ["risk:high"]`, "", "")
	laneDir, _, _, jr, api := contextLane(t, ad, map[string]string{
		".hyperion.toml": ad,
		"AGENTS.md":      "# Rules\n",
	})
	gitIn(t, laneDir, "mv", "AGENTS.md", "NOTES.md")
	gitIn(t, laneDir, "commit", "-q", "-m", "refactor: rename AGENTS.md")
	passHead(t, jr, "acme-widgets", "PVTI_ctx", laneDir)

	pushOK(t, "-C", laneDir)
	if !reflect.DeepEqual(api.labels, [][]string{{"risk:high"}}) {
		t.Fatalf("labels added = %v, want [[risk:high]]", api.labels)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_ctx")
	es = nonVerifyEntries(es)
	if len(es) != 2 || es[1].Kind != lanerec.KindContextGated || !reflect.DeepEqual(es[1].Fields["files"], []any{"AGENTS.md"}) {
		t.Fatalf("journal = %+v", es)
	}
}

func TestPushContextGateWithoutHumanGateLabelStillJournals(t *testing.T) {
	ad := contextAdapter("", `auto = "squash"`, "")
	laneDir, _, _, jr, api := contextLane(t, ad, map[string]string{
		".hyperion.toml": ad,
		"AGENTS.md":      "# Rules\n",
	})
	commitFile(t, laneDir, "AGENTS.md", "# Updated\n", "docs: edit AGENTS.md")
	passHead(t, jr, "acme-widgets", "PVTI_ctx", laneDir)

	pushOK(t, "-C", laneDir)
	if len(api.labels) != 0 {
		t.Fatalf("labels = %v, want none when gates.human is empty", api.labels)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_ctx")
	es = nonVerifyEntries(es)
	if len(es) != 2 || es[1].Kind != lanerec.KindContextGated {
		t.Fatalf("journal = %+v", es)
	}
	if _, hasLabel := es[1].Fields["label"]; hasLabel {
		t.Errorf("unexpected label field: %+v", es[1].Fields)
	}
}

func TestPushContextGateWarnsAndJournalsOnLabelError(t *testing.T) {
	ad := contextAdapter(`human = ["risk:high"]`, "", "")
	laneDir, _, _, jr, api := contextLane(t, ad, map[string]string{
		".hyperion.toml": ad,
		"AGENTS.md":      "# Rules\n",
	})
	api.failLabel = true
	commitFile(t, laneDir, "AGENTS.md", "# Updated\n", "docs: edit AGENTS.md")
	passHead(t, jr, "acme-widgets", "PVTI_ctx", laneDir)

	out, errb := pushOK(t, "-C", laneDir)
	if !strings.Contains(out, "opened #5") || !strings.Contains(errb, "human-gate label") {
		t.Fatalf("out=%q err=%q", out, errb)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_ctx")
	es = nonVerifyEntries(es)
	if len(es) != 2 || es[1].Kind != lanerec.KindContextGated {
		t.Fatalf("journal = %+v", es)
	}
	if _, hasLabel := es[1].Fields["label"]; hasLabel {
		t.Errorf("failed label add should not record label: %+v", es[1].Fields)
	}
	if errMsg, _ := es[1].Fields["label_error"].(string); !strings.Contains(errMsg, "422") {
		t.Errorf("label_error = %q, want 422 error", errMsg)
	}
}

func TestPushContextGateFetchesUnfetchedRemoteMainAdapter(t *testing.T) {
	ad := contextAdapter(`human = ["risk:high"]`, "", "")
	laneDir, _, remote, jr, api := contextLane(t, ad, map[string]string{
		".hyperion.toml": ad,
	})
	commitFile(t, laneDir, "prompts/guide.md", "hi\n", "docs: add prompt")
	passHead(t, jr, "acme-widgets", "PVTI_ctx", laneDir)

	// Advance remote main (not fetched into laneDir) with a new [context] extra and gates.human.
	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, filepath.Dir(other), "clone", "-q", "-b", "main", remote, other)
	newAd := contextAdapter(`human = ["sec:review"]`, `auto = "squash"`, `extra = ["prompts/**"]`)
	commitFile(t, other, ".hyperion.toml", newAd, "chore: add context extra")
	gitIn(t, other, "push", "-q", "origin", "main")

	pushOK(t, "-C", laneDir)
	if !reflect.DeepEqual(api.labels, [][]string{{"sec:review"}}) {
		t.Fatalf("labels added = %v, want [[sec:review]]", api.labels)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_ctx")
	es = nonVerifyEntries(es)
	if len(es) != 2 || es[1].Kind != lanerec.KindContextGated || !reflect.DeepEqual(es[1].Fields["files"], []any{"prompts/guide.md"}) {
		t.Fatalf("journal = %+v", es)
	}
}

func commitInWorktree(t *testing.T, worktree, rel, content, msg string) string {
	t.Helper()
	p := filepath.Join(worktree, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(context.Background(), worktree, "add", rel); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(context.Background(), worktree, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-q", "-m", msg); err != nil {
		t.Fatal(err)
	}
	head, err := lane.Git(context.Background(), worktree, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return head
}

func TestTickContextGateNoAutoWakeOnAgentsMDAndNormalLaneWakes(t *testing.T) {
	t.Run("lane editing AGENTS.md gets no auto-wake on red CI or choke", func(t *testing.T) {
		e := newLaneEnv(t)
		head := commitInWorktree(t, e.info.Worktree, "AGENTS.md", "# Modified\n", "docs: edit AGENTS.md")

		// Turn ends with unpushed commit: still plans push so human can review the PR.
		e.beat(t, hook.Beat{Event: "Stop"})
		if s := tickPast(t, e, "alive", "done\n"); s.Action != foreman.ActPush {
			t.Fatalf("unpushed AGENTS.md edit: got %+v, want push", s)
		}

		// Pushed, red CI: goes straight to Needs you naming AGENTS.md (no automatic wake).
		e.pushed(t, head, 7)
		s := e.tick(t, "alive", "done\n")
		if s.Action != foreman.ActNeedsYou || s.Kind != "ci_failed" || opNames(s) != "hyp:needs-you" {
			t.Fatalf("red CI on AGENTS.md lane: %+v (%s)", s, opNames(s))
		}
		if !strings.Contains(s.Reason, "AGENTS.md") {
			t.Errorf("red CI reason %q must name AGENTS.md", s.Reason)
		}

		// Choked lane whose diff touches AGENTS.md: goes straight to Needs you naming AGENTS.md.
		start := time.Now()
		clock = func() time.Time { return start.Add(30 * time.Minute) }
		t.Cleanup(func() { clock = time.Now })
		e.beat(t, hook.Beat{Time: start.Add(time.Minute), Event: "PostToolUse"})
		p, _ := e.jr.File("acme-widgets", "PVTI_claim0102", ".choke")
		foreman.ObserveScreen(p, foreman.HashScreen("stuck\n"), start.Add(10*time.Minute))
		s = e.tick(t, "alive", "stuck\n")
		if s.Action != foreman.ActNeedsYou || s.Kind != foreman.KindChoked || opNames(s) != "hyp:needs-you close_pane" {
			t.Fatalf("choked AGENTS.md lane: %+v (%s)", s, opNames(s))
		}
		if !strings.Contains(s.Reason, "AGENTS.md") {
			t.Errorf("choked reason %q must name AGENTS.md", s.Reason)
		}
	})

	t.Run("lane editing normal file still wakes on red CI and choke", func(t *testing.T) {
		e := newLaneEnv(t)
		head := commitInWorktree(t, e.info.Worktree, "internal/widget.go", "package internal\n", "feat: add widget")
		e.pushed(t, head, 7)
		e.beat(t, hook.Beat{Event: "Stop"})

		s := e.tick(t, "alive", "done\n")
		if s.Action != foreman.ActWake || s.Kind != "ci_failed" {
			t.Fatalf("red CI on normal lane: %+v, want wake", s)
		}

		start := time.Now()
		clock = func() time.Time { return start.Add(30 * time.Minute) }
		t.Cleanup(func() { clock = time.Now })
		e.beat(t, hook.Beat{Time: start.Add(time.Minute), Event: "PostToolUse"})
		p, _ := e.jr.File("acme-widgets", "PVTI_claim0102", ".choke")
		foreman.ObserveScreen(p, foreman.HashScreen("stuck\n"), start.Add(10*time.Minute))
		s = e.tick(t, "alive", "stuck\n")
		if s.Action != foreman.ActWake || s.Kind != foreman.KindChoked {
			t.Fatalf("choked normal lane: %+v, want wake", s)
		}
	})

	t.Run("lane editing file matching context.extra on default branch gets no auto-wake", func(t *testing.T) {
		e := newLaneEnv(t)
		// Default branch on GitHub adds [context] extra after claim, without local origin/main having it.
		e.gh.defaultAdapter = claimAdapter + "\n[context]\nextra = [\"prompts/**\"]\n"
		head := commitInWorktree(t, e.info.Worktree, "prompts/guide.md", "instructions\n", "docs: add prompt")
		e.pushed(t, head, 7)
		e.beat(t, hook.Beat{Event: "Stop"})

		s := e.tick(t, "alive", "done\n")
		if s.Action != foreman.ActNeedsYou || s.Kind != "ci_failed" || !strings.Contains(s.Reason, "prompts/guide.md") {
			t.Fatalf("red CI on context.extra lane: %+v", s)
		}
	})
}
