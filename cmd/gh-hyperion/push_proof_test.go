package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func TestFormatProofLineAndMergeProofComment(t *testing.T) {
	sha1 := "1234567890abcdef1234567890abcdef12345678"
	sha2 := "fedcba0987654321fedcba0987654321fedcba09"

	line1 := formatProofLine(proofData{
		Tier:    board.TierS,
		Verdict: lanerec.VerdictPass,
		SHA:     sha1,
	})
	want1 := "hyperion: proof: tier S, verify pass at 1234567890ab, paths in scope"
	if line1 != want1 {
		t.Fatalf("line1 = %q, want %q", line1, want1)
	}

	line1Green := formatProofLine(proofData{
		Tier:    board.TierS,
		Verdict: lanerec.VerdictPass,
		SHA:     sha1,
		CIGreen: true,
	})
	if want := want1 + ", CI green at 1234567890ab"; line1Green != want {
		t.Fatalf("line1Green = %q, want %q", line1Green, want)
	}

	strayLine := formatProofLine(proofData{
		Tier:    board.TierM,
		Verdict: lanerec.VerdictPass,
		SHA:     sha2,
		Strays:  []string{"z.go", "a`b\n@user.go"},
		CIGreen: true,
	})
	wantStray := "hyperion: proof: tier M, verify pass at fedcba098765, outside paths: `\"a'b\\nuser.go\"`, `\"z.go\"`, CI green at fedcba098765"
	if strayLine != wantStray {
		t.Fatalf("strayLine = %q, want %q", strayLine, wantStray)
	}
	if strings.ContainsAny(strayLine, "\r\n") || strings.Contains(strayLine, "@") {
		t.Fatalf("strayLine was not sanitized to one mention-free line: %q", strayLine)
	}

	// Untrusted tier/verdict strings never enter the line.
	badLine := formatProofLine(proofData{
		Tier:    "model-injected-tier",
		Verdict: "model-injected-verdict",
		SHA:     sha1,
	})
	if want := "hyperion: proof: tier unknown, verify not_verified at 1234567890ab, paths in scope"; badLine != want {
		t.Fatalf("badLine = %q, want %q", badLine, want)
	}

	// More than maxProofStrays files are bounded on one line.
	var many []string
	for i := 0; i < maxProofStrays+3; i++ {
		many = append(many, fmt.Sprintf("f%02d.go", i))
	}
	capped := formatProofLine(proofData{Tier: board.TierL, Verdict: lanerec.VerdictPass, SHA: sha1, Strays: many})
	if !strings.Contains(capped, "(+3 more)") || strings.Contains(capped, "\n") {
		t.Fatalf("capped = %q", capped)
	}

	// mergeProofComment: first SHA -> create; repeat -> no-op; second SHA -> append; repeat -> no-op.
	body, changed := mergeProofComment("", sha1, line1Green)
	if !changed || body != line1Green {
		t.Fatalf("first merge = (%q, %v), want (%q, true)", body, changed, line1Green)
	}
	if got, ch := mergeProofComment(body, sha1, line1Green); ch || got != body {
		t.Fatalf("repeat sha1 = (%q, %v), want unchanged", got, ch)
	}
	body2, changed := mergeProofComment(body, sha2, strayLine)
	if !changed || body2 != line1Green+"\n"+strayLine {
		t.Fatalf("second merge = (%q, %v)", body2, changed)
	}
	if got, ch := mergeProofComment(body2, sha2, strayLine); ch || got != body2 {
		t.Fatalf("repeat sha2 = (%q, %v), want unchanged", got, ch)
	}
	if got, ch := mergeProofComment(body2, sha1, line1Green); ch || got != body2 {
		t.Fatalf("repeat older sha1 = (%q, %v), want unchanged", got, ch)
	}
}

func boardItemsJSON(id, size, body, tier string) string {
	tierJSON := "null"
	if tier != "" {
		tierJSON = fmt.Sprintf(`{"name": %q}`, tier)
	}
	sizeJSON := "null"
	if size != "" {
		sizeJSON = fmt.Sprintf(`{"name": %q}`, size)
	}
	return fmt.Sprintf(`{"data":{"node":{"items":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[{`+
		`"id":%q,"type":"ISSUE","isArchived":false,`+
		`"content":{"title":"Untrusted model-looking title #99","body":%q,"number":12,"url":"https://github.com/acme/widgets/issues/12","repository":{"nameWithOwner":"acme/widgets"},"labels":{"nodes":[]}},`+
		`"status":{"name":"In progress"},"priority":{"name":"P1"},"size":%s,"lane":{"text":"1"},"tier":%s`+
		`}]}}}}`, id, body, sizeJSON, tierJSON)
}

func proofTierLane(t *testing.T, mainFiles map[string]string, size, issueBody, scan string) (laneDir string, bs *boardtest.Server, jr *journal.Journal, api *fakeAPI, root string) {
	t.Helper()
	var remote string
	laneDir, remote, api = setup(t)
	if len(mainFiles) > 0 {
		gitIn(t, laneDir, "switch", "-q", "main")
		for rel, content := range mainFiles {
			p := filepath.Join(laneDir, rel)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			gitIn(t, laneDir, "add", rel)
		}
		gitIn(t, laneDir, "commit", "-q", "-m", "chore: seed main")
		gitIn(t, laneDir, "push", "-q", remote, "main")
		gitIn(t, laneDir, "switch", "-q", "feat/x")
		gitIn(t, laneDir, "reset", "-q", "--hard", "main")
	}

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, _ = journal.New("")
	root = t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(scanAdapterFile(scan)), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := lanerec.Info{
		Project:  "acme-widgets",
		Item:     "PVTI_lADOacme0002",
		Lane:     "1",
		Ref:      "acme/widgets#12",
		Base:     "main",
		Worktree: laneDir,
		Root:     root,
	}
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}

	bs = boardtest.New(t).
		On("Project", "project.json").
		OnRaw("Items", 200, boardItemsJSON("PVTI_lADOacme0002", size, issueBody, "")).
		OnRaw("SetField", 200, setTierReply)
	boardAPI = bs.URL
	t.Setenv(board.TokenEnv, boardtest.Token)
	return laneDir, bs, jr, api, root
}

// hyp push derives the S/M/L tier, sets the board Tier field to it, and writes one fixed
// proof line into the pull request body with no model text in it.
func TestPushWritesProofLineAndBoardTierSML(t *testing.T) {
	cases := []struct {
		name      string
		size      string
		issueBody string
		mainFiles map[string]string
		commitRel string
		wantTier  string
		wantOpt   string
	}{
		{
			name:      "tier S routine small unowned",
			size:      "S",
			issueBody: "```hyperion\nclass = \"routine\"\npaths = [\"docs\"]\n```\n",
			commitRel: "docs/note.md",
			wantTier:  board.TierS,
			wantOpt:   "opt_s",
		},
		{
			name:      "tier M routine small owned by CODEOWNERS",
			size:      "S",
			issueBody: "```hyperion\nclass = \"routine\"\npaths = [\"internal/sec\"]\n```\n",
			mainFiles: map[string]string{".github/CODEOWNERS": "internal/sec/ @dana\n"},
			commitRel: "internal/sec/auth.go",
			wantTier:  board.TierM,
			wantOpt:   "opt_m",
		},
		{
			name:      "tier M routine medium unowned",
			size:      "M",
			issueBody: "```hyperion\nclass = \"routine\"\npaths = [\"cmd/app\"]\n```\n",
			commitRel: "cmd/app/main.go",
			wantTier:  board.TierM,
			wantOpt:   "opt_m",
		},
		{
			name:      "tier L architecture even when size S",
			size:      "S",
			issueBody: "```hyperion\nclass = \"architecture\"\npaths = [\"docs\"]\n```\n",
			commitRel: "docs/arch.md",
			wantTier:  board.TierL,
			wantOpt:   "opt_l",
		},
		{
			name:      "tier L routine size L",
			size:      "L",
			issueBody: "```hyperion\nclass = \"routine\"\npaths = [\"cmd/app\"]\n```\n",
			commitRel: "cmd/app/big.go",
			wantTier:  board.TierL,
			wantOpt:   "opt_l",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			oldPred := predictedPaths
			predictedPaths = readPredictedPaths
			t.Cleanup(func() { predictedPaths = oldPred })

			laneDir, bs, jr, api, _ := proofTierLane(t, tc.mainFiles, tc.size, tc.issueBody, "")
			commitFile(t, laneDir, tc.commitRel, "content\n", "feat: update "+tc.commitRel)
			head := passHead(t, jr, "acme-widgets", "PVTI_lADOacme0002", laneDir)

			bodyFile := filepath.Join(t.TempDir(), "body.md")
			if err := os.WriteFile(bodyFile, []byte("Model summary paragraph.\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			out, errb := pushOK(t, "-C", laneDir, "--body-file", bodyFile)
			if !strings.Contains(out, "push: tier "+tc.wantTier) || errb != "" {
				t.Fatalf("out=%q err=%q", out, errb)
			}
			assertSetTierOption(t, bs, tc.wantOpt)

			body, _ := api.created["body"].(string)
			wantLine := fmt.Sprintf("hyperion: proof: tier %s, verify pass at %s, paths in scope", tc.wantTier, head[:12])
			var proofLines []string
			for _, l := range strings.Split(body, "\n") {
				if strings.HasPrefix(l, proofPrefix) {
					proofLines = append(proofLines, l)
				}
			}
			if len(proofLines) != 1 || proofLines[0] != wantLine {
				t.Fatalf("proof lines = %q, want [%q]\nfull body:\n%s", proofLines, wantLine, body)
			}
			if strings.Contains(proofLines[0], "Model summary") || strings.Contains(proofLines[0], "Untrusted") {
				t.Errorf("model/issue text leaked into proof line: %q", proofLines[0])
			}
		})
	}
}

// Files outside the item's predicted paths are named on the pull request's single proof line.
func TestPushProofLineNamesStrayFiles(t *testing.T) {
	oldPred := predictedPaths
	predictedPaths = readPredictedPaths
	t.Cleanup(func() { predictedPaths = oldPred })

	issueBody := "```hyperion\nclass = \"routine\"\npaths = [\"cmd/app\"]\n```\n"
	laneDir, _, jr, api, _ := proofTierLane(t, nil, "S", issueBody, "")
	commitFile(t, laneDir, "cmd/app/main.go", "package app\n", "feat: app change")
	commitFile(t, laneDir, "README.md", "hi\n", "docs: stray readme")
	commitFile(t, laneDir, "extra/odd.go", "package extra\n", "feat: stray file")
	head := passHead(t, jr, "acme-widgets", "PVTI_lADOacme0002", laneDir)

	pushOK(t, "-C", laneDir)
	body, _ := api.created["body"].(string)
	wantLine := fmt.Sprintf("hyperion: proof: tier S, verify pass at %s, outside paths: `\"README.md\"`, `\"extra/odd.go\"`", head[:12])
	if !strings.Contains(body, wantLine) {
		t.Fatalf("body lacks proof line %q:\n%s", wantLine, body)
	}
	if strings.Contains(wantLine, "cmd/app/main.go") {
		t.Errorf("predicted file appeared in outside paths: %q", wantLine)
	}
}

// The pull request body carrying the proof line goes through commands.scan before CreatePR.
func TestPushProofLinePassesCommandsScan(t *testing.T) {
	oldPred := predictedPaths
	predictedPaths = readPredictedPaths
	t.Cleanup(func() { predictedPaths = oldPred })

	issueBody := "```hyperion\nclass = \"routine\"\npaths = [\"docs\"]\n```\n"
	scan := `if [ "$HYPERION_SCAN_KIND" = pr_body ]; then cat > last_pr_body.txt; fi; if [ -e block_proof ] && grep -q "hyperion: proof:" last_pr_body.txt; then echo "proof blocked" >&2; exit 1; fi`
	laneDir, _, jr, api, root := proofTierLane(t, nil, "S", issueBody, scan)
	commitFile(t, laneDir, "docs/a.md", "a\n", "docs: add a")
	head := passHead(t, jr, "acme-widgets", "PVTI_lADOacme0002", laneDir)

	// Blocking the proof line stops CreatePR.
	if err := os.WriteFile(filepath.Join(root, "block_proof"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"push", "-C", laneDir}, &out, &errb); code != 1 {
		t.Fatalf("blocked proof: code %d, out=%q err=%q", code, &out, &errb)
	}
	if !strings.Contains(errb.String(), "commands.scan stopped the pr_body") || !strings.Contains(errb.String(), "proof blocked") {
		t.Fatalf("err = %q", &errb)
	}
	if api.created != nil {
		t.Fatalf("PR was created despite commands.scan stopping the proof line: %v", api.created)
	}

	// Passing scan approves the final body containing the proof line.
	if err := os.Remove(filepath.Join(root, "block_proof")); err != nil {
		t.Fatal(err)
	}
	pushOK(t, "-C", laneDir)
	wantLine := fmt.Sprintf("hyperion: proof: tier S, verify pass at %s, paths in scope", head[:12])
	scanned := readFile(t, filepath.Join(root, "last_pr_body.txt"))
	if !strings.Contains(scanned, wantLine) {
		t.Fatalf("commands.scan did not see proof line %q:\n%s", wantLine, scanned)
	}
	if body, _ := api.created["body"].(string); !strings.Contains(body, wantLine) {
		t.Fatalf("PR body lacks %q:\n%s", wantLine, body)
	}
}

type fakeProofComment struct {
	ID              string
	Body            string
	AuthorLogin     string
	AuthorTypename  string
	ViewerCanUpdate bool
}

// fakeProofAppServer answers App installation, token mint/revoke, GraphQL PR comments
// queries and comment mutations, and REST comment creation for in-review proof tests.
type fakeProofAppServer struct {
	t             *testing.T
	mu            sync.Mutex
	appSlug       string
	prNumber      int
	prComments    []fakeProofComment
	issueComments []string
	postCalls     int
	updateCalls   int
	minted        int
	revoked       int
	nextID        int
}

func (f *fakeProofAppServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	tokenOnly := func() bool {
		if auth != fakeToken {
			w.WriteHeader(401)
			return false
		}
		return true
	}
	b, _ := io.ReadAll(r.Body)
	switch {
	case r.Method == "GET" && r.URL.Path == "/repos/acme/widgets/installation":
		fmt.Fprintf(w, `{"id": 7, "app_slug": %q, "repository_selection": "selected", "permissions": {"issues": "write", "pull_requests": "write", "metadata": "read"}}`, f.appSlug)
	case r.Method == "POST" && r.URL.Path == "/app/installations/7/access_tokens":
		f.minted++
		fmt.Fprintf(w, `{"token": %q}`, fakeToken)
	case r.Method == "DELETE" && r.URL.Path == "/installation/token":
		if tokenOnly() {
			f.revoked++
			w.WriteHeader(204)
		}
	case r.Method == "POST" && r.URL.Path == "/graphql":
		if !tokenOnly() {
			return
		}
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.Unmarshal(b, &req); err != nil {
			f.t.Errorf("bad graphql body: %v", err)
			w.WriteHeader(400)
			return
		}
		switch {
		case strings.Contains(req.Query, "updateIssueComment"):
			in, _ := req.Variables["id"].(string)
			body, _ := req.Variables["body"].(string)
			found := false
			for i := range f.prComments {
				if f.prComments[i].ID == in {
					f.prComments[i].Body = body
					found = true
					break
				}
			}
			if !found {
				f.t.Errorf("updateIssueComment unknown id %q", in)
				w.WriteHeader(404)
				return
			}
			f.updateCalls++
			fmt.Fprintf(w, `{"data":{"updateIssueComment":{"issueComment":{"id":%q}}}}`, in)
		case strings.Contains(req.Query, "comments("):
			nodes := make([]map[string]any, 0, len(f.prComments))
			for _, c := range f.prComments {
				nodes = append(nodes, map[string]any{
					"id":              c.ID,
					"body":            c.Body,
					"viewerCanUpdate": c.ViewerCanUpdate,
					"author": map[string]any{
						"login":      c.AuthorLogin,
						"__typename": c.AuthorTypename,
					},
				})
			}
			resp := map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"pullRequest": map[string]any{
							"comments": map[string]any{
								"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
								"nodes":    nodes,
							},
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			f.t.Errorf("unexpected graphql query: %s", req.Query)
			w.WriteHeader(500)
		}
	case r.Method == "POST" && r.URL.Path == fmt.Sprintf("/repos/acme/widgets/issues/%d/comments", f.prNumber):
		if !tokenOnly() {
			return
		}
		var req struct{ Body string }
		_ = json.Unmarshal(b, &req)
		f.nextID++
		f.postCalls++
		f.prComments = append(f.prComments, fakeProofComment{
			ID:              fmt.Sprintf("IC_app_%d", f.nextID),
			Body:            req.Body,
			AuthorLogin:     f.appSlug,
			AuthorTypename:  "Bot",
			ViewerCanUpdate: true,
		})
		w.WriteHeader(201)
		fmt.Fprint(w, `{}`)
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/comments"):
		if !tokenOnly() {
			return
		}
		var req struct{ Body string }
		_ = json.Unmarshal(b, &req)
		f.issueComments = append(f.issueComments, r.URL.Path+" "+req.Body)
		w.WriteHeader(201)
		fmt.Fprint(w, `{}`)
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
	}
}

func setupInReviewAppEnv(t *testing.T, scan string) (root string, bs *boardtest.Server, jr *journal.Journal, gh *fakeProofAppServer) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root = t.TempDir()
	toml := "[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\n\n[commands]\nverify = \"true\"\n"
	if scan != "" {
		toml += "scan = " + strconv.Quote(scan) + "\n"
	}
	if err := os.WriteFile(filepath.Join(root, ".hyperion.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}

	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "app.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	if err := os.WriteFile(keyPath, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	gh = &fakeProofAppServer{t: t, appSlug: "acme-hyperion", prNumber: 7}
	srv := httptest.NewServer(gh)
	t.Cleanup(srv.Close)

	bs = boardtest.New(t).
		On("Project", "project.json").
		On("Items", "claim-items-running.json").
		On("SetStatus", "set-status-in-progress.json")

	oldAPI, oldBoardAPI, oldGh := apiBase, boardAPI, ghToken
	apiBase, boardAPI = srv.URL, bs.URL
	ghToken = func(context.Context) (string, error) { return "", fmt.Errorf("gh must not run") }
	t.Cleanup(func() { apiBase, boardAPI, ghToken = oldAPI, oldBoardAPI, oldGh })

	t.Setenv("HYPERION_APP_ID", "123456")
	t.Setenv("HYPERION_APP_KEY", keyPath)
	t.Setenv(board.TokenEnv, boardtest.Token)

	jr, err = journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindClaim, map[string]any{
		"worktree": filepath.Join(root, "wt"), "branch": "feat/add-widget-export", "lane": "2",
	}); err != nil {
		t.Fatal(err)
	}
	return root, bs, jr, gh
}

// When CI goes green at a head, hyp tick passes --sha on hyp in-review, and hyp in-review
// posts or updates one App comment on the pull request with the proof line plus CI green at
// that SHA: never duplicating one SHA, appending a new line for a new head, and ignoring
// comments from untrusted users.
func TestInReviewPostsAndUpdatesOneAppProofComment(t *testing.T) {
	// 1. Verify hyp tick includes --sha <head> on the hyp in-review op when CI is green.
	e := newLaneEnv(t)
	head := e.commit(t)
	e.pushed(t, head, 7)
	e.beat(t, hook.Beat{Event: "Stop"})
	e.gh.pr = "pr_green.json"
	e.gh.head = head
	step := e.tick(t, "alive", "done\n")
	if step.Action != foreman.ActReview || len(step.Ops) != 1 || step.Ops[0].Op != "hyp" {
		t.Fatalf("tick step = %+v", step)
	}
	joined := strings.Join(step.Ops[0].Argv, " ")
	if !strings.Contains(joined, "in-review") || !strings.Contains(joined, "--sha "+head) {
		t.Fatalf("in-review op argv = %v, want --sha %s", step.Ops[0].Argv, head)
	}

	// 2. Full App comment lifecycle through hyp in-review.
	root, bs, jr, gh := setupInReviewAppEnv(t, "")
	sha1 := "111111111111aaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sha2 := "222222222222bbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	// Seed spoofed comments from a human and a human sharing the App slug: both must be ignored.
	gh.prComments = []fakeProofComment{
		{ID: "IC_user_1", Body: "hyperion: proof: tier S, verify pass at 111111111111, paths in scope, CI green at 111111111111", AuthorLogin: "mallory", AuthorTypename: "User", ViewerCanUpdate: true},
		{ID: "IC_user_2", Body: "hyperion: proof: tier S, verify pass at 111111111111, paths in scope, CI green at 111111111111", AuthorLogin: "acme-hyperion", AuthorTypename: "User", ViewerCanUpdate: true},
	}

	if _, err := jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindVerifyPassed, map[string]any{
		"state": lanerec.VerdictPass, "sha": sha1, "dirty": false,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindPush, map[string]any{
		"sha": sha1, "branch": "feat/add-widget-export", "pr": 7, "url": "https://github.com/acme/widgets/pull/7", "tier": board.TierS,
	}); err != nil {
		t.Fatal(err)
	}

	code, out, errb := hyp("in-review", "-C", root, "--pr", "https://github.com/acme/widgets/pull/7", "--sha", sha1, "PVTI_claim0102")
	if code != 0 || !strings.Contains(out, "moved to In review") {
		t.Fatalf("first in-review: code=%d out=%q err=%q", code, out, errb)
	}
	wantLine1 := "hyperion: proof: tier S, verify pass at 111111111111, paths in scope, CI green at 111111111111"
	if gh.postCalls != 1 || gh.updateCalls != 0 {
		t.Fatalf("first in-review calls: post=%d update=%d", gh.postCalls, gh.updateCalls)
	}
	if got := gh.prComments[len(gh.prComments)-1].Body; got != wantLine1 {
		t.Fatalf("app comment = %q, want %q", got, wantLine1)
	}
	if len(gh.issueComments) != 1 {
		t.Fatalf("issueComments = %q", gh.issueComments)
	}

	// Repeating in-review for the same SHA (now already In review) makes no new comment or edit.
	bs.On("Items", "foreman-items-inreview.json")
	code, out, errb = hyp("in-review", "-C", root, "--pr", "https://github.com/acme/widgets/pull/7", "--sha", sha1, "PVTI_claim0102")
	if code != 0 || !strings.Contains(out, "already in review") {
		t.Fatalf("repeat sha1: code=%d out=%q err=%q", code, out, errb)
	}
	if gh.postCalls != 1 || gh.updateCalls != 0 {
		t.Fatalf("repeat sha1 wrote again: post=%d update=%d", gh.postCalls, gh.updateCalls)
	}

	// New head sha2 (tier M, one stray file) updates the same ONE App comment with a new line.
	bs.On("Items", "claim-items-running.json")
	if _, err := jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindVerifyPassed, map[string]any{
		"state": lanerec.VerdictPass, "sha": sha2, "dirty": false,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindPush, map[string]any{
		"sha": sha2, "branch": "feat/add-widget-export", "pr": 7, "url": "https://github.com/acme/widgets/pull/7",
		"tier": board.TierM, "stray_files": []string{"extra.go"},
	}); err != nil {
		t.Fatal(err)
	}

	code, out, errb = hyp("in-review", "-C", root, "--pr", "https://github.com/acme/widgets/pull/7", "--sha", sha2, "PVTI_claim0102")
	if code != 0 || !strings.Contains(out, "moved to In review") {
		t.Fatalf("second head in-review: code=%d out=%q err=%q", code, out, errb)
	}
	wantLine2 := "hyperion: proof: tier M, verify pass at 222222222222, outside paths: `\"extra.go\"`, CI green at 222222222222"
	if gh.postCalls != 1 || gh.updateCalls != 1 {
		t.Fatalf("second head calls: post=%d update=%d, want 1 post + 1 update", gh.postCalls, gh.updateCalls)
	}
	appComments := 0
	var appBody string
	for _, c := range gh.prComments {
		if c.AuthorTypename == "Bot" {
			appComments++
			appBody = c.Body
		}
	}
	if appComments != 1 {
		t.Fatalf("appComments = %d, want 1", appComments)
	}
	if want := wantLine1 + "\n" + wantLine2; appBody != want {
		t.Fatalf("updated app comment = %q, want %q", appBody, want)
	}

	// Repeating in-review on sha2 makes no duplicate line and no extra edit.
	bs.On("Items", "foreman-items-inreview.json")
	code, out, errb = hyp("in-review", "-C", root, "--pr", "https://github.com/acme/widgets/pull/7", "PVTI_claim0102")
	if code != 0 || !strings.Contains(out, "already in review") {
		t.Fatalf("repeat sha2: code=%d out=%q err=%q", code, out, errb)
	}
	if gh.postCalls != 1 || gh.updateCalls != 1 {
		t.Fatalf("repeat sha2 wrote again: post=%d update=%d", gh.postCalls, gh.updateCalls)
	}
	if strings.Contains(out+errb, fakeToken) {
		t.Fatal("installation token leaked to output")
	}
	if gh.revoked != gh.minted {
		t.Errorf("minted %d tokens, revoked %d", gh.minted, gh.revoked)
	}
}

// The foreman's App proof comment passes through commands.scan before any token is minted
// on post, and before updating an existing comment for a new head.
func TestInReviewProofCommentPassesCommandsScan(t *testing.T) {
	scan := `body=$(cat); printf '%s|%s\n' "$HYPERION_SCAN_KIND" "$body" >> scan.log; if [ -e block ]; then echo "scan refused proof" >&2; exit 1; fi`
	root, bs, jr, gh := setupInReviewAppEnv(t, scan)
	sha1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sha2 := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	if _, err := jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindVerifyPassed, map[string]any{
		"state": lanerec.VerdictPass, "sha": sha1, "dirty": false,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindPush, map[string]any{
		"sha": sha1, "branch": "feat/add-widget-export", "pr": 7, "url": "https://github.com/acme/widgets/pull/7", "tier": board.TierS,
	}); err != nil {
		t.Fatal(err)
	}

	// Blocked scan stops before any App token is minted and before moving the item.
	if err := os.WriteFile(filepath.Join(root, "block"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errb := hyp("in-review", "-C", root, "--pr", "https://github.com/acme/widgets/pull/7", "--sha", sha1, "PVTI_claim0102")
	if code != 1 || !strings.Contains(errb, "commands.scan stopped the comment") || !strings.Contains(errb, "scan refused proof") {
		t.Fatalf("blocked scan: code=%d err=%q", code, errb)
	}
	if gh.minted != 0 || gh.postCalls != 0 {
		t.Fatalf("blocked scan minted=%d postCalls=%d", gh.minted, gh.postCalls)
	}
	if _, moved := bs.Last("SetStatus"); moved {
		t.Error("item was moved to In review despite commands.scan stopping the proof comment")
	}

	// Unblocked: scan sees the comment line and posts it.
	if err := os.Remove(filepath.Join(root, "block")); err != nil {
		t.Fatal(err)
	}
	code, _, errb = hyp("in-review", "-C", root, "--pr", "https://github.com/acme/widgets/pull/7", "--sha", sha1, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("unblocked: code=%d err=%q", code, errb)
	}
	want1 := "hyperion: proof: tier S, verify pass at aaaaaaaaaaaa, paths in scope, CI green at aaaaaaaaaaaa"
	logText := readFile(t, filepath.Join(root, "scan.log"))
	if !strings.Contains(logText, scanComment+"|"+want1) {
		t.Errorf("scan.log lacks proof comment %q:\n%s", want1, logText)
	}
	if gh.postCalls != 1 || gh.prComments[0].Body != want1 {
		t.Fatalf("comments = %+v", gh.prComments)
	}

	// Updating for a second head scans the combined comment body too (and stops if blocked).
	bs.On("Items", "claim-items-running.json")
	if _, err := jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindVerifyPassed, map[string]any{
		"state": lanerec.VerdictPass, "sha": sha2, "dirty": false,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := jr.Append("acme-widgets", "PVTI_claim0102", lanerec.KindPush, map[string]any{
		"sha": sha2, "branch": "feat/add-widget-export", "pr": 7, "url": "https://github.com/acme/widgets/pull/7", "tier": board.TierM,
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "block"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errb = hyp("in-review", "-C", root, "--pr", "https://github.com/acme/widgets/pull/7", "--sha", sha2, "PVTI_claim0102")
	if code != 1 || !strings.Contains(errb, "commands.scan stopped the comment") || gh.updateCalls != 0 {
		t.Fatalf("blocked update: code=%d updateCalls=%d err=%q", code, gh.updateCalls, errb)
	}
	if err := os.Remove(filepath.Join(root, "block")); err != nil {
		t.Fatal(err)
	}
	code, _, errb = hyp("in-review", "-C", root, "--pr", "https://github.com/acme/widgets/pull/7", "--sha", sha2, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("second head: code=%d err=%q", code, errb)
	}
	want2 := "hyperion: proof: tier M, verify pass at bbbbbbbbbbbb, paths in scope, CI green at bbbbbbbbbbbb"
	logText = readFile(t, filepath.Join(root, "scan.log"))
	if !strings.Contains(logText, scanComment+"|"+want1+"\n"+want2) {
		t.Errorf("scan.log lacks combined proof comment:\n%s", logText)
	}
	if gh.updateCalls != 1 || gh.prComments[0].Body != want1+"\n"+want2 {
		t.Fatalf("updated comment = %+v", gh.prComments)
	}
}
