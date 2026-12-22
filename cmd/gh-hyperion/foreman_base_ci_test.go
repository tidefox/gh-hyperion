package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
)

// baseCIFake answers the query for the base branch's checks and passes every other request to
// the fake GitHub the test already has.
type baseCIFake struct {
	checks  []string // none: nothing has reported on the head commit
	fail    bool
	queries int
	ref     string // the branch last asked for
}

func newBaseCIFake(t *testing.T) *baseCIFake {
	t.Helper()
	next, err := url.Parse(apiBase)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(next)
	f := &baseCIFake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		if r.URL.Path != "/graphql" || !strings.Contains(string(body), "query BaseBranchChecks(") {
			proxy.ServeHTTP(w, r)
			return
		}
		var req struct{ Variables struct{ Ref string } }
		json.Unmarshal(body, &req)
		f.queries++
		f.ref = req.Variables.Ref
		if f.fail {
			w.WriteHeader(502)
			fmt.Fprint(w, `{"message": "Bad Gateway"}`)
			return
		}
		rollup := "null"
		if len(f.checks) > 0 {
			rollup = fmt.Sprintf(`{"contexts": {"pageInfo": {"hasNextPage": false}, "nodes": [%s]}}`, strings.Join(f.checks, ","))
		}
		fmt.Fprintf(w, `{"data": {"repository": {"defaultBranchRef": {"name": "main", "target": {"oid": %q, "statusCheckRollup": %s}}}}}`, baseSHA, rollup)
	}))
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { srv.Close(); apiBase = old })
	return f
}

// The foreman's status call records the base branch's CI in the snapshot.
func TestStatusSnapshotRecordsTheBaseBranchCI(t *testing.T) {
	e := newNextEnv(t)
	f := newBaseCIFake(t)
	now := e.now
	clock = func() time.Time { return now }

	tick := func() (foreman.SnapshotBaseCI, string) {
		t.Helper()
		code, _, errb := hyp("status", "-C", e.root, "--no-checks", "--json", "--snapshot")
		if code != 0 {
			t.Fatalf("status --snapshot: code %d, stderr %q", code, errb)
		}
		s := readSnapshotFile(t, e)
		if s.BaseCI == nil {
			t.Fatalf("snapshot has no base CI (stderr %q)", errb)
		}
		return *s.BaseCI, errb
	}

	for _, c := range []struct {
		verdict string
		checks  []string
	}{
		{"passing", []string{baseGreen}},
		{"failing", []string{baseRedRun, basePending}},
		{"pending", []string{baseGreen, basePending}},
		{"unknown", nil},
	} {
		f.checks = c.checks
		got, _ := tick()
		if got.Verdict != c.verdict || got.SHA != baseSHA || got.Branch != "main" || !got.Seen.Equal(now) {
			t.Errorf("%s: base CI = %+v", c.verdict, got)
		}
		now = now.Add(time.Minute)
	}
	if f.ref != "refs/heads/main" {
		t.Errorf("asked for %q", f.ref)
	}

	f.checks = []string{baseGreen}
	first, _ := tick()
	seen, reads := now, f.queries
	now = now.Add(30 * time.Second)
	f.checks = []string{baseRedRun}
	if got, _ := tick(); f.queries != reads || got.Verdict != first.Verdict || !got.Seen.Equal(seen) {
		t.Errorf("within a minute: %+v, %d reads, want %d", got, f.queries, reads)
	}

	now = now.Add(time.Minute)
	f.fail = true
	got, errb := tick()
	if got.Verdict != "passing" || got.SHA != baseSHA || !got.Seen.Equal(seen) {
		t.Errorf("after a failed read: %+v", got)
	}
	if !strings.Contains(errb, "status: warning: base branch checks:") {
		t.Errorf("stderr = %q", errb)
	}
}

// Only the snapshot needs the read: a dry run of the foreman makes none.
func TestStatusWithoutSnapshotDoesNotReadTheBaseBranchCI(t *testing.T) {
	e := newNextEnv(t)
	f := newBaseCIFake(t)
	if code, _, errb := hyp("status", "-C", e.root, "--no-checks", "--json"); code != 0 {
		t.Fatalf("status: code %d, stderr %q", code, errb)
	}
	if f.queries != 0 {
		t.Errorf("read the base branch %d times", f.queries)
	}
}
