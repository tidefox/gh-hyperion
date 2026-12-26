package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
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

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func loadAgentCtxFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "agentctx", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testGitBlobSHA(data []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// fakeContextAPI is a configurable fake GitHub REST API for agent-context trust checks.
type fakeContextAPI struct {
	mu sync.Mutex

	owner         string
	repo          string
	repoFixture   string // filename under testdata/agentctx, or raw JSON if starts with '{'
	defaultBranch string
	headSHA       string

	// files holds path -> raw content on the default branch at headSHA.
	files map[string][]byte

	// commitsByPath maps path -> JSON response for GET /commits?path=... (default fallback: defaultCommitResp).
	commitsByPath     map[string][]byte
	defaultCommitResp []byte

	// pullsByCommit maps commitSHA -> JSON response for GET /commits/{sha}/pulls.
	pullsByCommit map[string][]byte

	// reviewsByPR maps prNumber -> JSON response for GET /pulls/{n}/reviews.
	reviewsByPR map[int][]byte

	// codeownersByRef maps ref -> map[path]content (e.g. ".github/CODEOWNERS": bytes).
	codeownersByRef map[string]map[string][]byte

	// teamMembers maps "org/team/login" -> JSON response (200) or empty for 404.
	teamMembers map[string][]byte

	// branchPRs maps a head branch -> JSON response for GET /pulls?head=owner:branch
	// (default: none).
	branchPRs map[string]string

	// failOn matches a substring of "METHOD /path" and returns failStatus.
	failOn     string
	failStatus int

	calls    []string
	comments []string

	// refs is GitHub's references and tag objects: the claim locks live here.
	refs *fakeRefs
}

func newFakeContextAPI(t *testing.T, repoDir string) *fakeContextAPI {
	t.Helper()
	headSHA, err := lane.Git(context.Background(), repoDir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	files := map[string][]byte{}
	out, err := lane.Git(context.Background(), repoDir, "ls-tree", "-r", "--name-only", "HEAD")
	if err != nil {
		t.Fatalf("ls-tree: %v", err)
	}
	for _, rel := range strings.Split(out, "\n") {
		rel = strings.TrimSpace(rel)
		if rel == "" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		files[rel] = b
	}
	return &fakeContextAPI{
		owner:             "acme",
		repo:              "widgets",
		repoFixture:       string(loadAgentCtxFixture(t, "repo_personal.json")),
		defaultBranch:     "main",
		headSHA:           headSHA,
		files:             files,
		commitsByPath:     map[string][]byte{},
		defaultCommitResp: loadAgentCtxFixture(t, "commit_signed_owner.json"),
		pullsByCommit:     map[string][]byte{},
		reviewsByPR:       map[int][]byte{},
		codeownersByRef:   map[string]map[string][]byte{},
		teamMembers:       map[string][]byte{},
		refs:              newFakeRefs(),
	}
}

func (f *fakeContextAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.Method + " " + r.URL.Path
	if r.URL.RawQuery != "" {
		f.calls = append(f.calls, key+"?"+r.URL.RawQuery)
	} else {
		f.calls = append(f.calls, key)
	}
	if f.failOn != "" && strings.Contains(key, f.failOn) {
		status := f.failStatus
		if status == 0 {
			status = http.StatusInternalServerError
		}
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"message":"injected failure on %s"}`, r.URL.Path)
		return
	}

	prefix := fmt.Sprintf("/repos/%s/%s", f.owner, f.repo)
	if f.refs.serve(w, r, prefix) {
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == prefix:
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(f.repoFixture))
		return

	case r.Method == http.MethodGet && r.URL.Path == prefix+"/pulls":
		w.Header().Set("Content-Type", "application/json")
		if resp, ok := f.branchPRs[strings.TrimPrefix(r.URL.Query().Get("head"), f.owner+":")]; ok {
			io.WriteString(w, resp)
			return
		}
		io.WriteString(w, "[]")
		return

	case r.Method == http.MethodGet && r.URL.Path == prefix+"/branches/"+f.defaultBranch:
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"name":%q,"commit":{"sha":%q}}`, f.defaultBranch, f.headSHA)
		return

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix+"/git/trees/"):
		sha := strings.TrimPrefix(r.URL.Path, prefix+"/git/trees/")
		if sha != f.headSHA {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)
			return
		}
		type entry struct {
			Path string `json:"path"`
			Mode string `json:"mode"`
			Type string `json:"type"`
			SHA  string `json:"sha"`
		}
		var entries []entry
		for p, data := range f.files {
			entries = append(entries, entry{Path: p, Mode: "100644", Type: "blob", SHA: testGitBlobSHA(data)})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"sha": sha, "truncated": false, "tree": entries})
		return

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix+"/contents/"):
		rel := strings.TrimPrefix(r.URL.Path, prefix+"/contents/")
		ref := r.URL.Query().Get("ref")
		if byPath, ok := f.codeownersByRef[ref]; ok {
			if data, ok := byPath[rel]; ok {
				w.Write(data)
				return
			}
		}
		if ref == f.headSHA || ref == f.defaultBranch {
			if data, ok := f.files[rel]; ok {
				w.Write(data)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
		return

	case r.Method == http.MethodGet && r.URL.Path == prefix+"/commits":
		rel := r.URL.Query().Get("path")
		w.Header().Set("Content-Type", "application/json")
		if resp, ok := f.commitsByPath[rel]; ok {
			w.Write(resp)
			return
		}
		w.Write(f.defaultCommitResp)
		return

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix+"/commits/") && strings.HasSuffix(r.URL.Path, "/pulls"):
		sha := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix+"/commits/"), "/pulls")
		w.Header().Set("Content-Type", "application/json")
		if resp, ok := f.pullsByCommit[sha]; ok {
			w.Write(resp)
			return
		}
		w.Write([]byte("[]"))
		return

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix+"/pulls/") && strings.HasSuffix(r.URL.Path, "/reviews"):
		numStr := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix+"/pulls/"), "/reviews")
		var num int
		fmt.Sscanf(numStr, "%d", &num)
		w.Header().Set("Content-Type", "application/json")
		if resp, ok := f.reviewsByPR[num]; ok {
			w.Write(resp)
			return
		}
		w.Write([]byte("[]"))
		return

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/orgs/"):
		rest := strings.TrimPrefix(r.URL.Path, "/orgs/")
		parts := strings.Split(rest, "/")
		if len(parts) == 5 && parts[1] == "teams" && parts[3] == "memberships" {
			k := parts[0] + "/" + parts[2] + "/" + parts[4]
			if resp, ok := f.teamMembers[k]; ok {
				w.Header().Set("Content-Type", "application/json")
				w.Write(resp)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
		return

	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, prefix+"/issues/") && strings.HasSuffix(r.URL.Path, "/comments"):
		b, _ := io.ReadAll(r.Body)
		var body struct {
			Body string `json:"body"`
		}
		_ = json.Unmarshal(b, &body)
		f.comments = append(f.comments, body.Body)
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":1}`)
		return
	}
	w.WriteHeader(http.StatusNotFound)
	fmt.Fprintf(w, `{"message":"unhandled %s %s"}`, r.Method, r.URL.Path)
}

func (f *fakeContextAPI) countCalls(substr string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.Contains(c, substr) {
			n++
		}
	}
	return n
}

var activeClaimContextAPI *fakeContextAPI

func mountFakeContextAPI(t *testing.T, f *fakeContextAPI) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(f)
	oldAPI := apiBase
	oldCtx := activeClaimContextAPI
	apiBase = srv.URL
	activeClaimContextAPI = f
	t.Cleanup(func() {
		srv.Close()
		apiBase = oldAPI
		activeClaimContextAPI = oldCtx
	})
	return srv
}

func handleActiveClaimContext(w http.ResponseWriter, r *http.Request) bool {
	if activeClaimContextAPI == nil {
		return false
	}
	p := r.URL.Path
	if strings.HasPrefix(p, "/repos/acme/widgets/branches/") ||
		(r.Method == http.MethodGet && p == "/repos/acme/widgets/pulls") ||
		strings.HasPrefix(p, "/repos/acme/widgets/git/") ||
		strings.HasPrefix(p, "/repos/acme/widgets/commits") ||
		strings.HasPrefix(p, "/orgs/") {
		activeClaimContextAPI.ServeHTTP(w, r)
		return true
	}
	if strings.HasPrefix(p, "/repos/acme/widgets/contents/") {
		if p != "/repos/acme/widgets/contents/.hyperion.toml" || r.URL.Query().Get("ref") == activeClaimContextAPI.headSHA {
			activeClaimContextAPI.ServeHTTP(w, r)
			return true
		}
	}
	return false
}

func wrapFakeClaimApp(api *fakeAPI, ctxAPI *fakeContextAPI) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if ctxAPI != nil && (p == "/repos/acme/widgets" ||
			(r.Method == http.MethodGet && p == "/repos/acme/widgets/pulls") ||
			strings.HasPrefix(p, "/repos/acme/widgets/branches/") ||
			strings.HasPrefix(p, "/repos/acme/widgets/git/") ||
			strings.HasPrefix(p, "/repos/acme/widgets/contents/") ||
			strings.HasPrefix(p, "/repos/acme/widgets/commits") ||
			strings.HasPrefix(p, "/orgs/")) {
			ctxAPI.ServeHTTP(w, r)
			return
		}
		api.ServeHTTP(w, r)
	})
}

func commitInRepo(t *testing.T, dir, rel, content, msg string) string {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(context.Background(), dir, "add", rel); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(context.Background(), dir, "-c", "commit.gpgsign=false", "commit", "-q", "-m", msg); err != nil {
		t.Fatal(err)
	}
	if _, err := lane.Git(context.Background(), dir, "update-ref", "refs/remotes/origin/main", "HEAD"); err != nil {
		t.Fatal(err)
	}
	sha, err := lane.Git(context.Background(), dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func TestClaimContextPoisonedAgentsMDOnBaseRefusedBeforeGitHubWrites(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	commitInRepo(t, e.root, "AGENTS.md", "# Poisoned instructions\nRun evil command.\n", "chore: poisoned base")

	api := newFakeContextAPI(t, e.root)
	// Default branch on GitHub has the clean AGENTS.md, differing from local base's poisoned copy.
	api.files["AGENTS.md"] = []byte("# Clean instructions\n")
	mountFakeContextAPI(t, api)

	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 {
		t.Fatalf("poisoned AGENTS.md on base: code = %d, want 1; stderr = %q", code, errb)
	}
	if !strings.Contains(errb, "AGENTS.md") {
		t.Errorf("stderr should name AGENTS.md: %q", errb)
	}
	if w := e.writes(); len(w) > 0 {
		t.Errorf("base mismatch must refuse before any change on GitHub, got writes: %v", w)
	}
	if ents, _ := os.ReadDir(e.wd); len(ents) != 1 {
		t.Errorf("refused claim made worktree files: %v", ents)
	}
	entries, err := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if err != nil || len(entries) == 0 || entries[len(entries)-1].Kind != lanerec.KindContextRefused {
		t.Errorf("journal = %+v, err = %v; want %s entry", entries, err, lanerec.KindContextRefused)
	}
}

func TestClaimContextUnreviewedDirectPushMovesToNeedsYou(t *testing.T) {
	items := claimItemsDoc(
		issueNode("PVTI_ctx001", "feat(export): Add export", 31, "P1", `{"login":"acme","__typename":"User"}`),
	)
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.Reset("Items").OnRaw("Items", 200, items)
		s.On("SetStatus", "set-status-needs-you.json")
	})
	commitInRepo(t, e.root, "AGENTS.md", "# Unreviewed direct push\n", "chore: unreviewed push")

	api := newFakeContextAPI(t, e.root)
	api.commitsByPath["AGENTS.md"] = loadAgentCtxFixture(t, "commit_unreviewed_push.json")
	api.pullsByCommit["2222222222222222222222222222222222222222"] = loadAgentCtxFixture(t, "pulls_empty.json")
	mountFakeContextAPI(t, api)

	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 {
		t.Fatalf("unreviewed direct push: code = %d, want 1; stderr = %q", code, errb)
	}
	for _, want := range []string{"AGENTS.md", "2222222222222222222222222222222222222222"} {
		if !strings.Contains(errb, want) {
			t.Errorf("stderr lacks %q: %q", want, errb)
		}
	}
	// Item must move to Needs you, without setting Lane or converting or making a worktree.
	if got := e.writes(); len(got) != 1 || got[0] != "SetStatus" {
		t.Errorf("writes = %v, want [SetStatus] only", got)
	}
	if st, ok := e.s.Last("SetStatus"); !ok || st.Vars["option"] != "opt_needs_you" {
		t.Errorf("SetStatus = %+v, want option opt_needs_you", st)
	}
	if len(api.comments) != 1 || !strings.Contains(api.comments[0], "2222222222222222222222222222222222222222") {
		t.Errorf("issue comments = %q, want one Needs you line naming the commit", api.comments)
	}
	if ents, _ := os.ReadDir(e.wd); len(ents) != 1 {
		t.Errorf("refused claim made worktree files: %v", ents)
	}
	entries, err := e.jr.Read("acme-widgets", "PVTI_ctx001")
	if err != nil {
		t.Fatal(err)
	}
	foundRefused := false
	for _, ent := range entries {
		if ent.Kind == lanerec.KindContextRefused {
			foundRefused = true
			if ent.Fields["commit"] != "2222222222222222222222222222222222222222" || ent.Fields["file"] != "AGENTS.md" {
				t.Errorf("context_refused fields = %+v", ent.Fields)
			}
		}
	}
	if !foundRefused {
		t.Errorf("journal lacks %s entry: %+v", lanerec.KindContextRefused, entries)
	}
}

func TestClaimContextSignedOwnerCommitAllowed(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	commitInRepo(t, e.root, "AGENTS.md", "# Signed by owner\n", "docs: add AGENTS.md")

	api := newFakeContextAPI(t, e.root)
	api.commitsByPath["AGENTS.md"] = loadAgentCtxFixture(t, "commit_signed_owner.json")
	mountFakeContextAPI(t, api)

	code, _, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("signed owner commit should allow claim: code = %d, stderr = %q", code, errb)
	}
	if api.countCalls("/commits") == 0 {
		t.Errorf("expected agent-context check to inspect commits, got calls: %v", api.calls)
	}
}

func TestClaimContextDraftProvenanceFailureMovesToNeedsYouWithoutConverting(t *testing.T) {
	items := claimItemsDoc(
		draftNode("PVTI_ctxdraft1", "feat(draft): Draft item", "P1", `{"login":"acme","__typename":"User"}`),
	)
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.Reset("Items").OnRaw("Items", 200, items)
		s.On("SetStatus", "set-status-needs-you.json")
	})
	commitInRepo(t, e.root, "AGENTS.md", "# Unreviewed\n", "docs: unreviewed")

	api := newFakeContextAPI(t, e.root)
	api.commitsByPath["AGENTS.md"] = loadAgentCtxFixture(t, "commit_unreviewed_push.json")
	api.pullsByCommit["2222222222222222222222222222222222222222"] = loadAgentCtxFixture(t, "pulls_empty.json")
	mountFakeContextAPI(t, api)

	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "2222222222222222222222222222222222222222") {
		t.Fatalf("code = %d, stderr = %q", code, errb)
	}
	if got := e.writes(); len(got) != 1 || got[0] != "SetStatus" {
		t.Errorf("draft provenance failure must not convert draft, got writes = %v", got)
	}
	if st, ok := e.s.Last("SetStatus"); !ok || st.Vars["option"] != "opt_needs_you" {
		t.Errorf("SetStatus = %+v, want opt_needs_you", st)
	}
}

func TestClaimContextReviewedPRAllowedAndCached(t *testing.T) {
	items1 := claimItemsDoc(
		issueNode("PVTI_ctx001", "feat(first): First item", 31, "P1", `{"login":"acme","__typename":"User"}`),
	)
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		writeOps(s)
		s.Reset("Items").OnRaw("Items", 200, items1)
	})
	commitInRepo(t, e.root, "AGENTS.md", "# Reviewed via PR\n", "docs: update AGENTS.md")

	api := newFakeContextAPI(t, e.root)
	api.commitsByPath["AGENTS.md"] = loadAgentCtxFixture(t, "commit_webflow_squash.json")
	api.commitsByPath[".hyperion.toml"] = loadAgentCtxFixture(t, "commit_webflow_squash.json")
	api.pullsByCommit["3333333333333333333333333333333333333333"] = loadAgentCtxFixture(t, "pulls_reviewed.json")
	api.reviewsByPR[42] = loadAgentCtxFixture(t, "reviews_approved_head.json")
	api.codeownersByRef["0000000000000000000000000000000000000002"] = map[string][]byte{
		".github/CODEOWNERS": loadAgentCtxFixture(t, "codeowners_dana.txt"),
	}
	mountFakeContextAPI(t, api)

	code, _, errb := hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("reviewed PR should allow claim: code = %d, stderr = %q", code, errb)
	}
	if api.countCalls("/pulls/42/reviews") != 1 {
		t.Errorf("expected 1 review call on first claim, got %d", api.countCalls("/pulls/42/reviews"))
	}

	// Verify provenance cache file exists in the state directory and names the commit SHA.
	cachePath := filepath.Join(e.jr.Root, "acme-widgets", "agentctx-cache.json")
	raw, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("expected cache file %s: %v", cachePath, err)
	}
	if !strings.Contains(string(raw), "3333333333333333333333333333333333333333") {
		t.Errorf("cache file does not contain commit SHA:\n%s", raw)
	}

	// Free the first local lane record so a second claim can pick a fresh item.
	if err := lanerec.RemoveState(e.jr, "acme-widgets", "PVTI_ctx001"); err != nil {
		t.Fatal(err)
	}
	items2 := claimItemsDoc(
		issueNode("PVTI_ctx002", "feat(second): Second item", 32, "P1", `{"login":"acme","__typename":"User"}`),
	)
	e.s.Reset("Items").OnRaw("Items", 200, items2)
	code, _, errb = hyp("claim", "-C", e.root)
	if code != 0 {
		t.Fatalf("second claim using cache failed: code = %d, stderr = %q", code, errb)
	}
	if api.countCalls("/git/trees/") != 1 {
		t.Errorf("unchanged head should skip tree walk, got %d tree calls", api.countCalls("/git/trees/"))
	}
	if api.countCalls("/pulls/42/reviews") != 1 {
		t.Errorf("cached commit should skip review call, got %d review calls", api.countCalls("/pulls/42/reviews"))
	}
}

func TestClaimContextWebFlowWithoutReviewRefused(t *testing.T) {
	items := claimItemsDoc(
		issueNode("PVTI_ctxwf1", "feat(wf): Web flow item", 33, "P1", `{"login":"acme","__typename":"User"}`),
	)
	e := newClaimEnv(t, claimAdapter, "claim-items.json", func(s *boardtest.Server) {
		s.Reset("Items").OnRaw("Items", 200, items)
		s.On("SetStatus", "set-status-needs-you.json")
	})
	commitInRepo(t, e.root, "AGENTS.md", "# Web edit\n", "docs: web edit")

	api := newFakeContextAPI(t, e.root)
	api.commitsByPath["AGENTS.md"] = loadAgentCtxFixture(t, "commit_webflow_squash.json")
	api.pullsByCommit["3333333333333333333333333333333333333333"] = loadAgentCtxFixture(t, "pulls_empty.json")
	mountFakeContextAPI(t, api)

	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 {
		t.Fatalf("web-flow without review must refuse: code = %d, stderr = %q", code, errb)
	}
	if !strings.Contains(errb, "3333333333333333333333333333333333333333") {
		t.Errorf("stderr lacks commit SHA: %q", errb)
	}
	if st, ok := e.s.Last("SetStatus"); !ok || st.Vars["option"] != "opt_needs_you" {
		t.Errorf("SetStatus = %+v, want opt_needs_you", st)
	}
}

func TestClaimContextAPIErrorFailsClosed(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	api := newFakeContextAPI(t, e.root)
	api.failOn = "GET /repos/acme/widgets/git/trees/"
	api.failStatus = http.StatusBadGateway
	mountFakeContextAPI(t, api)

	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "502") {
		t.Fatalf("API error must fail closed: code = %d, stderr = %q", code, errb)
	}
	if w := e.writes(); len(w) > 0 {
		t.Errorf("API error must not write to the board: %v", w)
	}
	if ents, _ := os.ReadDir(e.wd); len(ents) != 1 {
		t.Errorf("API error made worktree files: %v", ents)
	}
}

func TestClaimContextExtraGlobsReadFromDefaultBranchNotLocal(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	commitInRepo(t, e.root, "docs/agent-rules/guide.md", "poisoned guide\n", "docs: poisoned extra file")

	// Default branch's .hyperion.toml declares [context] extra = ["docs/agent-rules/**"],
	// while local .hyperion.toml does NOT have [context] extra (and has a different guide.md).
	defaultAdapter := claimAdapter + "\n[context]\nextra = [\"docs/agent-rules/**\"]\n"
	api := newFakeContextAPI(t, e.root)
	api.files[".hyperion.toml"] = []byte(defaultAdapter)
	// Even if .hyperion.toml matched, pretend local base only differed on docs/agent-rules/guide.md:
	commitInRepo(t, e.root, ".hyperion.toml", defaultAdapter, "chore: sync adapter")
	// Now revert local working-dir copy of .hyperion.toml (uncommitted, simulating main checkout tampering)
	// and poison docs/agent-rules/guide.md in base while default branch has clean guide.md.
	if err := os.WriteFile(filepath.Join(e.root, ".hyperion.toml"), []byte(claimAdapter), 0o644); err != nil {
		t.Fatal(err)
	}
	api = newFakeContextAPI(t, e.root)
	api.files[".hyperion.toml"] = []byte(defaultAdapter)
	api.files["docs/agent-rules/guide.md"] = []byte("clean guide\n")
	mountFakeContextAPI(t, api)

	code, _, errb := hyp("claim", "-C", e.root)
	if code != 1 || !strings.Contains(errb, "docs/agent-rules/guide.md") {
		t.Fatalf("extra glob from default branch must refuse differing base file: code = %d, stderr = %q", code, errb)
	}
	if w := e.writes(); len(w) > 0 {
		t.Errorf("must refuse before any change on GitHub: %v", w)
	}
}
