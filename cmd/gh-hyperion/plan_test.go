package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/planner"
)

type cmdRunner struct {
	mu    sync.Mutex
	calls int
	req   planner.Request
	reply any // string of JSON, or error
}

func (r *cmdRunner) Run(_ context.Context, q planner.Request) (json.RawMessage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.req = q
	if err, ok := r.reply.(error); ok {
		return nil, err
	}
	return json.RawMessage(r.reply.(string)), nil
}

type planEnv struct {
	s    *boardtest.Server
	sub  string
	run  *cmdRunner
	root string
}

// The queue of plan-cmd-items.json, as the model sees it: I1 is an Inbox draft, I2 and I4 are
// Ready, I3 is an Inbox draft under a gate (in its block), I5 is running.
var planAnswer = readPlannerAnswer("answer.json")

// readPlannerAnswer reads a fake planner reply from testdata/planner.
func readPlannerAnswer(file string) string {
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "planner", file))
	if err != nil {
		panic(err)
	}
	return string(b)
}

func newPlanEnv(t *testing.T, reply any, ops ...func(*boardtest.Server)) *planEnv {
	t.Helper()
	s := boardtest.New(t).On("Project", "project.json").On("Items", "plan-cmd-items.json")
	for _, op := range ops {
		op(s)
	}
	oldAPI, oldGh, oldRunner := boardAPI, ghToken, plannerRunner
	boardAPI = s.URL
	ghToken = func(context.Context) (string, error) { return "", errors.New("gh must not run") }
	r := &cmdRunner{reply: reply}
	plannerRunner = func() planner.Runner { return r }
	t.Cleanup(func() { boardAPI, ghToken, plannerRunner = oldAPI, oldGh, oldRunner })
	t.Setenv(board.TokenEnv, boardtest.Token)
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	t.Setenv("HYPERION_PLANNER_MODEL", "")
	root, sub := project(t, "[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\nbase = \"main\"\nmax_lanes = 2\n\n[commands]\nverify = \"make verify\"\n\n[gates]\nhuman = [\"risk:high\"]\n")
	commitTree(t, root, "internal/export/csv.go", "docs/guide.md", "internal/sort/sort.go")
	return &planEnv{s: s, sub: sub, run: r, root: root}
}

// commitTree makes root a repository whose main branch holds these files, so a plan can read
// what exists at project.base. project() left an empty .git there.
func commitTree(t *testing.T, root string, files ...string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	if err := os.RemoveAll(filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "Test"},
		{"config", "user.email", "acme-bot@users.noreply.github.com"}, {"add", "."},
		{"-c", "commit.gpgsign=false", "commit", "-q", "-m", "chore: start"}} {
		if _, err := lane.Git(context.Background(), root, args...); err != nil {
			t.Fatal(err)
		}
	}
}

func writeAll(s *boardtest.Server) {
	s.On("UpdateDraft", "update-draft.json").On("SetField", "plan-set-status-ready.json").
		On("SetStatus", "plan-set-status-ready.json").On("Position", "position.json")
}

func (e *planEnv) writes() []string {
	var w []string
	for _, op := range e.s.Ops() {
		switch op {
		case "UpdateDraft", "UpdateIssue", "SetField", "ClearField", "SetStatus", "Position", "AddDraft", "Convert":
			w = append(w, op)
		}
	}
	return w
}

func (e *planEnv) journal(t *testing.T, item string) []journal.Entry {
	t.Helper()
	jr, _ := journal.New("")
	es, err := jr.Read("acme-widgets", item)
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func TestPlanShapesReadiesAndOrders(t *testing.T) {
	e := newPlanEnv(t, planAnswer, writeAll)
	code, out, errb := hyp("plan", "-C", e.sub, "--json")
	if code != 0 {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	var rep planReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Source != "planner" || !rep.Called || rep.Cached || rep.Failed != 0 {
		t.Errorf("report = %+v", rep)
	}
	// Writes: the block, the size, the move, and the order. A split adds nothing.
	if got, want := e.writes(), []string{"UpdateDraft", "SetField", "SetStatus", "Position", "Position", "Position"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("writes = %v, want %v", got, want)
	}
	body, _ := e.s.Last("UpdateDraft")
	if body.Vars["draft"] != "DI_pl0001" {
		t.Errorf("UpdateDraft vars = %v", body.Vars)
	}
	spec, found, err := lane.ParseSpec(body.Vars["body"].(string))
	want := lane.Spec{Type: "feat", Paths: []string{"internal/export", "docs/export.md"}, DoneWhen: "acme export prints CSV", DependsOn: []string{"PVTI_pl0005"}}
	if err != nil || !found || !reflect.DeepEqual(spec, want) {
		t.Errorf("block = %+v, %v", spec, err)
	}
	if !strings.HasPrefix(body.Vars["body"].(string), "Export widgets as CSV.\n\n```hyperion\n") {
		t.Errorf("body = %q", body.Vars["body"])
	}
	size, _ := e.s.Last("SetField")
	if !reflect.DeepEqual(size.Vars["value"], map[string]any{"singleSelectOptionId": "opt_m"}) {
		t.Errorf("size vars = %v", size.Vars)
	}
	var moves [][2]any
	for _, r := range e.s.Requests() {
		if r.Op == "Position" {
			moves = append(moves, [2]any{r.Vars["item"], r.Vars["after"]})
		}
	}
	if want := [][2]any{{"PVTI_pl0004", nil}, {"PVTI_pl0002", "PVTI_pl0004"}, {"PVTI_pl0001", "PVTI_pl0002"}}; !reflect.DeepEqual(moves, want) {
		t.Errorf("moves = %v", moves)
	}
	// The gated item is held, not moved, and the split is only reported.
	if len(rep.Holds) != 1 || rep.Holds[0].ID != "PVTI_pl0003" || rep.Holds[0].Kind != "split" || len(rep.Holds[0].Parts) != 2 {
		t.Errorf("holds = %+v", rep.Holds)
	}
	// What the model was sent: refs, not IDs, and the schema.
	if strings.Contains(e.run.req.Prompt, "PVTI_") || string(e.run.req.Schema) != string(planner.Schema) {
		t.Error("the planner request carries board IDs, or not the schema")
	}

	// The journal: a plan entry, a shaped entry on the item, a held entry on the other.
	plan := e.journal(t, "planner")
	if len(plan) != 1 || plan[0].Kind != planner.KindPlan || plan[0].Fields["source"] != "planner" {
		t.Errorf("planner journal = %+v", plan)
	}
	if es := e.journal(t, "PVTI_pl0001"); len(es) != 1 || es[0].Kind != planner.KindShaped || es[0].Fields["size"] != "M" {
		t.Errorf("item journal = %+v", es)
	}
	if es := e.journal(t, "PVTI_pl0003"); len(es) != 1 || es[0].Kind != planner.KindHeld {
		t.Errorf("held journal = %+v", es)
	}

	// A second run makes no call and writes nothing, whatever people have done to the
	// board since: here one Ready item was dragged above another and the export draft is back
	// in Inbox, and the plan must not put either right.
	before := len(e.writes())
	nBefore := len(e.journal(t, "planner"))
	e.s.Reset("Items").On("Items", "plan-cmd-items-moved.json")
	code, out, _ = hyp("plan", "-C", e.sub)
	if code != 0 || e.run.calls != 1 || !strings.Contains(out, "plan: up to date") || len(e.writes()) != before {
		t.Errorf("second run: code %d, %d calls, %d new writes, out %q", code, e.run.calls, len(e.writes())-before, out)
	}
	if n := len(e.journal(t, "planner")); n != nBefore || len(e.journal(t, "PVTI_pl0003")) != 1 {
		t.Errorf("a run that did nothing journaled: %d entries", n)
	}
	// --force plans again, and writes.
	if code, _, _ = hyp("plan", "-C", e.sub, "--force"); code != 0 || e.run.calls != 2 || len(e.writes()) == before {
		t.Errorf("forced run: code %d, %d calls", code, e.run.calls)
	}
}

// The foreman runs hyp plan on every tick; what keeps that to one call per change of the
// queue is the cache, so a change of the queue (here a retitled item) is the one thing that
// calls the planner again, and exactly once.
func TestPlanCallsOncePerChangeOfTheQueue(t *testing.T) {
	e := newPlanEnv(t, planAnswer, writeAll)
	for i := 1; i <= 3; i++ {
		if code, out, errb := hyp("plan", "-C", e.sub); code != 0 || e.run.calls != 1 {
			t.Fatalf("run %d: code %d, %d calls, out %q, err %q", i, code, e.run.calls, out, errb)
		}
	}
	writes, entries := len(e.writes()), len(e.journal(t, "planner"))
	e.s.Reset("Items").On("Items", "plan-cmd-items-retitled.json")
	for i := 1; i <= 3; i++ {
		code, out, errb := hyp("plan", "-C", e.sub, "--json")
		if code != 0 || e.run.calls != 2 {
			t.Fatalf("after the change, run %d: code %d, %d calls, out %q, err %q", i, code, e.run.calls, out, errb)
		}
		var rep planReport
		if err := json.Unmarshal([]byte(out), &rep); err != nil {
			t.Fatal(err)
		}
		if (i == 1) != rep.Called || (i > 1) != rep.UpToDate {
			t.Errorf("run %d: called %v, up to date %v", i, rep.Called, rep.UpToDate)
		}
	}
	// The change was planned and journaled once; the runs that found nothing to do wrote nothing.
	if n := len(e.journal(t, "planner")); n != entries+1 {
		t.Errorf("planner journal has %d entries, want %d", n, entries+1)
	}
	if len(e.writes()) <= writes {
		t.Error("the changed queue was not carried out")
	}
	after := len(e.writes())
	hyp("plan", "-C", e.sub)
	if len(e.writes()) != after {
		t.Error("a run on a planned queue wrote to the board")
	}
}

func TestPlanDryRunWritesNothing(t *testing.T) {
	e := newPlanEnv(t, planAnswer) // no write is scripted: one would fail the test
	code, out, errb := hyp("plan", "-C", e.sub, "--dry-run")
	if code != 0 {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	if w := e.writes(); len(w) != 0 {
		t.Errorf("a dry run wrote %v", w)
	}
	for _, want := range []string{"would\tbody\tPVTI_pl0001", "would\tsize\tPVTI_pl0001\tM", "would\tready\tPVTI_pl0001", "would\treorder", "hold\tsplit\tPVTI_pl0003", "order\t1\tPVTI_pl0004\tUpdate the docs"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// It does cache, so the real run that follows makes no second call.
	e.s.On("UpdateDraft", "update-draft.json").On("SetField", "plan-set-status-ready.json").
		On("SetStatus", "plan-set-status-ready.json").On("Position", "position.json")
	if code, _, errb = hyp("plan", "-C", e.sub); code != 0 || e.run.calls != 1 {
		t.Errorf("real run: code %d, %d calls, err %q", code, e.run.calls, errb)
	}
	// And no plan entry was journaled by the dry run, only by the real one. A second dry run
	// after the real one is up to date.
	if es := e.journal(t, "planner"); len(es) != 1 || es[0].Kind != planner.KindPlan {
		t.Errorf("journal = %+v", es)
	}
}

func TestPlanFallsBackToPriorityThenAge(t *testing.T) {
	for name, tc := range map[string]struct {
		reply any
		why   string
	}{
		"down":        {&planner.Failure{Kind: planner.Down, Detail: "claude is not installed"}, "down"},
		"timeout":     {&planner.Failure{Kind: planner.Timeout, Detail: "slow"}, "timeout"},
		"over budget": {&planner.Failure{Kind: planner.OverBudget, Detail: "error_max_budget_usd"}, "over_budget"},
		"rejected":    {`{"order":["I4","I2","I9"],"items":[],"splits":[],"questions":[]}`, "invalid"},
		"shapes a gated item": {`{"order":["I4","I2","I1","I3"],"items":[` +
			`{"id":"I1","size":"M","type":"feat","paths":["a"],"done_when":"x","depends_on":[],"conflicts_with":[]},` +
			`{"id":"I3","size":"M","type":"feat","paths":["b"],"done_when":"x","depends_on":[],"conflicts_with":[]}],"splits":[],"questions":[]}`, "invalid"},
	} {
		e := newPlanEnv(t, tc.reply, writeAll)
		code, out, errb := hyp("plan", "-C", e.sub)
		if code != 0 {
			t.Errorf("%s: code %d, err %q", name, code, errb)
			continue
		}
		// Ready only: the P0 docs item goes ahead of the P1 sort item. Inbox is untouched.
		if got, want := e.writes(), []string{"Position", "Position"}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: writes = %v, want %v", name, got, want)
		}
		if !strings.Contains(out, "fallback to priority, then age") || !strings.Contains(out, "order\t1\tPVTI_pl0004") {
			t.Errorf("%s: output:\n%s", name, out)
		}
		es := e.journal(t, "planner")
		if len(es) != 1 || es[0].Kind != planner.KindFallback || es[0].Fields["why"] != tc.why {
			t.Errorf("%s: journal = %+v", name, es)
		}
	}
}

func TestPlanHoldsAPlanWhosePathsDoNotExist(t *testing.T) {
	e := newPlanEnv(t, readPlannerAnswer("answer-missing-dir.json"), writeAll)
	code, out, errb := hyp("plan", "-C", e.sub)
	if code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	// Nothing is shaped or moved to Ready; the Ready items are ordered as the fallback does.
	if got, want := e.writes(), []string{"Position", "Position"}; !reflect.DeepEqual(got, want) {
		t.Errorf("writes = %v, want %v", got, want)
	}
	if !strings.Contains(out, "fallback to priority, then age") || !strings.Contains(out, `the directory "src" does not exist at project.base`) {
		t.Errorf("output:\n%s", out)
	}
	es := e.journal(t, "planner")
	if len(es) != 1 || es[0].Kind != planner.KindFallback || es[0].Fields["why"] != "invalid" ||
		!strings.Contains(es[0].Fields["detail"].(string), `paths[0]: the directory "src" does not exist`) {
		t.Errorf("journal = %+v", es)
	}
}

func TestPlanFallsBackWhenTheBaseCannotBeRead(t *testing.T) {
	e := newPlanEnv(t, planAnswer, writeAll)
	if err := os.WriteFile(filepath.Join(e.root, ".hyperion.toml"), []byte(
		"[project]\nname = \"acme-widgets\"\nboard = \"acme/3\"\nbase = \"origin/main\"\nmax_lanes = 2\n\n[commands]\nverify = \"make verify\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errb := hyp("plan", "-C", e.sub)
	if code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	if !strings.Contains(errb, "cannot list origin/main") || !strings.Contains(out, "could not be read, so its paths cannot be checked") {
		t.Errorf("stderr %q, output:\n%s", errb, out)
	}
	for _, w := range e.writes() {
		if w != "Position" {
			t.Errorf("writes = %v", e.writes())
		}
	}
}

func TestPlanReportsAFailedWriteAndLeavesTheItemInInbox(t *testing.T) {
	e := newPlanEnv(t, planAnswer, func(s *boardtest.Server) {
		s.OnRaw("UpdateDraft", 502, `{"message":"Bad gateway"}`).On("SetField", "plan-set-status-ready.json").
			On("SetStatus", "plan-set-status-ready.json").On("Position", "position.json")
	})
	code, out, _ := hyp("plan", "-C", e.sub)
	if code != 1 || !strings.Contains(out, "FAILED\tbody\tPVTI_pl0001") {
		t.Errorf("code %d, out:\n%s", code, out)
	}
	for _, w := range e.writes() {
		if w == "SetStatus" || w == "SetField" {
			t.Errorf("an item whose block failed to write went on: %v", e.writes())
		}
	}
}

func TestPlanRefusesWhileAClaimHoldsTheLock(t *testing.T) {
	oldWait := lane.LockWait
	lane.LockWait = 50 * time.Millisecond
	t.Cleanup(func() { lane.LockWait = oldWait })

	e := newPlanEnv(t, planAnswer, writeAll)
	jr, _ := journal.New("")
	release, err := lane.Lock(filepath.Join(jr.Root, "acme-widgets", "claim.lock"))
	if err != nil {
		t.Skip(err)
	}
	defer release()
	code, _, errb := hyp("plan", "-C", e.sub)
	if code != 1 || !strings.Contains(errb, "another claim or plan is running") || len(e.writes()) != 0 {
		t.Errorf("code %d, err %q, writes %v", code, errb, e.writes())
	}
	// The lock is taken before the planner is asked, not after: a second run at the same
	// moment must not spend a call on a queue the first is about to plan.
	if e.run.calls != 0 {
		t.Errorf("the planner was called %d times while the lock was held", e.run.calls)
	}
	// A dry run takes no lock.
	if code, _, _ = hyp("plan", "-C", e.sub, "--dry-run"); code != 0 {
		t.Errorf("dry run: code %d", code)
	}
}

func TestPlanUsage(t *testing.T) {
	for _, args := range [][]string{{"plan", "extra"}, {"plan", "--budget-usd", "0"}, {"plan", "--timeout", "-1s"}, {"plan", "--bogus"}} {
		if code, _, _ := hyp(args...); code != 2 {
			t.Errorf("hyp %v = %d, want 2", args, code)
		}
	}
	if code, _, errb := hyp("plan", "-C", t.TempDir()); code != 1 || !strings.Contains(errb, ".hyperion.toml") {
		t.Errorf("no adapter: code %d, err %q", code, errb)
	}
	if !strings.Contains(usage, "gh-hyperion plan ") {
		t.Error("plan is not in the usage text")
	}
}
