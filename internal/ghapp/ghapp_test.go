package ghapp

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// The key is made here, never committed: a .pem in testdata would trip gitleaks.
var (
	keyOnce sync.Once
	testKey *rsa.PrivateKey
)

func key(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	keyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		testKey = k
	})
	return testKey
}

func TestParseKey(t *testing.T) {
	k := key(t)
	pkcs1 := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	pkcs8 := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	for name, b := range map[string][]byte{"pkcs1": pkcs1, "pkcs8": pkcs8} {
		got, err := ParseKey(b)
		if err != nil || !got.Equal(k) {
			t.Errorf("%s: got %v, %v", name, got != nil, err)
		}
	}
	for name, b := range map[string][]byte{"empty": nil, "junk": []byte("-----BEGIN X-----\nAAAA\n-----END X-----\n")} {
		if _, err := ParseKey(b); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestJWT(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	a := &App{ID: "123456", Key: key(t), Now: func() time.Time { return now }}
	tok, err := a.JWT()
	if err != nil {
		t.Fatal(err)
	}
	claims := verify(t, tok)
	want := map[string]any{"iss": "123456", "iat": float64(now.Unix() - 60), "exp": float64(now.Unix() + 540)}
	if !reflect.DeepEqual(claims, want) {
		t.Fatalf("claims %v, want %v", claims, want)
	}
	if _, err := (&App{Key: key(t)}).JWT(); err == nil {
		t.Fatal("want an error without an App ID")
	}
}

// verify checks a JWT's RS256 signature with the test key and returns its claims.
func verify(t *testing.T, tok string) map[string]any {
	t.Helper()
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT has %d parts", len(parts))
	}
	var header map[string]string
	decode(t, parts[0], &header)
	if header["alg"] != "RS256" {
		t.Fatalf("alg %q", header["alg"])
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&key(t).PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("signature: %v", err)
	}
	var claims map[string]any
	decode(t, parts[1], &claims)
	return claims
}

func decode(t *testing.T, s string, v any) {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

const secret = "ghs_testtoken_not_real"

// fakeGitHub answers the App endpoints and records what it was asked.
type fakeGitHub struct {
	t       *testing.T
	mu      sync.Mutex
	minted  []map[string]any
	revoked int
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("X-GitHub-Api-Version") == "" {
		f.t.Errorf("%s %s: no API version", r.Method, r.URL.Path)
	}
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch {
	case r.Method == "GET" && r.URL.Path == "/repos/acme/widgets/installation":
		verify(f.t, auth)
		fmt.Fprint(w, `{"id": 42}`)
	case r.Method == "GET" && r.URL.Path == "/repos/acme/other/installation":
		w.WriteHeader(404)
		fmt.Fprint(w, `{"message": "Not Found"}`)
	case r.Method == "POST" && r.URL.Path == "/app/installations/42/access_tokens":
		verify(f.t, auth)
		var body map[string]any
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &body)
		f.minted = append(f.minted, body)
		fmt.Fprintf(w, `{"token": %q, "expires_at": "2030-01-01T00:00:00Z"}`, secret)
	case r.Method == "DELETE" && r.URL.Path == "/installation/token":
		if auth != secret {
			f.t.Errorf("revoke with %q", auth)
		}
		f.revoked++
		w.WriteHeader(204)
	case r.Method == "GET" && r.URL.Path == "/app":
		verify(f.t, auth)
		fmt.Fprint(w, `{"id": 1, "slug": "acme-hyperion"}`)
	case r.Method == "GET" && r.URL.Path == "/app/installations":
		verify(f.t, auth)
		fmt.Fprint(w, `[{"id": 42, "repository_selection": "selected", "account": {"login": "acme"}}]`)
	case r.Method == "GET" && r.URL.Path == "/repos/acme/widgets":
		if auth != secret {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"message": "Bad credentials"}`)
			return
		}
		fmt.Fprint(w, `{"default_branch": "main"}`)
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL)
		w.WriteHeader(500)
	}
}

func TestInstallationMintRevoke(t *testing.T) {
	f := &fakeGitHub{t: t}
	srv := httptest.NewServer(f)
	defer srv.Close()
	a := &App{ID: "1", Key: key(t), API: srv.URL}
	ctx := context.Background()

	inst, err := a.Installation(ctx, "acme", "widgets")
	if err != nil || inst != 42 {
		t.Fatalf("installation = %d, %v", inst, err)
	}
	if _, err := a.Installation(ctx, "acme", "other"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("missing installation: %v", err)
	}

	c, err := a.Mint(ctx, inst, "widgets", map[string]string{"contents": "write"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"repositories": []any{"widgets"}, "permissions": map[string]any{"contents": "write"}}
	if !reflect.DeepEqual(f.minted[0], want) {
		t.Fatalf("mint body %v, want %v", f.minted[0], want)
	}
	if r, err := c.Repo(ctx, "acme", "widgets"); err != nil || r.DefaultBranch != "main" {
		t.Fatalf("repo = %+v, %v", r, err)
	}
	if err := c.Revoke(ctx); err != nil || f.revoked != 1 {
		t.Fatalf("revoke: %v, revoked %d", err, f.revoked)
	}

	if s := fmt.Sprint(c); strings.Contains(s, secret) {
		t.Fatalf("String shows the token: %s", s)
	}
	h := c.GitAuthHeader()
	enc := strings.TrimPrefix(h, "AUTHORIZATION: basic ")
	if dec, _ := base64.StdEncoding.DecodeString(enc); string(dec) != "x-access-token:"+secret {
		t.Fatalf("header decodes to %q", dec)
	}
}

func TestMintRefusesWideRequests(t *testing.T) {
	a := &App{ID: "1", Key: key(t), API: "http://127.0.0.1:0"}
	ctx := context.Background()
	if _, err := a.Mint(ctx, 42, "acme/widgets", map[string]string{"contents": "write"}); err == nil {
		t.Fatal("want an error for owner/repo")
	}
	if _, err := a.Mint(ctx, 42, "widgets", nil); err == nil {
		t.Fatal("want an error without permissions")
	}
}

func TestErrorsDoNotShowTheToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		fmt.Fprint(w, `{"message": "Resource not accessible by integration"}`)
	}))
	defer srv.Close()
	c := &Client{api: srv.URL, http: http.DefaultClient, bearer: secret}
	_, err := c.OpenPR(context.Background(), "acme", "widgets", "feat/x")
	if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "403") {
		t.Fatalf("error %v", err)
	}
	if strings.Contains(err.Error(), "head=") {
		t.Fatalf("error carries the query: %v", err)
	}
}

func TestExplain(t *testing.T) {
	srv := httptest.NewServer(&fakeGitHub{t: t})
	defer srv.Close()
	got := (&App{ID: "1", Key: key(t), API: srv.URL}).Explain(context.Background())
	want := "App acme-hyperion (ID 1) is installed on: acme (selected repositories); add the repository to its installation"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestAPIError(t *testing.T) {
	for in, want := range map[string]string{
		`{"message": "Not Found"}`: "Not Found",
		`{"message": "Validation Failed", "errors": [{"resource": "PullRequest", "code": "custom", "message": "No commits between main and feat/x"}]}`: "Validation Failed; No commits between main and feat/x",
		`{"message": "Validation Failed", "errors": [{"resource": "PullRequest", "field": "head", "code": "invalid"}]}`:                                "Validation Failed; head invalid",
		`not json`: "",
	} {
		if got := apiError([]byte(in)); got != want {
			t.Errorf("apiError(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestClientFromToken(t *testing.T) {
	var gotAuth, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		gotBody = nil
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &gotBody)
		switch r.URL.Path {
		case "/graphql":
			if q, _ := gotBody["query"].(string); strings.Contains(q, "bad") {
				fmt.Fprint(w, `{"data": {"x": 1}, "errors": [{"message": "no such field"}, {"message": "second"}]}`)
				return
			}
			fmt.Fprint(w, `{"data": {"viewer": {"login": "dana"}}}`)
		default:
			w.WriteHeader(201)
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL+"/", secret, nil)
	if strings.Contains(c.String(), secret) {
		t.Fatal("String shows the token")
	}

	var out struct{ Viewer struct{ Login string } }
	if err := c.GraphQL(context.Background(), "query{viewer{login}}", map[string]any{"a": 1}, &out); err != nil {
		t.Fatal(err)
	}
	if out.Viewer.Login != "dana" || gotAuth != "Bearer "+secret || gotBody["variables"].(map[string]any)["a"] != float64(1) {
		t.Fatalf("login %q, auth %q, body %v", out.Viewer.Login, gotAuth, gotBody)
	}

	// Errors win over data: a partial answer is not a whole one.
	err := c.GraphQL(context.Background(), "query{bad}", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "no such field; second") || strings.Contains(err.Error(), secret) {
		t.Fatalf("error %v", err)
	}

	if err := c.Comment(context.Background(), "acme", "widgets", 7, "hello"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/repos/acme/widgets/issues/7/comments" || gotBody["body"] != "hello" {
		t.Fatalf("comment went to %s with %v", gotPath, gotBody)
	}
}

// fakeMergeAPI answers the GraphQL calls auto-merge makes, for one pull request.
type fakeMergeAPI struct {
	pr      string            // the pullRequest object the query answers with; "null" for none
	commits map[string]string // cursor ("" for page 1) -> commits JSON object; "null" pr when nil
	vars    []map[string]any
	query   []string
	auth    []string
}

func (f *fakeMergeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	f.query, f.vars, f.auth = append(f.query, body.Query), append(f.vars, body.Variables), append(f.auth, r.Header.Get("Authorization"))
	switch {
	case r.URL.Path != "/graphql":
		w.WriteHeader(404)
	case strings.Contains(body.Query, "enablePullRequestAutoMerge"):
		if body.Variables["method"] == "REBASE" {
			fmt.Fprint(w, `{"data": null, "errors": [{"message": "Auto merge is not allowed for this repository"}]}`)
			return
		}
		fmt.Fprint(w, `{"data": {"enablePullRequestAutoMerge": {"pullRequest": {"autoMergeRequest": {"enabledAt": "2026-12-13T00:00:00Z"}}}}}`)
	case strings.Contains(body.Query, "commits("):
		if f.commits == nil {
			fmt.Fprint(w, `{"data": {"repository": {"pullRequest": null}}}`)
			return
		}
		cursor, _ := body.Variables["after"].(string)
		fmt.Fprintf(w, `{"data": {"repository": {"pullRequest": {"commits": %s}}}}`, f.commits[cursor])
	default:
		fmt.Fprintf(w, `{"data": {"repository": {"pullRequest": %s}}}`, f.pr)
	}
}

func TestMergeState(t *testing.T) {
	f := &fakeMergeAPI{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := NewClient(srv.URL, secret, nil)
	ctx := context.Background()

	f.pr = `{"id": "PR_kwDOabc", "state": "OPEN", "author": {"login": "acme-hyperion", "__typename": "Bot"},
		"headRepository": {"nameWithOwner": "acme/widgets"}, "autoMergeRequest": null}`
	got, err := c.MergeState(ctx, "acme", "widgets", 5)
	if err != nil {
		t.Fatal(err)
	}
	want := MergeState{ID: "PR_kwDOabc", State: "OPEN", Author: "acme-hyperion", AuthorIsBot: true, HeadRepo: "acme/widgets"}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	v := f.vars[0]
	if v["owner"] != "acme" || v["name"] != "widgets" || v["number"] != float64(5) || f.auth[0] != "Bearer "+secret {
		t.Fatalf("variables %v, auth %q", v, f.auth[0])
	}
	for _, field := range []string{"id", "state", "author{login", "headRepository{nameWithOwner}", "autoMergeRequest{enabledAt}"} {
		if !strings.Contains(f.query[0], field) {
			t.Errorf("the query does not ask for %s", field)
		}
	}

	// A deleted fork, an author who is gone, auto-merge already on.
	f.pr = `{"id": "PR_2", "state": "MERGED", "author": null, "headRepository": null, "autoMergeRequest": {"enabledAt": "2026-12-13T00:00:00Z"}}`
	got, err = c.MergeState(ctx, "acme", "widgets", 6)
	if err != nil || got != (MergeState{ID: "PR_2", State: "MERGED", AutoMerge: true}) {
		t.Fatalf("got %+v, %v", got, err)
	}

	f.pr = "null"
	if _, err = c.MergeState(ctx, "acme", "widgets", 7); err == nil || !strings.Contains(err.Error(), "#7 not found in acme/widgets") {
		t.Fatalf("a missing pull request: %v", err)
	}
}

func TestPRCommits(t *testing.T) {
	f := &fakeMergeAPI{commits: map[string]string{
		"": `{
			"pageInfo": {"hasNextPage": true, "endCursor": "c1"},
			"nodes": [
				{"commit": {"oid": "aaa", "message": "feat: one\n\nAssisted-by: claude-code:opus", "author": {"name": "Acme Bot", "email": "bot@example.com"}}}
			]
		}`,
		"c1": `{
			"pageInfo": {"hasNextPage": false, "endCursor": "c2"},
			"nodes": [
				{"commit": {"oid": "bbb", "message": "fix: two", "author": null}}
			]
		}`,
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := NewClient(srv.URL, secret, nil)
	ctx := context.Background()

	got, err := c.PRCommits(ctx, "acme", "widgets", 5)
	if err != nil {
		t.Fatal(err)
	}
	want := []PRCommit{
		{SHA: "aaa", AuthorName: "Acme Bot", AuthorEmail: "bot@example.com", Message: "feat: one\n\nAssisted-by: claude-code:opus"},
		{SHA: "bbb", Message: "fix: two"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if len(f.vars) != 2 || f.vars[0]["after"] != nil || f.vars[1]["after"] != "c1" || f.auth[0] != "Bearer "+secret {
		t.Fatalf("vars %v, auth %q", f.vars, f.auth)
	}

	// Missing pull request.
	f.commits = nil
	if _, err := c.PRCommits(ctx, "acme", "widgets", 7); err == nil || !strings.Contains(err.Error(), "#7 not found in acme/widgets") {
		t.Fatalf("missing PR: %v", err)
	}
}

func TestEnableAutoMerge(t *testing.T) {
	f := &fakeMergeAPI{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := NewClient(srv.URL, secret, nil)
	ctx := context.Background()

	for method, want := range map[string]string{"squash": "SQUASH", "merge": "MERGE"} {
		f.vars, f.query = nil, nil
		if err := c.EnableAutoMerge(ctx, "PR_kwDOabc", method, ""); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		if v := f.vars[0]; !reflect.DeepEqual(v, map[string]any{"id": "PR_kwDOabc", "method": want}) {
			t.Errorf("%s: variables %v", method, v)
		}
		if strings.Contains(f.query[0], "commitBody") || strings.Contains(f.query[0], "commitHeadline") {
			t.Errorf("%s: empty body should omit commit fields: %s", method, f.query[0])
		}
	}
	// With a commit body: sent as commitBody; headline stays default.
	f.vars, f.query = nil, nil
	body := "Assisted-by: claude-code:opus\nCo-authored-by: Dana <dana@example.com>"
	if err := c.EnableAutoMerge(ctx, "PR_kwDOabc", "squash", body); err != nil {
		t.Fatalf("squash with body: %v", err)
	}
	if want := map[string]any{"id": "PR_kwDOabc", "method": "SQUASH", "body": body}; !reflect.DeepEqual(f.vars[0], want) {
		t.Errorf("variables %v, want %v", f.vars[0], want)
	}
	if !strings.Contains(f.query[0], "commitBody:$body") || strings.Contains(f.query[0], "commitHeadline") {
		t.Errorf("query %s", f.query[0])
	}

	// GitHub's refusal is the error, and the token is not in it.
	err := c.EnableAutoMerge(ctx, "PR_kwDOabc", "rebase", "")
	if err == nil || !strings.Contains(err.Error(), "Auto merge is not allowed for this repository") || strings.Contains(err.Error(), secret) {
		t.Fatalf("error %v", err)
	}
	// An unknown method is refused before any request.
	n := len(f.vars)
	if err := c.EnableAutoMerge(ctx, "PR_kwDOabc", "ff", ""); err == nil || len(f.vars) != n {
		t.Fatalf("an unknown method: %v, %d requests", err, len(f.vars)-n)
	}
}

func TestFileAt(t *testing.T) {
	var gotAccept, gotAuth, gotURI string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAccept, gotAuth, gotURI = r.Header.Get("Accept"), r.Header.Get("Authorization"), r.URL.RequestURI()
		switch r.URL.Path {
		case "/repos/acme/widgets/contents/.hyperion.toml":
			if r.URL.Query().Get("ref") == "gone" {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"message": "Not Found"}`)
				return
			}
			fmt.Fprint(w, "[merge]\nauto = \"squash\"\n")
		case "/repos/acme/widgets/contents/docs/a b.md":
			fmt.Fprint(w, "spaced")
		case "/repos/acme/widgets/contents/big":
			w.Write(make([]byte, 1<<20+5))
		default:
			w.WriteHeader(500)
			fmt.Fprint(w, `{"message": "boom"}`)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, secret, nil)
	ctx := context.Background()

	got, err := c.FileAt(ctx, "acme", "widgets", ".hyperion.toml", "release/1.x")
	if err != nil || string(got) != "[merge]\nauto = \"squash\"\n" {
		t.Fatalf("got %q, %v", got, err)
	}
	if gotAccept != "application/vnd.github.raw+json" || gotAuth != "Bearer "+secret || gotURI != "/repos/acme/widgets/contents/.hyperion.toml?ref=release%2F1.x" {
		t.Errorf("accept %q, auth %q, uri %q", gotAccept, gotAuth, gotURI)
	}
	if got, err := c.FileAt(ctx, "acme", "widgets", "docs/a b.md", "main"); err != nil || string(got) != "spaced" {
		t.Errorf("a path with a space: %q, %v", got, err)
	}
	if _, err := c.FileAt(ctx, "acme", "widgets", ".hyperion.toml", "gone"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing file: %v", err)
	}
	if _, err := c.FileAt(ctx, "acme", "widgets", "big", "main"); err == nil || !strings.Contains(err.Error(), "over 1 MiB") {
		t.Errorf("a big file: %v", err)
	}
	if _, err := c.FileAt(ctx, "acme", "widgets", "other", "main"); err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "boom") || strings.Contains(err.Error(), secret) {
		t.Errorf("a server error: %v", err)
	}
}

// A job's log is behind a redirect to a signed address on another host, which must never see
// the token.
func TestJobLog(t *testing.T) {
	var blobAuth string
	blob := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blobAuth = r.Header.Get("Authorization")
		fmt.Fprint(w, "step 1\n--- FAIL: TestA\n")
	}))
	defer blob.Close()
	var gotAuth string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/repos/acme/widgets/actions/jobs/9001/logs":
			// Another host name, as the real one is: Go compares names, not ports.
			http.Redirect(w, r, strings.Replace(blob.URL, "127.0.0.1", "localhost", 1)+"/signed?sig=x", http.StatusFound)
		case "/repos/acme/widgets/actions/jobs/9002/logs":
			w.WriteHeader(410)
			fmt.Fprint(w, `{"message": "Logs expired"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer api.Close()
	c := NewClient(api.URL, secret, nil)
	ctx := context.Background()

	rc, err := c.JobLog(ctx, "acme", "widgets", 9001)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if string(got) != "step 1\n--- FAIL: TestA\n" || gotAuth != "Bearer "+secret {
		t.Errorf("got %q, auth %q", got, gotAuth)
	}
	if blobAuth != "" {
		t.Errorf("the token went to the other host: %q", blobAuth)
	}
	if _, err := c.JobLog(ctx, "acme", "widgets", 9002); err == nil || !strings.Contains(err.Error(), "410") || !strings.Contains(err.Error(), "Logs expired") || strings.Contains(err.Error(), secret) {
		t.Errorf("an expired log: %v", err)
	}
}

// fakeIssues records each request and answers the issue calls.
type fakeIssues struct {
	reqs       []string // "METHOD path?query"
	bodies     []map[string]any
	milestones int // how many open milestones the list holds
}

func (f *fakeIssues) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	json.NewDecoder(r.Body).Decode(&body)
	f.reqs = append(f.reqs, r.Method+" "+r.URL.RequestURI())
	f.bodies = append(f.bodies, body)
	if r.Header.Get("Authorization") != "Bearer "+secret {
		w.WriteHeader(401)
		return
	}
	switch {
	case r.Method == "POST" && r.URL.Path == "/repos/acme/widgets/issues":
		w.WriteHeader(201)
		fmt.Fprint(w, `{"number": 12, "html_url": "https://github.com/acme/widgets/issues/12"}`)
	case r.Method == "GET" && r.URL.Path == "/repos/acme/widgets/milestones":
		page := r.URL.Query().Get("page")
		var out []Milestone
		for i := (map[string]int{"1": 0, "2": 100, "3": 200}[page]); i < f.milestones && i < (map[string]int{"1": 100, "2": 200, "3": 300}[page]); i++ {
			out = append(out, Milestone{Number: i + 1, Title: fmt.Sprintf("v%d", i+1)})
		}
		json.NewEncoder(w).Encode(out)
	case strings.HasSuffix(r.URL.Path, "/labels/gone"):
		w.WriteHeader(404)
		fmt.Fprint(w, `{"message": "Label does not exist"}`)
	default:
		fmt.Fprint(w, `{}`)
	}
}

func TestIssueCalls(t *testing.T) {
	f := &fakeIssues{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := NewClient(srv.URL, secret, nil)
	ctx := context.Background()
	str := func(s string) *string { return &s }

	issue, err := c.CreateIssue(ctx, "acme", "widgets", NewIssue{Title: "Widgets crash", Body: "Steps", Labels: []string{"bug", "needs triage"}, Milestone: 3})
	if err != nil || issue.Number != 12 || issue.URL != "https://github.com/acme/widgets/issues/12" {
		t.Fatalf("create: %+v, %v", issue, err)
	}
	if got := f.bodies[0]; !reflect.DeepEqual(got, map[string]any{"title": "Widgets crash", "body": "Steps", "labels": []any{"bug", "needs triage"}, "milestone": float64(3)}) {
		t.Errorf("create body %v", got)
	}

	f.bodies = nil
	f.reqs = nil
	for _, p := range []IssuePatch{
		{Title: str("New title"), Body: str("")},
		{State: "closed", StateReason: "not_planned"},
		{State: "open", StateReason: "reopened"},
		{Milestone: 4},
		{NoMilestone: true},
	} {
		if err := c.EditIssue(ctx, "acme", "widgets", 12, p); err != nil {
			t.Fatalf("%+v: %v", p, err)
		}
	}
	wantBodies := []map[string]any{
		{"title": "New title", "body": ""},
		{"state": "closed", "state_reason": "not_planned"},
		{"state": "open", "state_reason": "reopened"},
		{"milestone": float64(4)},
		{"milestone": nil},
	}
	if !reflect.DeepEqual(f.bodies, wantBodies) {
		t.Errorf("edit bodies %v, want %v", f.bodies, wantBodies)
	}
	for _, r := range f.reqs {
		if r != "PATCH /repos/acme/widgets/issues/12" {
			t.Errorf("edit went to %q", r)
		}
	}
	if err := c.EditIssue(ctx, "acme", "widgets", 12, IssuePatch{}); err == nil || len(f.reqs) != 5 {
		t.Errorf("an empty patch: %v, %d requests", err, len(f.reqs))
	}

	f.reqs, f.bodies = nil, nil
	if err := c.AddLabels(ctx, "acme", "widgets", 12, []string{"a b", "c"}); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveLabel(ctx, "acme", "widgets", 12, "needs triage/x"); err != nil {
		t.Fatal(err)
	}
	wantReqs := []string{"POST /repos/acme/widgets/issues/12/labels", "DELETE /repos/acme/widgets/issues/12/labels/needs%20triage%2Fx"}
	if !reflect.DeepEqual(f.reqs, wantReqs) || !reflect.DeepEqual(f.bodies[0], map[string]any{"labels": []any{"a b", "c"}}) {
		t.Errorf("label requests %q, bodies %v", f.reqs, f.bodies)
	}
	if err := c.RemoveLabel(ctx, "acme", "widgets", 12, "gone"); err == nil || !strings.Contains(err.Error(), "Label does not exist") || strings.Contains(err.Error(), secret) {
		t.Errorf("a label the issue lacks: %v", err)
	}
}

func TestOpenMilestonesReadsEveryPage(t *testing.T) {
	f := &fakeIssues{milestones: 250}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := NewClient(srv.URL, secret, nil)
	got, err := c.OpenMilestones(context.Background(), "acme", "widgets")
	if err != nil || len(got) != 250 || got[0] != (Milestone{1, "v1"}) || got[249] != (Milestone{250, "v250"}) {
		t.Fatalf("%d milestones, %v", len(got), err)
	}
	if len(f.reqs) != 3 || !strings.Contains(f.reqs[0], "state=open") {
		t.Errorf("requests %q", f.reqs)
	}
	f = &fakeIssues{}
	srv2 := httptest.NewServer(f)
	defer srv2.Close()
	if got, err := NewClient(srv2.URL, secret, nil).OpenMilestones(context.Background(), "acme", "widgets"); err != nil || len(got) != 0 {
		t.Errorf("no milestones: %v, %v", got, err)
	}
}

func TestRequestReviewersAndPRAuthor(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotBody = r.Method, r.URL.Path, nil
		json.NewDecoder(r.Body).Decode(&gotBody)
		switch {
		case r.Method == "GET":
			fmt.Fprint(w, `[{"number": 5, "html_url": "https://github.com/acme/widgets/pull/5", "user": {"login": "acme-hyperion[bot]"}}]`)
		case gotBody["reviewers"] != nil && gotBody["reviewers"].([]any)[0] == "author":
			w.WriteHeader(422)
			fmt.Fprint(w, `{"message": "Review cannot be requested from pull request author."}`)
		default:
			w.WriteHeader(201)
			fmt.Fprint(w, `{}`)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, secret, nil)
	ctx := context.Background()

	pr, err := c.OpenPR(ctx, "acme", "widgets", "feat/x")
	if err != nil || pr.Number != 5 || pr.Author() != "acme-hyperion[bot]" {
		t.Fatalf("pr %+v, %v", pr, err)
	}
	if err := c.RequestReviewers(ctx, "acme", "widgets", 5, []string{"dana", "lee"}, []string{"maintainers"}); err != nil {
		t.Fatal(err)
	}
	if gotMethod != "POST" || gotPath != "/repos/acme/widgets/pulls/5/requested_reviewers" ||
		!reflect.DeepEqual(gotBody, map[string]any{"reviewers": []any{"dana", "lee"}, "team_reviewers": []any{"maintainers"}}) {
		t.Errorf("%s %s %v", gotMethod, gotPath, gotBody)
	}
	// Users alone, teams alone: the other key is not sent.
	c.RequestReviewers(ctx, "acme", "widgets", 5, []string{"dana"}, nil)
	if !reflect.DeepEqual(gotBody, map[string]any{"reviewers": []any{"dana"}}) {
		t.Errorf("users only: %v", gotBody)
	}
	c.RequestReviewers(ctx, "acme", "widgets", 5, nil, []string{"maintainers"})
	if !reflect.DeepEqual(gotBody, map[string]any{"team_reviewers": []any{"maintainers"}}) {
		t.Errorf("teams only: %v", gotBody)
	}
	// GitHub's refusal is the error; nobody named is refused before a request.
	if err := c.RequestReviewers(ctx, "acme", "widgets", 5, []string{"author"}, nil); err == nil || !strings.Contains(err.Error(), "cannot be requested from pull request author") || strings.Contains(err.Error(), secret) {
		t.Errorf("a refused request: %v", err)
	}
	gotMethod = ""
	if err := c.RequestReviewers(ctx, "acme", "widgets", 5, nil, nil); err == nil || gotMethod != "" {
		t.Errorf("nobody named: %v, method %q", err, gotMethod)
	}
}

func TestBranchPRs(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(401)
			return
		}
		queries = append(queries, r.URL.RequestURI())
		switch r.URL.Query().Get("head") {
		case "acme:feat/many":
			page := r.URL.Query().Get("page")
			var out []PR
			switch page {
			case "1":
				for i := 1; i <= 100; i++ {
					out = append(out, PR{Number: i, URL: fmt.Sprintf("https://github.com/acme/widgets/pull/%d", i), State: "closed"})
				}
			case "2":
				out = append(out, PR{Number: 101, URL: "https://github.com/acme/widgets/pull/101", State: "closed", MergedAt: "2026-12-13T00:00:00Z"})
			}
			json.NewEncoder(w).Encode(out)
		default:
			fmt.Fprint(w, `[
				{"number": 7, "html_url": "https://github.com/acme/widgets/pull/7", "state": "open", "merged_at": null},
				{"number": 6, "html_url": "https://github.com/acme/widgets/pull/6", "state": "closed", "merged_at": null},
				{"number": 5, "html_url": "https://github.com/acme/widgets/pull/5", "state": "closed", "merged_at": "2026-12-13T00:00:00Z"}
			]`)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, secret, nil)
	ctx := context.Background()

	prs, err := c.BranchPRs(ctx, "acme", "widgets", "feat/x")
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 3 {
		t.Fatalf("got %d PRs, want 3: %+v", len(prs), prs)
	}
	if prs[0].Number != 7 || prs[0].State != "open" || prs[0].Merged() {
		t.Errorf("prs[0] = %+v", prs[0])
	}
	if prs[1].Number != 6 || prs[1].State != "closed" || prs[1].Merged() {
		t.Errorf("prs[1] = %+v", prs[1])
	}
	if prs[2].Number != 5 || prs[2].State != "closed" || !prs[2].Merged() {
		t.Errorf("prs[2] = %+v", prs[2])
	}
	if !strings.Contains(queries[0], "head=acme%3Afeat%2Fx") || !strings.Contains(queries[0], "state=all") {
		t.Errorf("query = %q", queries[0])
	}

	many, err := c.BranchPRs(ctx, "acme", "widgets", "feat/many")
	if err != nil || len(many) != 101 || !many[100].Merged() {
		t.Fatalf("paginated: len=%d, err=%v", len(many), err)
	}
}

func TestMintExpiringReturnsTheExpiry(t *testing.T) {
	f := &fakeGitHub{t: t}
	srv := httptest.NewServer(f)
	defer srv.Close()
	a := &App{ID: "1", Key: key(t), API: srv.URL}
	c, exp, err := a.MintExpiring(context.Background(), 42, "widgets", map[string]string{"contents": "write"})
	if err != nil || c.Token() != secret {
		t.Fatalf("MintExpiring = %v, %v", c, err)
	}
	if want := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC); !exp.Equal(want) {
		t.Fatalf("expires %v, want %v", exp, want)
	}
}
