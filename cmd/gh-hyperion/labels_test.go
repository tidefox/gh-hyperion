package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/labels"
)

type labelReq struct {
	Method string
	Path   string
	Body   map[string]any
}

func (r labelReq) String() string { return r.Method + " " + r.Path }

type fakeLabelsAPI struct {
	mu     sync.Mutex
	remote []labels.Label
	reqs   []labelReq
}

func (f *fakeLabelsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+fakeToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.reqs = append(f.reqs, labelReq{Method: r.Method, Path: r.URL.EscapedPath(), Body: body})
	switch r.Method {
	case http.MethodGet:
		if r.URL.Path == "/repos/acme/widgets/labels" {
			_ = json.NewEncoder(w).Encode(f.remote)
			return
		}
	case http.MethodPost:
		if r.URL.Path == "/repos/acme/widgets/labels" {
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{}`)
			return
		}
	case http.MethodPatch:
		if strings.HasPrefix(r.URL.Path, "/repos/acme/widgets/labels/") {
			fmt.Fprint(w, `{}`)
			return
		}
	case http.MethodDelete:
		if strings.HasPrefix(r.URL.Path, "/repos/acme/widgets/labels/") {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
}

func (f *fakeLabelsAPI) writeReqs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.reqs {
		if r.Method != http.MethodGet {
			out = append(out, r.String())
		}
	}
	return out
}

func loadLabelFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "labels", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func labelsProject(t *testing.T, adapterExtra string, labelFileRel string, labelYAML []byte, remote []labels.Label) (dir string, api *fakeAPI, lblAPI *fakeLabelsAPI) {
	t.Helper()
	dir, _, api = setup(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv(board.TokenEnv, "")
	oldGh := ghToken
	ghToken = func(context.Context) (string, error) { return "", errors.New("gh must not run") }
	t.Cleanup(func() { ghToken = oldGh })

	cfg := "[project]\nboard = \"acme/3\"\n\n[commands]\nverify = \"true\"\n" + adapterExtra
	if err := os.WriteFile(filepath.Join(dir, ".hyperion.toml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if labelFileRel != "" {
		full := filepath.Join(dir, labelFileRel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, labelYAML, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	lblAPI = &fakeLabelsAPI{remote: remote}
	mux := http.NewServeMux()
	mux.Handle("/repos/acme/widgets/labels", lblAPI)
	mux.Handle("/repos/acme/widgets/labels/", lblAPI)
	mux.Handle("/", api)
	srv := httptest.NewServer(mux)
	oldAPI := apiBase
	apiBase = srv.URL
	t.Cleanup(func() {
		srv.Close()
		apiBase = oldAPI
	})
	return dir, api, lblAPI
}

func fixtureRemoteLabels(t *testing.T) []labels.Label {
	t.Helper()
	var out []labels.Label
	if err := json.Unmarshal(loadLabelFixture(t, "remote.json"), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLabelsSyncPlanLinesAndDryRun(t *testing.T) {
	dir, api, lblAPI := labelsProject(t, "", ".github/labels.yml", loadLabelFixture(t, "labels.yml"), fixtureRemoteLabels(t))

	t.Run("dry run without prune exits 0 and reads only", func(t *testing.T) {
		code, out, errb := hyp("labels", "sync", "-C", dir)
		if code != 0 {
			t.Fatalf("code=%d, want 0; out=%q err=%q", code, out, errb)
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		wantPrefixes := []string{
			"OK bug",
			"EDIT enhancement",
			"RENAME needs-human -> needs:human",
			"CREATE security",
			"CONFLICT documentation -> docs",
			"UNMANAGED wontfix",
		}
		if len(lines) != len(wantPrefixes) {
			t.Fatalf("got %d lines:\n%s\nwant %d", len(lines), out, len(wantPrefixes))
		}
		for i, want := range wantPrefixes {
			if !strings.HasPrefix(lines[i], want) {
				t.Errorf("line %d = %q, want prefix %q", i, lines[i], want)
			}
		}
		if writes := lblAPI.writeReqs(); len(writes) != 0 {
			t.Fatalf("dry run made writes: %v", writes)
		}
		wantPerms := []map[string]any{{"issues": "read", "metadata": "read"}}
		if !reflect.DeepEqual(api.perms, wantPerms) {
			t.Fatalf("minted perms = %v, want %v", api.perms, wantPerms)
		}
		if api.revoked != 1 {
			t.Fatalf("revoked = %d, want 1", api.revoked)
		}
	})

	t.Run("dry run with --prune shows PRUNE but deletes nothing", func(t *testing.T) {
		code, out, errb := hyp("labels", "sync", "-C", dir, "--prune")
		if code != 0 {
			t.Fatalf("code=%d, want 0; out=%q err=%q", code, out, errb)
		}
		if !strings.Contains(out, "\nPRUNE wontfix\n") && !strings.HasSuffix(strings.TrimSpace(out), "PRUNE wontfix") {
			t.Fatalf("expected PRUNE wontfix in output:\n%s", out)
		}
		if writes := lblAPI.writeReqs(); len(writes) != 0 {
			t.Fatalf("dry run --prune made writes: %v", writes)
		}
	})
}

func TestLabelsSyncCheckExitCodes(t *testing.T) {
	remote := fixtureRemoteLabels(t)

	cases := []struct {
		name     string
		yaml     string
		args     []string
		wantCode int
		wantLine string
	}{
		{
			name:     "ok plus unmanaged exits 0",
			yaml:     string(loadLabelFixture(t, "clean.yml")),
			args:     []string{"--check"},
			wantCode: 0,
			wantLine: "UNMANAGED wontfix",
		},
		{
			name:     "create exits 1",
			yaml:     "- name: bug\n  color: d73a4a\n  description: Something isn't working\n- name: brand-new\n  color: 112233\n",
			args:     []string{"--check"},
			wantCode: 1,
			wantLine: "CREATE brand-new",
		},
		{
			name:     "edit exits 1",
			yaml:     "- name: bug\n  color: 000000\n  description: Something isn't working\n",
			args:     []string{"--check"},
			wantCode: 1,
			wantLine: "EDIT bug",
		},
		{
			name:     "rename exits 1",
			yaml:     "- name: needs:human\n  color: e4e669\n  description: Wait for a human decision\n  from: needs-human\n",
			args:     []string{"--check"},
			wantCode: 1,
			wantLine: "RENAME needs-human -> needs:human",
		},
		{
			name:     "conflict exits 1",
			yaml:     "- name: docs\n  color: 0075ca\n  description: Existing docs label\n  from: documentation\n",
			args:     []string{"--check"},
			wantCode: 1,
			wantLine: "CONFLICT documentation -> docs",
		},
		{
			name:     "check with --prune exits 1 on unlisted and deletes nothing",
			yaml:     string(loadLabelFixture(t, "clean.yml")),
			args:     []string{"--check", "--prune"},
			wantCode: 1,
			wantLine: "PRUNE wontfix",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, api, lblAPI := labelsProject(t, "", ".github/labels.yml", []byte(tc.yaml), remote)
			args := append([]string{"labels", "sync", "-C", dir}, tc.args...)
			code, out, errb := hyp(args...)
			if code != tc.wantCode {
				t.Fatalf("code=%d, want %d; out=%q err=%q", code, tc.wantCode, out, errb)
			}
			if !strings.Contains(out, tc.wantLine) {
				t.Fatalf("output missing %q:\n%s", tc.wantLine, out)
			}
			if writes := lblAPI.writeReqs(); len(writes) != 0 {
				t.Fatalf("--check made writes: %v", writes)
			}
			wantPerms := []map[string]any{{"issues": "read", "metadata": "read"}}
			if !reflect.DeepEqual(api.perms, wantPerms) {
				t.Fatalf("--check minted perms = %v, want read-only %v", api.perms, wantPerms)
			}
		})
	}
}

func TestLabelsSyncApplyAndPruneOnlyWithApply(t *testing.T) {
	desired := []byte(`
- name: bug
  color: "d73a4a"
  description: Something isn't working
- name: enhancement
  color: "0075ca"
  description: New feature or request
- name: needs:human
  color: "e4e669"
  description: Wait for a human decision
  from: needs-human
- name: security
  color: "b60205"
  description: Security issue
`)
	remote := []labels.Label{
		{Name: "bug", Color: "d73a4a", Description: "Something isn't working"},
		{Name: "enhancement", Color: "a2eeef", Description: "Old"},
		{Name: "needs-human", Color: "e4e669", Description: "Wait for a human decision"},
		{Name: "wontfix", Color: "ffffff", Description: "Unlisted"},
	}

	t.Run("apply without prune creates, edits, renames and keeps unmanaged", func(t *testing.T) {
		dir, api, lblAPI := labelsProject(t, "", ".github/labels.yml", desired, remote)
		code, out, errb := hyp("labels", "sync", "-C", dir, "--apply")
		if code != 0 {
			t.Fatalf("code=%d, want 0; out=%q err=%q", code, out, errb)
		}
		wantWrites := []string{
			"PATCH /repos/acme/widgets/labels/needs-human",
			"PATCH /repos/acme/widgets/labels/enhancement",
			"POST /repos/acme/widgets/labels",
		}
		if got := lblAPI.writeReqs(); !reflect.DeepEqual(got, wantWrites) {
			t.Fatalf("writes = %v, want %v", got, wantWrites)
		}
		wantPerms := []map[string]any{
			{"issues": "read", "metadata": "read"},
			{"issues": "write", "metadata": "read"},
		}
		if !reflect.DeepEqual(api.perms, wantPerms) {
			t.Fatalf("perms = %v, want %v", api.perms, wantPerms)
		}
		if api.revoked != 2 {
			t.Fatalf("revoked = %d, want 2", api.revoked)
		}
	})

	t.Run("apply with prune deletes unlisted labels too", func(t *testing.T) {
		dir, _, lblAPI := labelsProject(t, "", ".github/labels.yml", desired, remote)
		code, out, errb := hyp("labels", "sync", "-C", dir, "--apply", "--prune")
		if code != 0 {
			t.Fatalf("code=%d, want 0; out=%q err=%q", code, out, errb)
		}
		wantWrites := []string{
			"PATCH /repos/acme/widgets/labels/needs-human",
			"PATCH /repos/acme/widgets/labels/enhancement",
			"POST /repos/acme/widgets/labels",
			"DELETE /repos/acme/widgets/labels/wontfix",
		}
		if got := lblAPI.writeReqs(); !reflect.DeepEqual(got, wantWrites) {
			t.Fatalf("writes = %v, want %v", got, wantWrites)
		}
	})

	t.Run("apply refuses conflict before minting write token or mutating", func(t *testing.T) {
		dir, api, lblAPI := labelsProject(t, "", ".github/labels.yml", loadLabelFixture(t, "labels.yml"), fixtureRemoteLabels(t))
		code, out, errb := hyp("labels", "sync", "-C", dir, "--apply", "--prune")
		if code != 1 {
			t.Fatalf("code=%d, want 1; out=%q err=%q", code, out, errb)
		}
		if !strings.Contains(out, "CONFLICT documentation -> docs") {
			t.Fatalf("stdout missing conflict line:\n%s", out)
		}
		if !strings.Contains(errb, "conflict") {
			t.Fatalf("stderr missing conflict reason: %q", errb)
		}
		if writes := lblAPI.writeReqs(); len(writes) != 0 {
			t.Fatalf("apply mutated despite conflict: %v", writes)
		}
		wantPerms := []map[string]any{{"issues": "read", "metadata": "read"}}
		if !reflect.DeepEqual(api.perms, wantPerms) {
			t.Fatalf("conflict should not mint write token; perms = %v", api.perms)
		}
	})

	t.Run("apply with nothing to change mints no write token", func(t *testing.T) {
		dir, api, lblAPI := labelsProject(t, "", ".github/labels.yml", loadLabelFixture(t, "clean.yml"), fixtureRemoteLabels(t))
		code, _, errb := hyp("labels", "sync", "-C", dir, "--apply")
		if code != 0 {
			t.Fatalf("code=%d, want 0; err=%q", code, errb)
		}
		if writes := lblAPI.writeReqs(); len(writes) != 0 {
			t.Fatalf("unexpected writes: %v", writes)
		}
		wantPerms := []map[string]any{{"issues": "read", "metadata": "read"}}
		if !reflect.DeepEqual(api.perms, wantPerms) {
			t.Fatalf("no-op apply should not mint write token; perms = %v", api.perms)
		}
	})
}

func TestLabelsSyncNoCredentialSkipFailClosed(t *testing.T) {
	dir, _, _ := setup(t)
	// Clear all credentials (no App ID, no board token, no config dir, gh fails).
	t.Setenv("HYPERION_APP_ID", "")
	t.Setenv("HYPERION_APP_KEY", "")
	t.Setenv(board.TokenEnv, "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	oldGh := ghToken
	ghToken = func(context.Context) (string, error) { return "", errors.New("not logged in") }
	t.Cleanup(func() { ghToken = oldGh })

	cfg := "[project]\nboard = \"acme/3\"\n\n[commands]\nverify = \"true\"\n"
	if err := os.WriteFile(filepath.Join(dir, ".hyperion.toml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	lblPath := filepath.Join(dir, ".github", "labels.yml")
	if err := os.MkdirAll(filepath.Dir(lblPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lblPath, loadLabelFixture(t, "clean.yml"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantLost string
	}{
		{"dry run exits 0", []string{"labels", "sync", "-C", dir}, 0, "not checked"},
		{"check exits 1", []string{"labels", "sync", "-C", dir, "--check"}, 1, "not checked"},
		{"apply exits 1", []string{"labels", "sync", "-C", dir, "--apply"}, 1, "not applied"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errb := hyp(tc.args...)
			if code != tc.wantCode {
				t.Fatalf("code=%d, want %d; out=%q err=%q", code, tc.wantCode, out, errb)
			}
			if !strings.HasPrefix(out, "SKIP ") {
				t.Fatalf("expected SKIP line on stdout, got %q", out)
			}
			if !strings.Contains(out, "acme/widgets") || !strings.Contains(out, tc.wantLost) {
				t.Fatalf("SKIP line does not name lost coverage (%q): %q", tc.wantLost, out)
			}
		})
	}
}

func TestLabelsSyncCustomAdapterFileAndExplicitArg(t *testing.T) {
	extra := "\n[labels]\nfile = \"config/taxonomy.yml\"\n"
	dir, _, _ := labelsProject(t, extra, "config/taxonomy.yml", loadLabelFixture(t, "clean.yml"), fixtureRemoteLabels(t))

	code, out, errb := hyp("labels", "sync", "-C", dir, "--check")
	if code != 0 {
		t.Fatalf("adapter labels.file failed: code=%d out=%q err=%q", code, out, errb)
	}
	if !strings.Contains(out, "OK bug") {
		t.Fatalf("unexpected out: %q", out)
	}

	// Explicit file positional argument overrides adapter labels.file.
	override := filepath.Join(t.TempDir(), "override.yml")
	if err := os.WriteFile(override, []byte("- name: only-here\n  color: 123456\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errb = hyp("labels", "sync", "-C", dir, "--check", override)
	if code != 1 {
		t.Fatalf("explicit file override: code=%d want 1; out=%q err=%q", code, out, errb)
	}
	if !strings.Contains(out, "CREATE only-here") {
		t.Fatalf("explicit file override out = %q", out)
	}
}

func TestLabelsSyncUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"labels"},
		{"labels", "unknown"},
		{"labels", "sync", "--check", "--apply"},
		{"labels", "sync", "a.yml", "b.yml"},
		{"labels", "sync", "-R", "not-a-repo"},
	} {
		code, _, _ := hyp(args...)
		if code != 2 {
			t.Errorf("hyp(%v) = %d, want 2", args, code)
		}
	}
}

func TestLabelsSyncUserTokenAndNoAdapterFallback(t *testing.T) {
	dir := t.TempDir()
	lblPath := filepath.Join(dir, ".github", "labels.yml")
	if err := os.MkdirAll(filepath.Dir(lblPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lblPath, loadLabelFixture(t, "clean.yml"), 0o644); err != nil {
		t.Fatal(err)
	}

	lblAPI := &fakeLabelsAPI{remote: fixtureRemoteLabels(t)}
	srv := httptest.NewServer(lblAPI)
	oldAPI, oldGh := apiBase, ghToken
	apiBase = srv.URL
	ghToken = func(context.Context) (string, error) { return "", errors.New("gh must not run") }
	t.Cleanup(func() {
		srv.Close()
		apiBase, ghToken = oldAPI, oldGh
	})
	t.Setenv("HYPERION_APP_ID", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(board.TokenEnv, fakeToken)

	code, out, errb := hyp("labels", "sync", "-C", dir, "-R", "acme/widgets", "--check")
	if code != 0 {
		t.Fatalf("code=%d, want 0; out=%q err=%q", code, out, errb)
	}
	if !strings.Contains(out, "OK bug") || !strings.Contains(out, "UNMANAGED wontfix") {
		t.Fatalf("unexpected out:\n%s", out)
	}
}
