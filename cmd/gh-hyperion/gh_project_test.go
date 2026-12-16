package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
)

type mintedToken struct {
	inst  int
	repos []string
	perms map[string]any
	token string
}

// multiRepoAPI serves two GitHub repositories (acme/widgets and acme/gadgets) with distinct
// installations and tokens, recording every mint and revocation.
type multiRepoAPI struct {
	t       *testing.T
	mu      sync.Mutex
	minted  []mintedToken
	revoked []string
}

func (f *multiRepoAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch p := r.Method + " " + r.URL.Path; p {
	case "GET /repos/acme/widgets/installation":
		fmt.Fprint(w, `{"id": 11, "app_slug": "acme-hyperion", "repository_selection": "selected"}`)
	case "GET /repos/acme/gadgets/installation":
		fmt.Fprint(w, `{"id": 22, "app_slug": "acme-hyperion", "repository_selection": "selected"}`)
	case "POST /app/installations/11/access_tokens":
		f.handleMint(w, r, 11, "ghs_token_widgets")
	case "POST /app/installations/22/access_tokens":
		f.handleMint(w, r, 22, "ghs_token_gadgets")
	case "DELETE /installation/token":
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		f.revoked = append(f.revoked, tok)
		w.WriteHeader(204)
	default:
		f.t.Errorf("unexpected %s", p)
		w.WriteHeader(500)
	}
}

func (f *multiRepoAPI) handleMint(w http.ResponseWriter, r *http.Request, inst int, tok string) {
	var body struct {
		Repositories []string       `json:"repositories"`
		Permissions  map[string]any `json:"permissions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.t.Errorf("decode mint body: %v", err)
		w.WriteHeader(400)
		return
	}
	f.minted = append(f.minted, mintedToken{
		inst:  inst,
		repos: body.Repositories,
		perms: body.Permissions,
		token: tok,
	})
	fmt.Fprintf(w, `{"token": %q}`, tok)
}

func initRepoWithOrigin(t *testing.T, dir, origin string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "remote", "add", "origin", origin)
}

func setupMultiProject(t *testing.T) (projA, projB, noAdapter, badAdapter string, api *multiRepoAPI) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	projA = filepath.Join(root, "acme-widgets")
	projB = filepath.Join(root, "acme-gadgets")
	noAdapter = filepath.Join(root, "acme-unmanaged")
	badAdapter = filepath.Join(root, "acme-broken")

	initRepoWithOrigin(t, projA, "https://github.com/acme/widgets.git")
	initRepoWithOrigin(t, projB, "https://github.com/acme/gadgets.git")
	initRepoWithOrigin(t, noAdapter, "https://github.com/acme/unmanaged.git")
	initRepoWithOrigin(t, badAdapter, "https://github.com/acme/broken.git")

	writeAdapter := func(dir, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ".hyperion.toml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeAdapter(projA, "[project]\nname = \"acme-widgets\"\nboard = \"acme/1\"\n[commands]\nverify = \"true\"\n")
	writeAdapter(projB, "[project]\nname = \"acme-gadgets\"\nboard = \"acme/2\"\n[commands]\nverify = \"true\"\n")
	writeAdapter(badAdapter, "[project]\nboard = \"not-a-board\"\n")

	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(root, "app.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	if err := os.WriteFile(keyPath, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	api = &multiRepoAPI{t: t}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	t.Setenv("HYPERION_APP_ID", "123456")
	t.Setenv("HYPERION_APP_KEY", keyPath)
	t.Setenv(board.TokenEnv, "")
	oldAPI, oldGh := apiBase, ghToken
	apiBase = srv.URL
	ghToken = func(context.Context) (string, error) { return "", errors.New("no board token in test") }
	t.Cleanup(func() { apiBase, ghToken = oldAPI, oldGh })
	return projA, projB, noAdapter, badAdapter, api
}

func envMap(t *testing.T, path string) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, l := range readLines(t, path) {
		k, v, _ := strings.Cut(l, "=")
		m[k] = v
	}
	return m
}

func TestGhCrossProjectReadsOtherProjectFromFirstCheckout(t *testing.T) {
	projA, projB, _, _, api := setupMultiProject(t)
	rec := fakeGh(t)
	t.Chdir(projA)

	wantPRPerms := map[string]any{
		"pull_requests": "read", "checks": "read", "statuses": "read",
		"contents": "read", "metadata": "read", "actions": "read",
	}

	// From project A's checkout, hyp gh -C <B> -- pr view 42 reads B with B's token.
	var out, errb bytes.Buffer
	if code := run([]string{"gh", "-C", projB, "--", "pr", "view", "42", "--json", "title"}, &out, &errb); code != 0 {
		t.Fatalf("code %d, err %s", code, &errb)
	}
	if got := out.String(); got != "hello-from-gh\n" {
		t.Fatalf("stdout = %q, want gh output", got)
	}
	if strings.Contains(out.String()+errb.String(), "ghs_token_gadgets") {
		t.Fatal("B's token leaked into output")
	}
	if got, want := readLines(t, rec+".args"), []string{"pr", "view", "42", "--json", "title"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
	if got := readLines(t, rec+".pwd")[0]; got != realPath(t, projB) {
		t.Errorf("gh ran in %q, want %q", got, realPath(t, projB))
	}
	env := envMap(t, rec+".env")
	if env["GH_REPO"] != "acme/gadgets" || env["GH_TOKEN"] != "ghs_token_gadgets" {
		t.Fatalf("GH_REPO=%q GH_TOKEN=%q, want acme/gadgets and ghs_token_gadgets", env["GH_REPO"], env["GH_TOKEN"])
	}
	if len(api.minted) != 1 || api.minted[0].inst != 22 || !reflect.DeepEqual(api.minted[0].repos, []string{"gadgets"}) || !reflect.DeepEqual(api.minted[0].perms, wantPRPerms) {
		t.Fatalf("minted = %+v, want inst 22 gadgets %v", api.minted, wantPRPerms)
	}
	if !reflect.DeepEqual(api.revoked, []string{"ghs_token_gadgets"}) {
		t.Fatalf("revoked = %q, want [ghs_token_gadgets]", api.revoked)
	}

	// A subdirectory inside B finds B's adapter up the tree and mints B's token.
	subB := filepath.Join(projB, "sub", "nested")
	if err := os.MkdirAll(subB, 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"gh", "-C", subB, "--", "pr", "checks", "42"}, &out, &errb); code != 0 {
		t.Fatalf("subdir -C: code %d, err %s", code, &errb)
	}
	if env := envMap(t, rec+".env"); env["GH_REPO"] != "acme/gadgets" || env["GH_TOKEN"] != "ghs_token_gadgets" {
		t.Fatalf("subdir -C: GH_REPO=%q GH_TOKEN=%q", env["GH_REPO"], env["GH_TOKEN"])
	}

	// -R matching -C's origin (either before or after --) is allowed.
	for _, args := range [][]string{
		{"gh", "-C", projB, "-R", "Acme/Gadgets", "--", "pr", "view", "42"},
		{"gh", "-C", projB, "--", "pr", "view", "42", "-R", "acme/gadgets"},
	} {
		out.Reset()
		errb.Reset()
		if code := run(args, &out, &errb); code != 0 {
			t.Errorf("%q: code %d, err %s", args, code, &errb)
		}
	}

	// Without -C, project A's checkout still reads A with A's own token.
	out.Reset()
	errb.Reset()
	if code := run([]string{"gh", "--", "pr", "view", "7"}, &out, &errb); code != 0 {
		t.Fatalf("default -C: code %d, err %s", code, &errb)
	}
	if env := envMap(t, rec+".env"); env["GH_REPO"] != "acme/widgets" || env["GH_TOKEN"] != "ghs_token_widgets" {
		t.Fatalf("default -C: GH_REPO=%q GH_TOKEN=%q, want acme/widgets and ghs_token_widgets", env["GH_REPO"], env["GH_TOKEN"])
	}
	last := api.minted[len(api.minted)-1]
	if last.inst != 11 || !reflect.DeepEqual(last.repos, []string{"widgets"}) {
		t.Fatalf("last mint = %+v, want inst 11 widgets", last)
	}
	if len(api.revoked) != len(api.minted) {
		t.Fatalf("revoked %d of %d minted tokens", len(api.revoked), len(api.minted))
	}
}

func TestGhCrossProjectRefusesNoAdapterAndForeignRepo(t *testing.T) {
	projA, projB, noAdapter, badAdapter, api := setupMultiProject(t)
	rec := fakeGh(t)
	t.Chdir(projA)

	cases := []struct {
		name string
		args []string
	}{
		{"-R after -- with no-adapter repo", []string{"gh", "--", "pr", "view", "42", "-R", "acme/unmanaged"}},
		{"-R before -- with no-adapter repo", []string{"gh", "-R", "acme/unmanaged", "--", "pr", "view", "42"}},
		{"-R before -- naming other project without -C", []string{"gh", "-R", "acme/gadgets", "--", "pr", "view", "42"}},
		{"-C pointing at repo with no adapter", []string{"gh", "-C", noAdapter, "--", "pr", "view", "42"}},
		{"-C pointing at repo with no adapter and matching -R", []string{"gh", "-C", noAdapter, "-R", "acme/unmanaged", "--", "pr", "view", "42"}},
		{"-C pointing at repo with invalid adapter", []string{"gh", "-C", badAdapter, "--", "pr", "view", "42"}},
		{"-C B with foreign -R after --", []string{"gh", "-C", projB, "--", "pr", "view", "42", "-R", "acme/unmanaged"}},
		{"-C B with foreign -R before --", []string{"gh", "-C", projB, "-R", "acme/unmanaged", "--", "pr", "view", "42"}},
		{"-C B with write command", []string{"gh", "-C", projB, "--", "pr", "create"}},
	}
	for _, tc := range cases {
		var out, errb bytes.Buffer
		if code := run(tc.args, &out, &errb); code != 2 {
			t.Errorf("%s: code %d, want 2 (err %q)", tc.name, code, &errb)
		}
		if !strings.Contains(errb.String(), "refused") {
			t.Errorf("%s: stderr %q does not say refused", tc.name, &errb)
		}
	}

	// Running without -C inside a checkout that has no adapter is refused too.
	t.Chdir(noAdapter)
	var out, errb bytes.Buffer
	if code := run([]string{"gh", "--", "pr", "view", "42"}, &out, &errb); code != 2 {
		t.Errorf("cwd without adapter: code %d, want 2 (err %q)", code, &errb)
	}
	if !strings.Contains(errb.String(), "refused") {
		t.Errorf("cwd without adapter: stderr %q does not say refused", &errb)
	}

	if len(api.minted) != 0 || len(api.revoked) != 0 {
		t.Fatalf("refusals minted %d tokens and revoked %d", len(api.minted), len(api.revoked))
	}
	if _, err := os.Stat(rec + ".args"); err == nil {
		t.Fatal("gh ran for a refused invocation")
	}
}
