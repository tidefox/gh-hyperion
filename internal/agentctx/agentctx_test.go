package agentctx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMatcherBuiltInAndExtra(t *testing.T) {
	m, err := NewMatcher([]string{"docs/agent-rules/**", "*.prompt.md", "custom/"})
	if err != nil {
		t.Fatal(err)
	}
	wantMatch := []string{
		".hyperion.toml",
		"AGENTS.md",
		"sub/dir/AGENTS.md",
		"AGENTS.override.md",
		"a/AGENTS.override.md",
		"CLAUDE.md",
		"pkg/CLAUDE.md",
		"CLAUDE.local.md",
		"GEMINI.md",
		"sub/GEMINI.md",
		".claude/settings.json",
		".claude/skills/foo/SKILL.md",
		".claude-plugin/marketplace.json",
		".agents/skills/hyp-plan/SKILL.md",
		".gemini/settings.json",
		".antigravity/rules.md",
		".agent/workflows/deploy.md",
		".mcp.json",
		"docs/agent-rules/a.md",
		"docs/agent-rules/sub/b.md",
		"review.prompt.md",
		"custom/file.txt",
		"custom/nested/file.txt",
	}
	for _, p := range wantMatch {
		if !m.Match(p) {
			t.Errorf("Match(%q) = false, want true", p)
		}
	}
	wantNoMatch := []string{
		"README.md",
		"cmd/main.go",
		"internal/agentctx/verify.go",
		"docs/other/a.md",
		"sub/review.prompt.md",
		"not-AGENTS.md",
	}
	for _, p := range wantNoMatch {
		if m.Match(p) {
			t.Errorf("Match(%q) = true, want false", p)
		}
	}

	for _, bad := range []string{"", " ", "!AGENTS.md", "/AGENTS.md", `\AGENTS.md`, "../AGENTS.md", "a/../b", "docs/[bad", "foo ", " foo"} {
		if _, err := NewMatcher([]string{bad}); err == nil {
			t.Errorf("NewMatcher([%q]) succeeded, want error", bad)
		}
	}
}

func TestCodeownersParsingAndPrecedence(t *testing.T) {
	co := ParseCodeowners([]byte(`
# comment
* @default-owner
AGENTS.md @alice @acme-org/sec-team
docs/ @docs-team
docs/public/
.claude/ @bob # inline comment
sub/*.md @carol
`))
	check := func(path string, wantLogins []string, wantTeams []string) {
		t.Helper()
		got := co.OwnersFor(path)
		var logins, teams []string
		for _, ow := range got {
			if ow.IsTeam() {
				teams = append(teams, ow.Org+"/"+ow.Team)
			} else {
				logins = append(logins, ow.Login)
			}
		}
		if strings.Join(logins, ",") != strings.Join(wantLogins, ",") || strings.Join(teams, ",") != strings.Join(wantTeams, ",") {
			t.Errorf("OwnersFor(%q) = logins %v teams %v, want logins %v teams %v", path, logins, teams, wantLogins, wantTeams)
		}
	}
	check("AGENTS.md", []string{"alice"}, []string{"acme-org/sec-team"})
	check("sub/AGENTS.md", []string{"carol"}, nil) // last rule sub/*.md overrides AGENTS.md
	check("docs/a.md", []string{"docs-team"}, nil)
	check("docs/public/a.md", nil, nil) // cleared by unowned rule
	check(".claude/settings.json", []string{"bob"}, nil)
	check("main.go", []string{"default-owner"}, nil)
}

type stubAPI struct {
	repoInfo   RepoInfo
	headSHA    string
	tree       Tree
	files      map[string]map[string][]byte // ref -> path -> bytes
	lastCommit map[string]Commit            // path -> commit
	commits    map[string]Commit            // sha -> commit
	pulls      map[string][]PullRequest     // sha -> pulls
	reviews    map[int][]Review             // pr -> reviews
	teams      map[string]bool              // "org/team:login" -> member
	failMethod string
	calls      map[string]int
}

func newStubAPI() *stubAPI {
	return &stubAPI{
		repoInfo:   RepoInfo{DefaultBranch: "main", OwnerLogin: "acme", OwnerType: "User"},
		headSHA:    "head111111111111111111111111111111111111",
		files:      map[string]map[string][]byte{},
		lastCommit: map[string]Commit{},
		commits:    map[string]Commit{},
		pulls:      map[string][]PullRequest{},
		reviews:    map[int][]Review{},
		teams:      map[string]bool{},
		calls:      map[string]int{},
	}
}

func (s *stubAPI) bump(name string) error {
	s.calls[name]++
	if s.failMethod == name {
		return fmt.Errorf("injected %s error", name)
	}
	return nil
}

func (s *stubAPI) Repo(ctx context.Context, owner, repo string) (RepoInfo, error) {
	if err := s.bump("Repo"); err != nil {
		return RepoInfo{}, err
	}
	return s.repoInfo, nil
}

func (s *stubAPI) BranchHead(ctx context.Context, owner, repo, branch string) (string, error) {
	if err := s.bump("BranchHead"); err != nil {
		return "", err
	}
	return s.headSHA, nil
}

func (s *stubAPI) Tree(ctx context.Context, owner, repo, sha string) (Tree, error) {
	if err := s.bump("Tree"); err != nil {
		return Tree{}, err
	}
	return s.tree, nil
}

func (s *stubAPI) FileAt(ctx context.Context, owner, repo, relPath, ref string) ([]byte, error) {
	if err := s.bump("FileAt"); err != nil {
		return nil, err
	}
	if byPath, ok := s.files[ref]; ok {
		if b, ok := byPath[relPath]; ok {
			return b, nil
		}
	}
	return nil, ErrNotFound
}

func (s *stubAPI) LastCommitForPath(ctx context.Context, owner, repo, ref, relPath string) (Commit, error) {
	if err := s.bump("LastCommitForPath"); err != nil {
		return Commit{}, err
	}
	c, ok := s.lastCommit[relPath]
	if !ok {
		return Commit{}, fmt.Errorf("no commit for %s", relPath)
	}
	return c, nil
}

func (s *stubAPI) Commit(ctx context.Context, owner, repo, sha string) (Commit, error) {
	if err := s.bump("Commit"); err != nil {
		return Commit{}, err
	}
	c, ok := s.commits[sha]
	if !ok {
		return Commit{}, fmt.Errorf("no commit %s", sha)
	}
	return c, nil
}

func (s *stubAPI) CommitPulls(ctx context.Context, owner, repo, sha string) ([]PullRequest, error) {
	if err := s.bump("CommitPulls"); err != nil {
		return nil, err
	}
	return s.pulls[sha], nil
}

func (s *stubAPI) PullReviews(ctx context.Context, owner, repo string, number int) ([]Review, error) {
	if err := s.bump("PullReviews"); err != nil {
		return nil, err
	}
	return s.reviews[number], nil
}

func (s *stubAPI) TeamMember(ctx context.Context, org, team, login string) (bool, error) {
	if err := s.bump("TeamMember"); err != nil {
		return false, err
	}
	return s.teams[org+"/"+team+":"+login], nil
}

func baseInput(api API, tree map[string]FileBlob, cachePath string) VerifyInput {
	return VerifyInput{
		API:       api,
		Owner:     "acme",
		Repo:      "widgets",
		BaseRef:   "origin/main",
		BaseSHA:   "head111111111111111111111111111111111111",
		BaseTree:  tree,
		CachePath: cachePath,
	}
}

func TestVerifyMultiCommitRebaseCannotGrantSelfCodeownership(t *testing.T) {
	api := newStubAPI()
	api.tree = Tree{
		SHA: api.headSHA,
		Entries: []TreeEntry{
			{Path: "AGENTS.md", Mode: "100644", Type: "blob", SHA: "blob_agents"},
		},
	}
	// Rebase-merged PR #10:
	//   B0 (before merge): CODEOWNERS names @dana
	//   R1 (commit 1 of PR #10, parent B0): attacker adds @mallory to CODEOWNERS
	//   R2 (commit 2 of PR #10, parent R1): attacker edits AGENTS.md
	//   @mallory approves PR #10 on its final head.
	// CODEOWNERS must be read from B0, NOT R1!
	api.lastCommit["AGENTS.md"] = Commit{
		SHA:            "R222222222222222222222222222222222222222",
		CommitterLogin: "mallory", VerificationKnown: true, Verified: false,
		Parents: []string{"R111111111111111111111111111111111111111"},
	}
	api.commits["R111111111111111111111111111111111111111"] = Commit{
		SHA:            "R111111111111111111111111111111111111111",
		CommitterLogin: "mallory", VerificationKnown: true, Verified: false,
		Parents: []string{"B000000000000000000000000000000000000000"},
	}
	pr10 := PullRequest{
		Number: 10, MergedAt: "2026-12-16T00:00:00Z",
		BaseRef: "main", BaseSHA: "older_base_before_rebase",
		HeadSHA: "head_pr10", AuthorLogin: "attacker",
	}
	api.pulls["R222222222222222222222222222222222222222"] = []PullRequest{pr10}
	api.pulls["R111111111111111111111111111111111111111"] = []PullRequest{pr10}
	api.pulls["B000000000000000000000000000000000000000"] = nil
	api.reviews[10] = []Review{{UserLogin: "mallory", UserType: "User", State: "APPROVED", CommitID: "head_pr10"}}
	api.files["R111111111111111111111111111111111111111"] = map[string][]byte{".github/CODEOWNERS": []byte("AGENTS.md @mallory\n")}
	api.files["B000000000000000000000000000000000000000"] = map[string][]byte{".github/CODEOWNERS": []byte("AGENTS.md @dana\n")}

	baseTree := map[string]FileBlob{"AGENTS.md": {SHA: "blob_agents", Mode: "100644"}}
	_, err := Verify(context.Background(), baseInput(api, baseTree, filepath.Join(t.TempDir(), CacheFileName)))
	var pe *ProvenanceError
	if !errors.As(err, &pe) {
		t.Fatalf("got %v, want *ProvenanceError", err)
	}
	if pe.File != "AGENTS.md" || pe.Commit != "R222222222222222222222222222222222222222" {
		t.Errorf("ProvenanceError = %+v", pe)
	}

	// Now approve by @dana (actual owner at B0): must pass!
	api.reviews[10] = append(api.reviews[10], Review{UserLogin: "dana", UserType: "User", State: "APPROVED", CommitID: "head_pr10"})
	res, err := Verify(context.Background(), baseInput(api, baseTree, filepath.Join(t.TempDir(), CacheFileName)))
	if err != nil {
		t.Fatalf("with @dana approval at B0: %v", err)
	}
	if res.Verdicts["AGENTS.md"].Method != "reviewed" || res.Verdicts["AGENTS.md"].Approver != "dana" {
		t.Errorf("verdict = %+v", res.Verdicts["AGENTS.md"])
	}
	if res.Verdicts["AGENTS.md"].CodeownersBlobSHA != GitBlobSHA([]byte("AGENTS.md @dana\n")) {
		t.Errorf("codeowners blob SHA mismatch: %+v", res.Verdicts["AGENTS.md"])
	}
}

func TestVerifyReviewStates(t *testing.T) {
	makeCase := func(reviews []Review) error {
		api := newStubAPI()
		api.tree = Tree{SHA: api.headSHA, Entries: []TreeEntry{{Path: "AGENTS.md", Mode: "100644", Type: "blob", SHA: "b1"}}}
		api.lastCommit["AGENTS.md"] = Commit{
			SHA: "c1", CommitterLogin: "web-flow", VerificationKnown: true, Verified: true, Parents: []string{"p1"},
		}
		api.pulls["c1"] = []PullRequest{{
			Number: 7, MergedAt: "2026-12-16T00:00:00Z", BaseRef: "main", BaseSHA: "p1", HeadSHA: "final_head", AuthorLogin: "bot[bot]",
		}}
		api.reviews[7] = reviews
		api.files["p1"] = map[string][]byte{".github/CODEOWNERS": []byte("AGENTS.md @dana\n")}
		baseTree := map[string]FileBlob{"AGENTS.md": {SHA: "b1", Mode: "100644"}}
		_, err := Verify(context.Background(), baseInput(api, baseTree, filepath.Join(t.TempDir(), CacheFileName)))
		return err
	}

	if err := makeCase([]Review{{UserLogin: "dana", State: "APPROVED", CommitID: "older_head"}}); err == nil {
		t.Error("stale approval on older commit should fail")
	}
	if err := makeCase([]Review{
		{UserLogin: "dana", State: "APPROVED", CommitID: "final_head"},
		{UserLogin: "dana", State: "CHANGES_REQUESTED", CommitID: "final_head"},
	}); err == nil {
		t.Error("approval superseded by CHANGES_REQUESTED should fail")
	}
	if err := makeCase([]Review{
		{UserLogin: "dana", State: "APPROVED", CommitID: "final_head"},
		{UserLogin: "dana", State: "DISMISSED", CommitID: "final_head"},
	}); err == nil {
		t.Error("dismissed approval should fail")
	}
	if err := makeCase([]Review{
		{UserLogin: "dana", State: "APPROVED", CommitID: "final_head"},
		{UserLogin: "dana", State: "COMMENTED", CommitID: "final_head"},
	}); err != nil {
		t.Errorf("follow-up COMMENTED after APPROVED should still pass: %v", err)
	}
}

func TestVerifyOrgTeamOwnerAndOrgWithoutCodeowners(t *testing.T) {
	api := newStubAPI()
	api.repoInfo = RepoInfo{DefaultBranch: "main", OwnerLogin: "acme-org", OwnerType: "Organization"}
	api.tree = Tree{SHA: api.headSHA, Entries: []TreeEntry{{Path: "AGENTS.md", Mode: "100644", Type: "blob", SHA: "b1"}}}
	baseTree := map[string]FileBlob{"AGENTS.md": {SHA: "b1", Mode: "100644"}}

	// Org repo with no CODEOWNERS: even a verified signature from a login matching org name does NOT count.
	api.lastCommit["AGENTS.md"] = Commit{
		SHA: "c_org", CommitterLogin: "acme-org", CommitterType: "User",
		VerificationKnown: true, Verified: true, Parents: []string{"p0"},
	}
	if _, err := Verify(context.Background(), baseInput(api, baseTree, filepath.Join(t.TempDir(), CacheFileName))); err == nil {
		t.Fatal("org repo with no CODEOWNERS must refuse")
	}

	// Org repo with @acme-org/maintainers in CODEOWNERS and active team member approval -> passes!
	api.files["p0"] = map[string][]byte{"docs/CODEOWNERS": []byte("AGENTS.md @acme-org/maintainers\n")}
	api.pulls["c_org"] = []PullRequest{{
		Number: 9, MergedAt: "2026-12-16T00:00:00Z", BaseRef: "main", BaseSHA: "p0", HeadSHA: "h9", AuthorLogin: "contrib",
	}}
	api.reviews[9] = []Review{{UserLogin: "lee", UserType: "User", State: "APPROVED", CommitID: "h9"}}
	api.teams["acme-org/maintainers:lee"] = false
	if _, err := Verify(context.Background(), baseInput(api, baseTree, filepath.Join(t.TempDir(), CacheFileName))); err == nil {
		t.Fatal("non-member of team owner must refuse")
	}
	api.teams["acme-org/maintainers:lee"] = true
	res, err := Verify(context.Background(), baseInput(api, baseTree, filepath.Join(t.TempDir(), CacheFileName)))
	if err != nil {
		t.Fatalf("active team member approval should pass: %v", err)
	}
	if res.Verdicts["AGENTS.md"].Approver != "lee" {
		t.Errorf("verdict = %+v", res.Verdicts["AGENTS.md"])
	}
}

func TestVerifyMultiFileCommitDistinctCodeownersNotConflatedInCache(t *testing.T) {
	api := newStubAPI()
	api.tree = Tree{
		SHA: api.headSHA,
		Entries: []TreeEntry{
			{Path: ".claude/settings.json", Mode: "100644", Type: "blob", SHA: "b_claude"},
			{Path: "AGENTS.md", Mode: "100644", Type: "blob", SHA: "b_agents"},
		},
	}
	sameCommit := Commit{
		SHA: "shared_commit_sha", CommitterLogin: "web-flow", VerificationKnown: true, Verified: true, Parents: []string{"p0"},
	}
	api.lastCommit["AGENTS.md"] = sameCommit
	api.lastCommit[".claude/settings.json"] = sameCommit
	api.pulls["shared_commit_sha"] = []PullRequest{{
		Number: 12, MergedAt: "2026-12-16T00:00:00Z", BaseRef: "main", BaseSHA: "p0", HeadSHA: "h12",
	}}
	// Only @alice approved; @alice owns AGENTS.md, @bob owns .claude/.
	api.reviews[12] = []Review{{UserLogin: "alice", State: "APPROVED", CommitID: "h12"}}
	api.files["p0"] = map[string][]byte{".github/CODEOWNERS": []byte("AGENTS.md @alice\n.claude/ @bob\n")}

	baseTree := map[string]FileBlob{
		"AGENTS.md":             {SHA: "b_agents", Mode: "100644"},
		".claude/settings.json": {SHA: "b_claude", Mode: "100644"},
	}
	_, err := Verify(context.Background(), baseInput(api, baseTree, filepath.Join(t.TempDir(), CacheFileName)))
	var pe *ProvenanceError
	if !errors.As(err, &pe) || pe.File != ".claude/settings.json" {
		t.Fatalf("got %v, want ProvenanceError on .claude/settings.json", err)
	}
}

func TestVerifyTruncatedTreeAndSymlinkModeDiffFailClosed(t *testing.T) {
	api := newStubAPI()
	api.tree = Tree{SHA: api.headSHA, Truncated: true}
	_, err := Verify(context.Background(), baseInput(api, nil, filepath.Join(t.TempDir(), CacheFileName)))
	if err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("truncated tree must fail closed, got %v", err)
	}

	// Mode difference (symlink 120000 vs regular file 100644) must refuse as BaseMismatchError.
	api.tree = Tree{SHA: api.headSHA, Entries: []TreeEntry{{Path: "AGENTS.md", Mode: "100644", Type: "blob", SHA: "same_sha"}}}
	baseTree := map[string]FileBlob{"AGENTS.md": {SHA: "same_sha", Mode: "120000"}}
	_, err = Verify(context.Background(), baseInput(api, baseTree, filepath.Join(t.TempDir(), CacheFileName)))
	var mm *BaseMismatchError
	if !errors.As(err, &mm) || len(mm.Diffs) != 1 || mm.Diffs[0].Path != "AGENTS.md" {
		t.Fatalf("mode mismatch: got %v, want BaseMismatchError", err)
	}
}

func TestVerifyCorruptCacheFailsSafe(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), CacheFileName)
	if err := os.WriteFile(cachePath, []byte("{corrupt json"), 0o600); err != nil {
		t.Fatal(err)
	}
	api := newStubAPI()
	api.tree = Tree{SHA: api.headSHA, Entries: []TreeEntry{{Path: "AGENTS.md", Mode: "100644", Type: "blob", SHA: "b1"}}}
	api.lastCommit["AGENTS.md"] = Commit{SHA: "c_signed", CommitterLogin: "acme", VerificationKnown: true, Verified: true}
	baseTree := map[string]FileBlob{"AGENTS.md": {SHA: "b1", Mode: "100644"}}

	res, err := Verify(context.Background(), baseInput(api, baseTree, cachePath))
	if err != nil {
		t.Fatalf("corrupt cache should re-verify cleanly: %v", err)
	}
	if res.CacheHit {
		t.Error("corrupt cache should not count as cache hit")
	}
}

func TestVerifyCommitProvenanceCacheReuseAcrossHeads(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), CacheFileName)
	api := newStubAPI()
	api.tree = Tree{SHA: api.headSHA, Entries: []TreeEntry{{Path: "AGENTS.md", Mode: "100644", Type: "blob", SHA: "b1"}}}
	api.lastCommit["AGENTS.md"] = Commit{
		SHA: "c_pr42", CommitterLogin: "web-flow", VerificationKnown: true, Verified: true, Parents: []string{"p0"},
	}
	api.pulls["c_pr42"] = []PullRequest{{
		Number: 42, MergedAt: "2026-12-16T00:00:00Z", BaseRef: "main", BaseSHA: "p0", HeadSHA: "h42",
	}}
	api.reviews[42] = []Review{{UserLogin: "dana", State: "APPROVED", CommitID: "h42"}}
	api.files["p0"] = map[string][]byte{".github/CODEOWNERS": []byte("AGENTS.md @dana\n")}
	baseTree := map[string]FileBlob{"AGENTS.md": {SHA: "b1", Mode: "100644"}}

	if _, err := Verify(context.Background(), baseInput(api, baseTree, cachePath)); err != nil {
		t.Fatalf("first verify: %v", err)
	}
	if api.calls["CommitPulls"] != 1 || api.calls["PullReviews"] != 1 {
		t.Fatalf("first verify calls = %+v", api.calls)
	}

	// Simulate default branch moving to a new head (and clearing head cache to force commit lookup):
	// the per-commit provenance cache for c_pr42 must satisfy AGENTS.md without re-calling pulls/reviews.
	c := LoadCache(cachePath)
	c.Heads = map[string]HeadCache{}
	if err := SaveCache(cachePath, c); err != nil {
		t.Fatal(err)
	}
	api.headSHA = "head222222222222222222222222222222222222"
	api.tree.SHA = api.headSHA
	if _, err := Verify(context.Background(), baseInput(api, baseTree, cachePath)); err != nil {
		t.Fatalf("second verify using commit cache: %v", err)
	}
	if api.calls["CommitPulls"] != 1 || api.calls["PullReviews"] != 1 {
		t.Errorf("commit cache should avoid pulls/reviews calls, got %+v", api.calls)
	}
}

func TestRESTClientAndRedaction(t *testing.T) {
	const secret = "ghs_super_secret_token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/repos/acme/widgets":
			fmt.Fprint(w, `{"default_branch":"main","owner":{"login":"acme","type":"User"}}`)
		case "/repos/acme/widgets/branches/main":
			fmt.Fprint(w, `{"name":"main","commit":{"sha":"abc123"}}`)
		case "/orgs/acme-org/teams/core/memberships/dana":
			fmt.Fprint(w, `{"state":"active"}`)
		case "/orgs/acme-org/teams/core/memberships/stranger":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"message":"boom"}`)
		}
	}))
	defer srv.Close()

	c := NewRESTClient(srv.URL, secret, srv.Client())
	if strings.Contains(c.String(), secret) {
		t.Fatalf("String() leaked token: %s", c.String())
	}
	info, err := c.Repo(context.Background(), "acme", "widgets")
	if err != nil || info.DefaultBranch != "main" || info.OwnerType != "User" {
		t.Fatalf("Repo = %+v, %v", info, err)
	}
	sha, err := c.BranchHead(context.Background(), "acme", "widgets", "main")
	if err != nil || sha != "abc123" {
		t.Fatalf("BranchHead = %q, %v", sha, err)
	}
	ok, err := c.TeamMember(context.Background(), "acme-org", "core", "dana")
	if err != nil || !ok {
		t.Fatalf("TeamMember(dana) = %v, %v", ok, err)
	}
	ok, err = c.TeamMember(context.Background(), "acme-org", "core", "stranger")
	if err != nil || ok {
		t.Fatalf("TeamMember(stranger) = %v, %v", ok, err)
	}
	if _, err := c.Tree(context.Background(), "acme", "widgets", "abc123"); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("Tree error = %v", err)
	}
}
