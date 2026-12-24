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
	"sync"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
)

const (
	baseSHA = "0123456789abcdef0123456789abcdef01234567"

	baseGreen   = `{"__typename": "CheckRun", "name": "test", "status": "COMPLETED", "conclusion": "SUCCESS", "startedAt": "2026-12-22T09:00:00Z"}`
	baseRedRun  = `{"__typename": "CheckRun", "name": "test", "status": "COMPLETED", "conclusion": "FAILURE", "startedAt": "2026-12-22T09:00:00Z"}`
	basePending = `{"__typename": "CheckRun", "name": "lint", "status": "IN_PROGRESS", "conclusion": null, "startedAt": "2026-12-22T09:00:00Z"}`
	baseBadStat = `{"__typename": "StatusContext", "context": "ci/build", "state": "ERROR", "createdAt": "2026-12-22T09:00:00Z"}`
)

// baseFake answers the query for the default branch's checks and passes every other request to
// the fake GitHub the test already has.
type baseFake struct {
	mu      sync.Mutex
	pages   [][]string // the checks, a page each; none: nothing has reported on the head commit
	fail    bool
	queries int
}

func newBaseFake(t *testing.T) *baseFake {
	t.Helper()
	next, err := url.Parse(apiBase)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(next)
	f := &baseFake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		if r.URL.Path != "/graphql" || !strings.Contains(string(body), "query DefaultBranchChecks(") {
			proxy.ServeHTTP(w, r)
			return
		}
		var req struct {
			Variables struct {
				Owner, Name string
				After       *string
			}
		}
		json.Unmarshal(body, &req)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.queries++
		if f.fail || req.Variables.Owner != "acme" || req.Variables.Name != "widgets" {
			w.WriteHeader(502)
			fmt.Fprint(w, `{"message": "Bad Gateway"}`)
			return
		}
		rollup := "null"
		if len(f.pages) > 0 {
			page := 0
			if req.Variables.After != nil {
				fmt.Sscanf(*req.Variables.After, "p%d", &page)
			}
			rollup = fmt.Sprintf(`{"contexts": {"pageInfo": {"hasNextPage": %t, "endCursor": "p%d"}, "nodes": [%s]}}`,
				page+1 < len(f.pages), page+1, strings.Join(f.pages[page], ","))
		}
		fmt.Fprintf(w, `{"data": {"repository": {"defaultBranchRef": {"name": "main", "target": {"oid": %q, "statusCheckRollup": %s}}}}}`, baseSHA, rollup)
	}))
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { srv.Close(); apiBase = old })
	return f
}

func (f *baseFake) set(checks ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages = nil
	if len(checks) > 0 {
		f.pages = [][]string{checks}
	}
}

func (f *baseFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.queries
}

func canClaimBase(t *testing.T, root string, extra ...string) claimGateDecision {
	t.Helper()
	code, out, errb := hyp(append([]string{"foreman", "can-claim", "-C", root, "--json"}, extra...)...)
	if code != 0 {
		t.Fatalf("can-claim: code %d, err %q", code, errb)
	}
	var d claimGateDecision
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	return d
}

func TestCanClaimHoldsWhileTheDefaultBranchIsRed(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	f := newBaseFake(t)

	for name, checks := range map[string][]string{
		"no checks": nil,
		"pending":   {baseGreen, basePending},
		"green":     {baseGreen},
	} {
		f.set(checks...)
		if d := canClaimBase(t, e.root); !d.Allow || d.Base != nil || d.BaseError != "" {
			t.Errorf("%s holds a claim: %+v", name, d)
		}
	}

	// A failed check beside a pending one is already red, and so is a failed commit status on
	// a later page.
	f.mu.Lock()
	f.pages = [][]string{{baseRedRun, basePending}, {baseBadStat}}
	f.mu.Unlock()
	d := canClaimBase(t, e.root)
	if d.Allow || d.StoppedBy != stopBaseRed || d.Base == nil {
		t.Fatalf("red does not hold the claim: %+v", d)
	}
	if d.Base.Branch != "main" || d.Base.SHA != baseSHA || strings.Join(d.Base.Failing, ", ") != "test (failure), ci/build (error)" {
		t.Errorf("base = %+v", d.Base)
	}
	want := "default branch main is red at 0123456789ab: test (failure), ci/build (error)"
	if d.Reason != want {
		t.Errorf("reason = %q, want %q", d.Reason, want)
	}
	if code, out, _ := hyp("foreman", "can-claim", "-C", e.root); code != 0 || out != "stop: "+want+"\n" {
		t.Errorf("plain can-claim: code %d, out %q", code, out)
	}

	f.set(baseGreen)
	if d := canClaimBase(t, e.root); !d.Allow {
		t.Errorf("green still holds the claim: %+v", d)
	}
}

// The check is made just before a claim, not for the claim loop's question about free slots,
// and not while another gate already holds claims.
func TestCanClaimReadsTheDefaultBranchOnlyBeforeAClaim(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	f := newBaseFake(t)
	f.set(baseRedRun)

	canClaimBase(t, e.root, "--running", "0")
	if d := canClaimBase(t, e.root, "--claims", "1", "--max-claims", "1"); d.StoppedBy != foreman.StopMaxClaims {
		t.Errorf("max claims: %+v", d)
	}
	if code, _, errb := hyp("foreman", "pause", "-C", e.root); code != 0 {
		t.Fatalf("pause: %q", errb)
	}
	if d := canClaimBase(t, e.root); d.StoppedBy != foreman.StopPaused {
		t.Errorf("paused: %+v", d)
	}
	if n := f.count(); n != 0 {
		t.Errorf("read the default branch %d times", n)
	}
}

// Only a red verdict holds claims: a read that fails says so and holds nothing, like a fetch
// that fails.
func TestCanClaimGoesOnWhenTheDefaultBranchCannotBeRead(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	f := newBaseFake(t)
	f.fail = true
	d := canClaimBase(t, e.root)
	if !d.Allow || d.Base != nil || !strings.Contains(d.BaseError, "502") {
		t.Fatalf("unreadable default branch: %+v", d)
	}
}

func TestAnOperatorClaimsByHandWhileTheDefaultBranchIsRed(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	f := newBaseFake(t)
	f.set(baseRedRun)
	if code, _, errb := hyp("claim", "-C", e.root); code != 0 {
		t.Fatalf("claim by hand: code %d, stderr %q", code, errb)
	}
}

func TestARunningLaneGoesOnWhileTheDefaultBranchIsRed(t *testing.T) {
	e := newLaneEnv(t)
	now := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })
	f := newBaseFake(t)
	f.set(baseRedRun)

	e.pushed(t, e.commit(t), 7)
	e.beat(t, hook.Beat{Event: "Stop", Time: now})
	if s := e.tick(t, "done\n"); s.Action != foreman.ActWake {
		t.Fatalf("the lane is not woken: %+v", s)
	}
}

func TestStatusShowsThatClaimsWaitForTheDefaultBranch(t *testing.T) {
	e := newLaneEnv(t)
	f := newBaseFake(t)
	f.set(baseRedRun)
	const line = "foreman: claims wait: default branch main is red at 0123456789ab: test (failure) (running lanes go on)"

	code, out, errb := hyp("status", "-C", e.root)
	if code != 0 || !strings.Contains(out, line) {
		t.Fatalf("status: code %d, out %q, err %q", code, out, errb)
	}
	before := f.count()
	if code, out, _ := hyp("status", "-C", e.root, "--no-checks"); code != 0 || strings.Contains(out, "claims wait") || f.count() != before {
		t.Errorf("status --no-checks reads the default branch: code %d, out %q", code, out)
	}
	f.set(baseGreen)
	if code, out, _ := hyp("status", "-C", e.root); code != 0 || strings.Contains(out, "claims wait") {
		t.Errorf("status on a green branch: code %d, out %q", code, out)
	}
	f.fail = true
	if code, out, errb := hyp("status", "-C", e.root); code != 0 || strings.Contains(out, "claims wait") || !strings.Contains(errb, "status: default branch checks:") {
		t.Errorf("status with an unreadable branch: code %d, out %q, err %q", code, out, errb)
	}
}

func TestBriefShowsThatClaimsWaitForTheDefaultBranch(t *testing.T) {
	e := newNextEnv(t)
	f := newBaseFake(t)
	f.set(baseRedRun)

	_, b := e.brief("--json", "--peek")
	if len(b.Attention) != 1 || b.Attention[0].Kind != "default-branch" || b.Attention[0].Why != "default branch main is red at 0123456789ab: test (failure)" {
		t.Fatalf("needs_you = %+v", b.Attention)
	}
	if text, _ := e.brief("--peek"); !strings.Contains(text, "claims wait for the default branch") || !strings.Contains(text, "test (failure)") {
		t.Errorf("brief text:\n%s", text)
	}
	f.set(baseGreen)
	if _, b := e.brief("--json", "--peek"); len(b.Attention) != 0 {
		t.Errorf("needs_you on a green branch = %+v", b.Attention)
	}
	f.fail = true
	if _, b := e.brief("--json", "--peek"); !strings.Contains(strings.Join(b.Errors, "\n"), "default branch checks:") {
		t.Errorf("errors with an unreadable branch = %v", b.Errors)
	}
}
