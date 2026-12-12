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
	a := &App{ID: "6169875", Key: key(t), Now: func() time.Time { return now }}
	tok, err := a.JWT()
	if err != nil {
		t.Fatal(err)
	}
	claims := verify(t, tok)
	want := map[string]any{"iss": "6169875", "iat": float64(now.Unix() - 60), "exp": float64(now.Unix() + 540)}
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
