package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/stats"
)

type fakeStatsAPI struct {
	t         *testing.T
	mu        sync.Mutex
	requests  int
	fail      bool
	mutations []string
	badPaths  []string
}

func newFakeStatsAPI(t *testing.T) *fakeStatsAPI {
	t.Helper()
	f := &fakeStatsAPI{t: t}
	srv := httptest.NewServer(f)
	oldAPI, oldGh, oldNow := apiBase, ghToken, statsNow
	apiBase = srv.URL
	ghToken = func(context.Context) (string, error) { return "", fmt.Errorf("gh must not run") }
	statsNow = func() time.Time { return time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() {
		srv.Close()
		apiBase, ghToken, statsNow = oldAPI, oldGh, oldNow
	})
	t.Setenv("HYPERION_APP_ID", "")
	t.Setenv(board.TokenEnv, boardtest.Token)
	return f
}

func (f *fakeStatsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	if r.Header.Get("Authorization") != "Bearer "+boardtest.Token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/graphql" {
		f.badPaths = append(f.badPaths, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if f.fail {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, `{"message": "Bad Gateway"}`)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if strings.Contains(req.Query, "mutation") {
		f.mutations = append(f.mutations, req.Query)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	fixture := "prs_page1.json"
	if after, _ := req.Variables["after"].(string); after == "cursor-1" {
		fixture = "prs_page2.json"
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "stats", fixture))
	if err != nil {
		f.t.Errorf("read fixture %s: %v", fixture, err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Write(data)
}

// copyTree copies src directory into dst so tests can verify no files are modified or added.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o600)
	})
	if err != nil {
		t.Fatalf("copyTree(%s -> %s): %v", src, dst, err)
	}
}

func snapshotDirFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[rel] = b
		return nil
	})
	if err != nil {
		t.Fatalf("snapshotDirFiles(%s): %v", root, err)
	}
	return out
}

func setupStatsFixtures(t *testing.T) (stateHome, configHome, cacheHome string) {
	t.Helper()
	stateHome = t.TempDir()
	configHome = t.TempDir()
	cacheHome = t.TempDir()
	copyTree(t, filepath.Join("..", "..", "testdata", "stats", "state"), filepath.Join(stateHome, "hyperion"))
	copyTree(t, filepath.Join("..", "..", "testdata", "stats", "config"), filepath.Join(configHome, "hyperion"))
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	return stateHome, configHome, cacheHome
}

func TestStatsJSONAndReadOnly(t *testing.T) {
	api := newFakeStatsAPI(t)
	stateHome, configHome, cacheHome := setupStatsFixtures(t)
	beforeState := snapshotDirFiles(t, stateHome)
	beforeConfig := snapshotDirFiles(t, configHome)

	// Point -C at a temp dir with no adapter so --project and -R are exercised cleanly.
	code, out, errb := hyp("stats", "-C", t.TempDir(), "-R", "acme/widgets", "--project", "acme-widgets", "--json")
	if code != 0 {
		t.Fatalf("code=%d, stderr=%q", code, errb)
	}
	if len(api.mutations) > 0 || len(api.badPaths) > 0 {
		t.Fatalf("unexpected writes: mutations=%v badPaths=%v", api.mutations, api.badPaths)
	}
	if api.requests != 2 {
		t.Errorf("requests = %d, want 2 paginated GraphQL queries", api.requests)
	}

	// Verify nothing was written to state, config or cache directories.
	if got := snapshotDirFiles(t, stateHome); len(got) != len(beforeState) {
		t.Errorf("state dir changed: before %d files, after %d files", len(beforeState), len(got))
	}
	if got := snapshotDirFiles(t, configHome); len(got) != len(beforeConfig) {
		t.Errorf("config dir changed: before %d files, after %d files", len(beforeConfig), len(got))
	}
	if ents, err := os.ReadDir(cacheHome); err != nil || len(ents) != 0 {
		t.Errorf("cache dir not empty: err=%v ents=%v", err, ents)
	}

	var rep stats.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("json.Unmarshal: %v\n%s", err, out)
	}
	if rep.Project != "acme-widgets" || rep.Repo != "acme/widgets" {
		t.Errorf("header = (%q, %q)", rep.Project, rep.Repo)
	}
	if rep.Merged.Total != 6 || rep.Merged.Factory != 4 || rep.Merged.Operator != 2 {
		t.Fatalf("merged = %+v", rep.Merged)
	}
	if rep.Merged.PerQuotaWeek == nil || math.Abs(*rep.Merged.PerQuotaWeek-10.0) > 1e-6 {
		t.Fatalf("per_quota_week = %v, want 10.0", rep.Merged.PerQuotaWeek)
	}
	if rep.FirstPush.Evaluated != 4 || rep.FirstPush.Green != 3 || rep.FirstPush.Pending != 1 {
		t.Fatalf("first_push = %+v", rep.FirstPush)
	}
	if rep.Rework.Requests != 3 || rep.Rework.PRsWithRework != 3 || rep.Rework.ReviewWakes != 1 {
		t.Fatalf("rework = %+v", rep.Rework)
	}
}

func TestStatsTextOutputAndResolvesAdapterAndOrigin(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	newFakeStatsAPI(t)
	setupStatsFixtures(t)

	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q", "-b", "main")
	runGit("remote", "add", "origin", "https://github.com/acme/widgets.git")
	adapterToml := `[project]
name = "acme-widgets"
board = "acme/3"

[commands]
verify = "true"
`
	if err := os.WriteFile(filepath.Join(dir, ".hyperion.toml"), []byte(adapterToml), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errb := hyp("stats", "-C", dir)
	if code != 0 {
		t.Fatalf("code=%d, stderr=%q", code, errb)
	}
	for _, want := range []string{
		"Stats: acme-widgets (acme/widgets;",
		"Merged changes: 6 total (4 factory, 2 operator: 1 lane, 1 direct;",
		"Per week of quota: 10.0 merged/quota-week",
		"Operator vs factory share:",
		"Weekly quota:   operator 22.0% (44.0% of used) vs factory 28.0% (56.0% of used)",
		"First-push green rate: 75.0% (3/4;",
		"Rework requests: 3 across 3 PRs (2 factory, 1 operator; 0.50/merged PR; 1 review wakes)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("text output missing %q:\n%s", want, out)
		}
	}
}

func TestStatsUsageAndErrors(t *testing.T) {
	api := newFakeStatsAPI(t)
	setupStatsFixtures(t)

	for _, args := range [][]string{
		{"extra"},
		{"-R", "not-a-repo"},
		{"-R", "acme/widgets", "--since", "0d"},
		{"-R", "acme/widgets", "--since", "yesterday"},
	} {
		if code, _, _ := hyp(append([]string{"stats"}, args...)...); code != 2 {
			t.Errorf("stats %v: code=%d, want 2", args, code)
		}
	}

	api.fail = true
	code, out, errb := hyp("stats", "-C", t.TempDir(), "-R", "acme/widgets", "--json")
	if code != 1 || out != "" || !strings.Contains(errb, "502") {
		t.Errorf("API error: code=%d out=%q err=%q", code, out, errb)
	}
}
