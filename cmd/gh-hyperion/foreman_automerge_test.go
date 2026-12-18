package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const autoMergeDefaultAdapter = claimAdapter + "\n[merge]\nauto = \"rebase\"\n"

func makeTestAppKey(t *testing.T) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "app.pem")
	b := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// newAutomergeAppServer starts a fake GitHub API that serves both the App token endpoints
// and GraphQL/contents queries for `hyp automerge` against PR #7 of acme/widgets.
func newAutomergeAppServer(t *testing.T, defaultAdapterText, reject string) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	var armed []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/acme/widgets/installation":
			fmt.Fprint(w, `{"id": 42, "app_slug": "acme-hyperion"}`)
		case r.Method == "POST" && r.URL.Path == "/app/installations/42/access_tokens":
			w.WriteHeader(201)
			fmt.Fprint(w, `{"token": "`+fakeToken+`"}`)
		case r.Method == "DELETE" && r.URL.Path == "/installation/token":
			w.WriteHeader(204)
		case r.Method == "GET" && r.URL.Path == "/repos/acme/widgets":
			fmt.Fprint(w, `{"default_branch": "main"}`)
		case r.Method == "GET" && r.URL.Path == "/repos/acme/widgets/contents/.hyperion.toml":
			if defaultAdapterText == "" {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"message": "Not Found"}`)
				return
			}
			fmt.Fprint(w, defaultAdapterText)
		case r.Method == "POST" && r.URL.Path == "/graphql":
			var body struct {
				Query     string         `json:"query"`
				Variables map[string]any `json:"variables"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			switch {
			case strings.Contains(body.Query, "enablePullRequestAutoMerge"):
				if reject != "" {
					fmt.Fprintf(w, `{"data": null, "errors": [{"message": %q}]}`, reject)
					return
				}
				armed = append(armed, body.Variables)
				fmt.Fprint(w, `{"data": {"enablePullRequestAutoMerge": {"pullRequest": {"autoMergeRequest": {"enabledAt": "2026-12-18T00:00:00Z"}}}}}`)
			case strings.Contains(body.Query, "pullRequest(number"):
				fmt.Fprintf(w, `{"data": {"repository": {"pullRequest": %s}}}`,
					mergePR("OPEN", botPR, "Bot", "acme/widgets", false))
			default:
				t.Errorf("unexpected graphql query: %s", body.Query)
				w.WriteHeader(500)
			}
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &armed
}

func TestTickArmsAutoMergeAndJournals(t *testing.T) {
	e := newLaneEnv(t)
	key := makeTestAppKey(t)
	head := e.commit(t)
	e.pushed(t, head, 7)
	e.beat(t, hook.Beat{Event: "Stop"})
	e.gh.pr = "pr_green.json"
	e.gh.defaultAdapter = autoMergeDefaultAdapter

	// Tick right after push sees merge.auto = "rebase" on the default branch and plans automerge.
	s := e.tick(t, "alive", "done\n")
	if s.Action != foreman.ActAutoMerge || opNames(s) != "hyp:automerge" {
		t.Fatalf("after push with merge.auto: %+v (%s)", s, opNames(s))
	}
	wantArgv := []string{"automerge", "-C", e.root, "--item", "PVTI_claim0102", "7"}
	if strings.Join(s.Ops[0].Argv, " ") != strings.Join(wantArgv, " ") {
		t.Fatalf("automerge argv = %v, want %v", s.Ops[0].Argv, wantArgv)
	}

	// Run the planned op against a fake App server and verify it arms auto-merge and journals it.
	appSrv, armed := newAutomergeAppServer(t, autoMergeDefaultAdapter, "")
	oldAPI := apiBase
	apiBase = appSrv.URL
	t.Setenv("HYPERION_APP_ID", "12345")
	t.Setenv("HYPERION_APP_KEY", key)
	code, out, errb := hyp(s.Ops[0].Argv...)
	apiBase = oldAPI
	t.Setenv("HYPERION_APP_ID", "")
	if code != 0 {
		t.Fatalf("hyp automerge: code=%d out=%q err=%q", code, out, errb)
	}
	if !strings.Contains(out, "auto-merge is on (rebase)") {
		t.Errorf("automerge stdout = %q, want confirmation", out)
	}
	if len(*armed) != 1 || (*armed)[0]["method"] != "REBASE" {
		t.Fatalf("armed = %+v, want 1 REBASE mutation", *armed)
	}

	es, err := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if err != nil {
		t.Fatal(err)
	}
	if countKind(es, lanerec.KindAutoMerge) != 1 {
		t.Fatalf("journal missing automerge entry: %+v", es)
	}
	last := es[len(es)-1]
	if last.Fields["method"] != "rebase" || last.Fields["pr"] != float64(7) {
		t.Errorf("automerge journal entry = %+v", last)
	}

	// Next tick: already armed -> does not arm again, moves straight to In review.
	if s := e.tick(t, "alive", "done\n"); s.Action != foreman.ActReview || opNames(s) != "hyp:in-review" {
		t.Fatalf("green after armed: %+v (%s)", s, opNames(s))
	}
}

func TestTickDoesNotArmWhenUnsetOrContextGated(t *testing.T) {
	e := newLaneEnv(t)
	head := e.commit(t)
	e.pushed(t, head, 7)
	e.beat(t, hook.Beat{Event: "Stop"})
	e.gh.pr = "pr_green.json"
	e.gh.defaultAdapter = claimAdapter // no [merge] auto on default branch

	// Even if the lane's worktree .hyperion.toml sets merge.auto, the default branch governs (ADR 0008).
	if err := os.WriteFile(filepath.Join(e.info.Worktree, ".hyperion.toml"), []byte(autoMergeDefaultAdapter), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := e.tick(t, "alive", "done\n"); s.Action != foreman.ActReview || opNames(s) != "hyp:in-review" {
		t.Fatalf("unset merge.auto must not arm: %+v", s)
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if countKind(es, lanerec.KindAutoMerge) != 0 || countKind(es, lanerec.KindAutoMergeFailed) != 0 {
		t.Fatalf("unset merge.auto must journal nothing: %+v", es)
	}

	// With merge.auto set on the default branch, a lane whose diff touches an agent-context file
	// must never arm auto-merge (ADR 0017 ruling 2).
	e.gh.defaultAdapter = autoMergeDefaultAdapter
	if err := os.WriteFile(filepath.Join(e.info.Worktree, "AGENTS.md"), []byte("# changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(context.Background(), e.info.Worktree, "add", "AGENTS.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(context.Background(), e.info.Worktree, "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-q", "-m", "docs: touch context"); err != nil {
		t.Fatal(err)
	}
	ctxHead, _ := lane.Git(context.Background(), e.info.Worktree, "rev-parse", "HEAD")
	e.pushed(t, ctxHead, 7)
	if s := e.tick(t, "alive", "done\n"); s.Action == foreman.ActAutoMerge {
		t.Fatalf("context-gated diff must not arm auto-merge: %+v", s)
	}
}

func TestTickAutoMergeFailureReportedInBriefWithoutFailingLane(t *testing.T) {
	e := newLaneEnv(t)
	key := makeTestAppKey(t)
	t0 := time.Now().UTC().Add(time.Minute) // strictly after the claim timestamp
	cur := t0
	clock = func() time.Time { return cur }
	e.jr.Now = func() time.Time { return cur }
	t.Cleanup(func() { clock = time.Now })

	head := e.commit(t)
	cur = t0.Add(time.Minute)
	e.pushed(t, head, 7)
	e.beat(t, hook.Beat{Time: cur, Event: "Stop"})
	e.gh.pr = "pr_green.json"
	e.gh.defaultAdapter = autoMergeDefaultAdapter

	// Take an initial operator brief BEFORE the failure so the next brief also reports it
	// under "Since last brief".
	oldFind := findForeman
	findForeman = func(string, string, time.Time) nextForeman { return nextForeman{Running: true, PID: 123} }
	t.Cleanup(func() { findForeman = oldFind })

	nextSrv := httptest.NewServer(&nextFakeGitHub{
		t:         t,
		wantToken: boardtest.Token,
		prs: []nextFakePR{{
			Number: 7,
			Title:  "feat(export): Add widget export",
			Branch: e.info.Branch,
			Head:   head,
			Checks: []map[string]any{greenCheck("build")},
		}},
	})
	t.Cleanup(nextSrv.Close)

	origAPI := apiBase
	apiBase = nextSrv.URL
	if code, _, errb := hyp("brief", "--me", "-C", e.root, "--json"); code != 0 {
		t.Fatalf("first brief: code=%d err=%q", code, errb)
	}
	apiBase = origAPI

	// Tick plans automerge; running hyp automerge fails because GitHub rejects it.
	cur = t0.Add(2 * time.Minute)
	s := e.tick(t, "alive", "done\n")
	if s.Action != foreman.ActAutoMerge {
		t.Fatalf("expected ActAutoMerge, got %+v", s)
	}
	rejectMsg := "Pull request Auto merge is not allowed for this repository"
	appSrv, _ := newAutomergeAppServer(t, autoMergeDefaultAdapter, rejectMsg)
	apiBase = appSrv.URL
	t.Setenv("HYPERION_APP_ID", "12345")
	t.Setenv("HYPERION_APP_KEY", key)
	code, _, errb := hyp(s.Ops[0].Argv...)
	apiBase = origAPI
	t.Setenv("HYPERION_APP_ID", "")
	if code != 1 || !strings.Contains(errb, rejectMsg) {
		t.Fatalf("expected automerge failure, got code=%d err=%q", code, errb)
	}

	es, err := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if err != nil {
		t.Fatal(err)
	}
	if countKind(es, lanerec.KindAutoMergeFailed) != 1 {
		t.Fatalf("journal missing automerge_failed: %+v", es)
	}

	// Next tick must NOT retry arming and must NOT fail the lane: green CI goes straight to In review.
	cur = t0.Add(3 * time.Minute)
	e.gh.pr = "pr_green.json"
	s = e.tick(t, "alive", "done\n")
	if s.Action != foreman.ActReview || opNames(s) != "hyp:in-review" {
		t.Fatalf("after automerge failure, green CI should proceed to review without failing lane: %+v (%s)", s, opNames(s))
	}

	// The lane brief (.hyperion/brief.md) must NOT treat automerge_failed as a lane "Last failure".
	code, laneBrief, errb := hyp("brief", "-C", e.root, "--stdout", "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("hyp brief --stdout: code=%d err=%q", code, errb)
	}
	if strings.Contains(laneBrief, "## Last failure") {
		t.Errorf("lane brief must not hand automerge_failed to the lane as Last failure:\n%s", laneBrief)
	}

	// Operator brief (`hyp brief --me`) reports the failure both under In flight and Since last brief.
	apiBase = nextSrv.URL
	t.Setenv(board.TokenEnv, boardtest.Token)
	code, textBrief, errb := hyp("brief", "--me", "-C", e.root, "--peek")
	if code != 0 {
		t.Fatalf("brief --me text: code=%d err=%q", code, errb)
	}
	if !strings.Contains(textBrief, "automerge failed: ") || !strings.Contains(textBrief, rejectMsg) {
		t.Errorf("brief --me text missing automerge failure:\n%s", textBrief)
	}
	code, jsonBrief, errb := hyp("brief", "--me", "-C", e.root, "--json")
	apiBase = origAPI
	if code != 0 {
		t.Fatalf("brief --me json: code=%d err=%q", code, errb)
	}
	var b operatorBrief
	if err := json.Unmarshal([]byte(jsonBrief), &b); err != nil {
		t.Fatalf("unmarshal brief: %v\n%s", err, jsonBrief)
	}
	foundLane := false
	for _, l := range b.Lanes {
		if l.Item == "PVTI_claim0102" && strings.Contains(l.AutoMergeError, rejectMsg) {
			foundLane = true
		}
	}
	if !foundLane {
		t.Errorf("brief lanes missing automerge_error for PVTI_claim0102: %+v", b.Lanes)
	}
	foundEvent := false
	for _, ev := range b.Since.Events {
		if ev.Kind == "failed" && ev.PR == 7 && strings.Contains(ev.Detail, "automerge:") && strings.Contains(ev.Detail, rejectMsg) {
			foundEvent = true
		}
	}
	if !foundEvent {
		t.Errorf("brief Since.Events missing automerge failure event: %+v", b.Since.Events)
	}
}
