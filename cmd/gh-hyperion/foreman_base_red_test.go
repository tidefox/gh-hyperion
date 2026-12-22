package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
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
	if s := e.tick(t, "alive", "done\n"); s.Action != foreman.ActWake {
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

// The foreman claims nothing while can-claim says the default branch is red, logs it once for
// a commit, and claims by itself once it is not.
func TestForemanHoldsClaimsWhileTheDefaultBranchIsRed(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "rex", "--autostart=false", "whoami").Run(); err != nil {
		t.Skip("no Rex server is running:", err)
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); err != nil {
		t.Fatal(err)
	}

	harness := `
local logs = {}
local claims = 0
local gates = 0
local tick_fn, probe_fn, exit_cb = nil, nil, nil

local function ok(out) return { ok = true, code = 0, stdout = out or "", stderr = "" } end

local fake_rex = {
  args = { project = "/tmp/acme", lane = "/tmp/lane.lua", hyp = "hyp", model = "claude-sonnet-5-5",
    interval = 5, plan = false, logfile = false },
  json = rex.json,
  on = function(ev, fn) if ev == "terminal.child_exited" then exit_cb = fn end end,
  session = {
    new_window = function() return { window_id = "w0", block_ids = { "b0" } } end,
    close_window = function() return true end,
  },
  layout = { block = function(t) return t end },
  every = function(sec, fn)
    if sec == 0.5 then probe_fn = fn else tick_fn = fn end
    return { cancel = function() end }
  end,
  after = function(_, fn) fn() end,
  sleep = function() end,
  stop = function() end,
  exec = function(argv)
    if argv[1] == "rex" and argv[2] == "session" then return ok('{"sessions":[{"session_id":"session:a"}]}') end
    if argv[1] == "rex" and argv[2] == "block" then return ok('{"blocks":[]}') end
    if argv[1] == "rex" and argv[2] == "do" and argv[3] == "/tmp/lane.lua" then
      claims = claims + 1
      return ok('{"item":"PVTI_3","branch":"feat/next"}')
    end
    if argv[1] == "hyp" and argv[2] == "status" then return ok("[]") end
    if argv[1] == "hyp" and argv[2] == "fetch" then return ok() end
    if argv[1] == "hyp" and argv[2] == "adapter" then return ok("adapter: ok\n") end
    if argv[1] == "hyp" and argv[2] == "foreman" and argv[3] == "can-claim" then
      local running = false
      for _, a in ipairs(argv) do
        if a == "--running" then running = true end
      end
      if running then
        return ok('{"allow":true,"claim_on_start":true,"try_claim":' .. tostring(claims == 0) .. ',"free_slots":1}')
      end
      gates = gates + 1
      if gates <= 3 then
        return ok('{"allow":false,"stopped_by":"base_red","reason":"default branch main is red at 0123456789ab: test (failure)",' ..
          '"base":{"branch":"main","sha":"0123456789abcdef","failing":["test (failure)"]}}')
      end
      return ok('{"allow":true}')
    end
    error("unexpected exec: " .. table.concat(argv, " "))
  end,
}

local env = setmetatable({
  rex = fake_rex,
  print = function(s) logs[#logs + 1] = tostring(s) end,
}, { __index = _G })

local fn, err = loadfile(rex.args.path)
if not fn then error(err, 0) end
setfenv(fn, env)
fn()

exit_cb({ block_id = "b0" })
probe_fn()
local claims_while_red = claims
for _ = 1, 4 do tick_fn() end

return { logs = logs, claims = claims, claims_while_red = claims_while_red }
`
	args := `{"path": "` + filepath.ToSlash(script) + `"}`
	out, err := exec.CommandContext(ctx, "rex", "--autostart=false", "do", "-e", harness, "--args", args, "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("rex harness failed: %v\n%s", err, out)
	}
	var res struct {
		Logs           []string `json:"logs"`
		Claims         int      `json:"claims"`
		ClaimsWhileRed int      `json:"claims_while_red"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode harness output: %v\nraw: %s", err, out)
	}
	all := strings.Join(res.Logs, "\n")
	if res.ClaimsWhileRed != 0 {
		t.Errorf("claimed %d while the default branch was red\n%s", res.ClaimsWhileRed, all)
	}
	if res.Claims != 1 {
		t.Errorf("claims = %d, want 1 once the branch is not red\n%s", res.Claims, all)
	}
	for sub, want := range map[string]int{
		"not claiming: default branch main is red at 0123456789ab: test (failure)": 1,
		"claiming nothing more":           0,
		"no longer red; claiming resumed": 1,
		"claimed:":                        1,
	} {
		if got := strings.Count(all, sub); got != want {
			t.Errorf("log count for %q = %d, want %d\n%s", sub, got, want, all)
		}
	}
}
