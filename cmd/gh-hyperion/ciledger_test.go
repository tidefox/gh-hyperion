package main

import (
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/tidefox/gh-hyperion/internal/ciledger"
)

type fakeActionsAPI struct {
	t        *testing.T
	mu       sync.Mutex
	requests int
	failRuns bool
	nonGET   []string
}

func newFakeActionsAPI(t *testing.T) *fakeActionsAPI {
	t.Helper()
	f := &fakeActionsAPI{t: t}
	srv := httptest.NewServer(f)
	oldAPI, oldGh, oldNow := apiBase, ghToken, ciLedgerNow
	apiBase = srv.URL
	ghToken = func(context.Context) (string, error) { return "", fmt.Errorf("gh must not run") }
	ciLedgerNow = func() time.Time { return time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC) }
	t.Cleanup(func() {
		srv.Close()
		apiBase, ghToken, ciLedgerNow = oldAPI, oldGh, oldNow
	})
	t.Setenv("HYPERION_APP_ID", "")
	t.Setenv(board.TokenEnv, boardtest.Token)
	return f
}

func (f *fakeActionsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	if r.Method != http.MethodGet {
		f.nonGET = append(f.nonGET, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+boardtest.Token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	var fixture string
	switch r.URL.Path {
	case "/repos/acme/widgets/actions/runs":
		if f.failRuns {
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, `{"message": "Bad Gateway"}`)
			return
		}
		fixture = "runs.json"
	case "/repos/acme/widgets/actions/runs/1001/jobs":
		fixture = "run_1001_jobs.json"
	case "/repos/acme/widgets/actions/runs/1001/timing":
		fixture = "run_1001_timing.json"
	case "/repos/acme/widgets/actions/runs/1002/jobs":
		fixture = "run_1002_jobs.json"
	case "/repos/acme/widgets/actions/runs/1002/timing":
		fixture = "run_1002_timing.json"
	case "/repos/acme/widgets/actions/runs/1003/jobs":
		fixture = "run_1003_jobs.json"
	case "/repos/acme/widgets/actions/runs/1003/timing":
		fixture = "run_1003_timing.json"
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}

	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "ciledger", fixture))
	if err != nil {
		f.t.Errorf("read fixture %s: %v", fixture, err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Write(data)
}

func TestCILedgerJSONMatchesPerRunTotalsAndWritesNothing(t *testing.T) {
	api := newFakeActionsAPI(t)

	// Point every XDG directory at fresh empty directories and verify nothing is written.
	stateDir := t.TempDir()
	cacheDir := t.TempDir()
	configDir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateDir)
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("XDG_CONFIG_HOME", configDir)

	code, out, errb := hyp("ci-ledger", "-R", "acme/widgets", "--json")
	if code != 0 {
		t.Fatalf("code=%d, stderr=%q", code, errb)
	}
	if len(api.nonGET) > 0 {
		t.Fatalf("non-GET requests made: %v", api.nonGET)
	}
	for name, dir := range map[string]string{"state": stateDir, "cache": cacheDir, "config": configDir} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Errorf("ci-ledger wrote to %s dir: %v", name, entries)
		}
	}

	var l ciledger.Ledger
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		t.Fatalf("json.Unmarshal: %v\n%s", err, out)
	}
	if l.Repo != "acme/widgets" {
		t.Errorf("repo = %q, want acme/widgets", l.Repo)
	}
	// Per-run billed totals: run 1001 = 360000ms, run 1002 = 360000ms, run 1003 = 180000ms -> 900000ms = 15.0 min.
	if l.Totals.Runs != 3 || l.Totals.Jobs != 8 || l.Totals.BilledMS != 900000 {
		t.Fatalf("totals = %+v, want 3 runs / 8 jobs / 900000ms", l.Totals)
	}
	// Flakes: run 1001 job 2002 (fail, 180000) + job 2004 (rerun attempt 2, 120000) + run 1003 job 4001 (timed_out, 180000) = 480000ms = 8.0 min.
	if l.Totals.FlakeMS != 480000 || l.Totals.Reruns != 1 || l.Totals.FailedAttempts != 2 || l.Totals.SkippedJobs != 2 {
		t.Fatalf("flake/skip totals = %+v", l.Totals)
	}
	if l.Totals.ByOSMS["UBUNTU"] != 660000 || l.Totals.ByOSMS["MACOS"] != 240000 {
		t.Errorf("by_os_ms = %v, want UBUNTU=660000 MACOS=240000", l.Totals.ByOSMS)
	}
	// Projection: 15 min over 15 days in 31-day December -> 31.0 min.
	if math.Abs(l.Projection.ProjectedMinutes-31.0) > 1e-6 {
		t.Errorf("projected = %v, want 31.0", l.Projection.ProjectedMinutes)
	}

	// Verify grouped rows sum identically to per-run billed time and rerun is split by attempt (once per attempt).
	var rowBilled, rowFlake int64
	var sawAttempt1Test, sawAttempt2Test bool
	for _, r := range l.Rows {
		rowBilled += r.BilledMS
		rowFlake += r.FlakeMS
		if r.Workflow == "ci" && r.Job == "test" && r.Event == "pull_request" && r.PR != nil && *r.PR == 12 && r.Attempt != nil {
			switch *r.Attempt {
			case 1:
				sawAttempt1Test = true
				if r.BilledMS != 180000 || r.FlakeMS != 180000 || r.Jobs != 1 {
					t.Errorf("PR #12 test attempt 1 = %+v", r)
				}
			case 2:
				sawAttempt2Test = true
				if r.BilledMS != 120000 || r.FlakeMS != 120000 || r.Reruns != 1 || r.Jobs != 1 {
					t.Errorf("PR #12 test attempt 2 = %+v", r)
				}
			}
		}
	}
	if rowBilled != l.Totals.BilledMS || rowFlake != l.Totals.FlakeMS {
		t.Fatalf("row sums (%d, %d) != totals (%d, %d)", rowBilled, rowFlake, l.Totals.BilledMS, l.Totals.FlakeMS)
	}
	if !sawAttempt1Test || !sawAttempt2Test {
		t.Fatalf("expected separate rows for test attempt 1 and attempt 2: %+v", l.Rows)
	}
}

func TestCILedgerCustomGroupAndTableOutput(t *testing.T) {
	newFakeActionsAPI(t)

	// Custom --group workflow,job in JSON: pr and attempt omitted, totals preserved.
	code, out, errb := hyp("ci-ledger", "-R", "acme/widgets", "--group", "workflow,job", "--json")
	if code != 0 {
		t.Fatalf("code=%d, stderr=%q", code, errb)
	}
	var l ciledger.Ledger
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	var sum int64
	for _, r := range l.Rows {
		sum += r.BilledMS
		if r.PR != nil || r.Attempt != nil || r.Event != "" {
			t.Errorf("unexpected unrequested dimension on row: %+v", r)
		}
	}
	if sum != 900000 {
		t.Fatalf("workflow,job sum = %d, want 900000", sum)
	}

	// Human-readable table with --since 5d (includes runs on Dec 12 and Dec 14; excludes Dec 10).
	code, out, errb = hyp("ci-ledger", "-R", "acme/widgets", "--since", "5d", "--group", "workflow,event")
	if code != 0 {
		t.Fatalf("table code=%d, stderr=%q", code, errb)
	}
	for _, want := range []string{"CI ledger: acme/widgets", "WORKFLOW", "EVENT", "BILLED MIN", "FLAKE MIN", "SKIPPED", "nightly", "Total: 9.0 billed min", "Projection (2026-12):"} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q:\n%s", want, out)
		}
	}
}

func TestCILedgerResolvesOriginFromDir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	newFakeActionsAPI(t)

	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-q", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	cmd = exec.Command("git", "remote", "add", "origin", "https://github.com/acme/widgets.git")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v\n%s", err, out)
	}

	code, out, errb := hyp("ci-ledger", "-C", dir, "--json")
	if code != 0 {
		t.Fatalf("code=%d, stderr=%q", code, errb)
	}
	var l ciledger.Ledger
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if l.Repo != "acme/widgets" || l.Totals.BilledMS != 900000 {
		t.Fatalf("got repo=%q billed=%d", l.Repo, l.Totals.BilledMS)
	}
}

func TestCILedgerUsageAndErrors(t *testing.T) {
	api := newFakeActionsAPI(t)

	for _, args := range [][]string{
		{"extra"},
		{"-R", "not-a-repo"},
		{"-R", "acme/widgets", "--since", "yesterday"},
		{"-R", "acme/widgets", "--since", "0d"},
		{"-R", "acme/widgets", "--group", "workflow,bogus"},
		{"-R", "acme/widgets", "--group", "job,job"},
	} {
		if code, _, _ := hyp(append([]string{"ci-ledger"}, args...)...); code != 2 {
			t.Errorf("ci-ledger %v: code=%d, want 2", args, code)
		}
	}

	api.failRuns = true
	code, out, errb := hyp("ci-ledger", "-R", "acme/widgets", "--json")
	if code != 1 || out != "" || !strings.Contains(errb, "502") {
		t.Errorf("API error: code=%d out=%q err=%q", code, out, errb)
	}
}
