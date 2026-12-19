package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/planner"
)

const reviewerAdapter = claimAdapter + "\n[reviewer]\nmodel = \"acme-reviewer-model\"\nweekly_cap = 3\n"

type scriptedReviewer struct {
	out   string
	err   error
	calls []planner.Request
}

func (s *scriptedReviewer) Run(_ context.Context, r planner.Request) (json.RawMessage, error) {
	s.calls = append(s.calls, r)
	return json.RawMessage(s.out), s.err
}

func useReviewer(t *testing.T, r *scriptedReviewer) {
	t.Helper()
	old := reviewerRunner
	reviewerRunner = func() planner.Runner { return r }
	t.Cleanup(func() { reviewerRunner = old })
}

// reviewedLane is a claimed tier M lane (the item has no size) with one unpushed commit that
// adds internal/export/csv.go, its turn ended.
func reviewedLane(t *testing.T, adapterToml string) (*laneEnvT, string) {
	t.Helper()
	e := newLaneEnvWith(t, adapterToml)
	wt := e.info.Worktree
	if err := os.MkdirAll(filepath.Join(wt, "internal", "export"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "internal", "export", "csv.go"), []byte("package export\n\nfunc CSV() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := func(args ...string) {
		t.Helper()
		if _, err := lane.Git(context.Background(), wt, args...); err != nil {
			t.Fatal(err)
		}
	}
	g("add", ".")
	g("-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "commit", "-q", "-m", "feat(export): add csv")
	head, _ := lane.Git(context.Background(), wt, "rev-parse", "HEAD")
	e.beat(t, hook.Beat{Time: time.Now().UTC().Add(time.Minute), Event: "Stop"})
	return e, strings.TrimSpace(head)
}

func (e *laneEnvT) reviewer(t *testing.T) (reviewerResult, string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runWith([]string{"reviewer", "-C", e.root, "PVTI_claim0102"}, strings.NewReader(""), &out, &errb)
	var res reviewerResult
	if code == 0 {
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Fatalf("%v in %q", err, &out)
		}
	}
	return res, errb.String(), code
}

func journaled(e *laneEnvT, kind string) []map[string]any {
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	var out []map[string]any
	for _, en := range es {
		if en.Kind == kind {
			out = append(out, en.Fields)
		}
	}
	return out
}

func blockingAnswer() string {
	return `{"verdict":"changes","summary":"The export has no header row.",
"spec":[{"file":"internal/export/csv.go","line":3,"text":"The acceptance asks for a header row.","blocking":true}],
"standards":[],"nits":[{"file":"internal/export/csv.go","line":3,"text":"Name the function Write.","blocking":false}]}`
}

func TestReviewerBlocksWakesAndPutsFindingsInTheBrief(t *testing.T) {
	e, head := reviewedLane(t, reviewerAdapter)
	rv := &scriptedReviewer{out: blockingAnswer()}
	useReviewer(t, rv)

	// Before the review: the foreman schedules it, ahead of the push.
	if s := e.tick(t, "alive", "done\n"); s.Action != foreman.ActReviewer || opNames(s) != "hyp:reviewer" {
		t.Fatalf("tick before the review: %s %s", s.Action, opNames(s))
	}

	res, _, code := e.reviewer(t)
	if code != 0 || res.Outcome != "blocked" || res.Source != planner.SourceSameVendor || res.SHA != head {
		t.Fatalf("review = %+v, code %d", res, code)
	}
	if len(rv.calls) != 1 {
		t.Fatalf("the reviewer was called %d times", len(rv.calls))
	}
	call := rv.calls[0]
	if call.Model != "acme-reviewer-model" || call.BudgetUSD != 1 || string(call.Schema) != string(planner.ReviewSchema) {
		t.Errorf("request = model %q, budget %v", call.Model, call.BudgetUSD)
	}
	var packet planner.ReviewPacket
	if err := json.Unmarshal([]byte(call.Prompt), &packet); err != nil {
		t.Fatal(err)
	}
	if packet.Head != head || packet.DoneWhen != "acme export prints CSV" || !strings.Contains(packet.Diff, "+func CSV() {}") ||
		len(packet.Files) != 1 || packet.Files[0] != "internal/export/csv.go" || len(packet.Subjects) != 1 {
		t.Errorf("packet = %+v", packet)
	}
	if packet.Verify != "not_verified at "+head || !strings.Contains(packet.CI, "not run") || packet.NotChecked != planner.NotCheckedLine() {
		t.Errorf("packet verdicts = %q / %q / %q", packet.Verify, packet.CI, packet.NotChecked)
	}

	blocked := journaled(e, lanerec.KindReviewerBlocked)
	if len(blocked) != 1 || blocked[0]["sha"] != head || blocked[0]["round"] != float64(1) || blocked[0]["source"] != planner.SourceSameVendor || blocked[0]["harness"] != "claude" {
		t.Fatalf("journal = %+v", blocked)
	}

	// The same head is not read twice, however often the foreman asks.
	if res, _, code := e.reviewer(t); code != 0 || res.Outcome != "already" || len(rv.calls) != 1 {
		t.Errorf("second run = %+v, code %d, calls %d", res, code, len(rv.calls))
	}

	// The next tick wakes the lane, and the brief it rewrites carries the findings, fenced.
	s := e.tick(t, "alive", "done\n")
	if s.Action != foreman.ActWake || s.Kind != foreman.KindReviewerBlocked {
		t.Fatalf("tick after the review: %s %s (%s)", s.Action, s.Kind, s.Reason)
	}
	for _, o := range s.Ops {
		if o.Op != "hyp" {
			continue
		}
		if code, out, errb := hyp(o.Argv...); code != 0 {
			t.Fatalf("op %v failed: code=%d out=%q err=%q", o.Argv, code, out, errb)
		}
	}
	brief, err := os.ReadFile(e.info.Brief)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## Reviewer findings", "BLOCKING internal/export/csv.go:3  The acceptance asks for a header row.", "Name the function Write.", "The export has no header row."} {
		if !strings.Contains(string(brief), want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
}

func TestReviewerPassLetsThePushGoOn(t *testing.T) {
	e, _ := reviewedLane(t, reviewerAdapter)
	useReviewer(t, &scriptedReviewer{out: `{"verdict":"pass","summary":"Fine.","spec":[],"standards":[],"nits":[{"file":"internal/export/csv.go","line":1,"text":"A nit.","blocking":false}]}`})
	if res, _, code := e.reviewer(t); code != 0 || res.Outcome != "passed" {
		t.Fatalf("review = %+v, code %d", res, code)
	}
	if got := journaled(e, lanerec.KindReviewerPassed); len(got) != 1 {
		t.Fatalf("journal = %+v", got)
	}
	// Non-blocking findings never stop the push.
	if s := e.tick(t, "alive", "done\n"); s.Action != foreman.ActPush {
		t.Errorf("tick after a pass: %s (%s)", s.Action, s.Reason)
	}
}

func TestReviewerThatIsDownIsJournaledAndNeverPasses(t *testing.T) {
	e, head := reviewedLane(t, reviewerAdapter)
	useReviewer(t, &scriptedReviewer{err: &planner.Failure{Kind: planner.Down, Detail: "claude is not installed"}})
	res, _, code := e.reviewer(t)
	if code != 0 || res.Outcome != "skipped" || res.Why != planner.Down {
		t.Fatalf("review = %+v, code %d", res, code)
	}
	if got := journaled(e, lanerec.KindReviewerPassed); len(got) != 0 {
		t.Fatalf("a reviewer that was down passed the lane: %+v", got)
	}
	skipped := journaled(e, lanerec.KindReviewerSkipped)
	if len(skipped) != 1 || skipped[0]["sha"] != head || skipped[0]["why"] != "down" || !strings.Contains(skipped[0]["detail"].(string), "not installed") {
		t.Fatalf("journal = %+v", skipped)
	}
	// The skip is on record, and it is the one review of that head: the push goes on.
	if s := e.tick(t, "alive", "done\n"); s.Action != foreman.ActPush {
		t.Errorf("tick after a skip: %s (%s)", s.Action, s.Reason)
	}
}

func TestReviewerBadOutputIsInvalidNotAPass(t *testing.T) {
	e, _ := reviewedLane(t, reviewerAdapter)
	useReviewer(t, &scriptedReviewer{out: `{"verdict":"pass","summary":"ok","spec":[{"file":"elsewhere.go","line":1,"text":"x","blocking":true}],"standards":[],"nits":[]}`})
	res, _, code := e.reviewer(t)
	if code != 0 || res.Outcome != "skipped" || res.Why != planner.Invalid {
		t.Fatalf("review = %+v, code %d", res, code)
	}
	if got := journaled(e, lanerec.KindReviewerPassed); len(got) != 0 {
		t.Errorf("an invalid answer passed the lane: %+v", got)
	}
}

func TestReviewerStopsAtTheWeeklyCapWithoutCalling(t *testing.T) {
	e, head := reviewedLane(t, reviewerAdapter)
	rv := &scriptedReviewer{out: blockingAnswer()}
	useReviewer(t, rv)
	for i := 0; i < 3; i++ { // weekly_cap = 3
		e.jr.Append("acme-widgets", "PVTI_other", lanerec.KindReviewerPassed, map[string]any{"sha": "old"})
	}
	res, _, code := e.reviewer(t)
	if code != 0 || res.Outcome != "skipped" || res.Why != planner.SkipWeeklyCap || len(rv.calls) != 0 {
		t.Fatalf("review = %+v, code %d, calls %d", res, code, len(rv.calls))
	}
	if got := journaled(e, lanerec.KindReviewerSkipped); len(got) != 1 || got[0]["sha"] != head || got[0]["called"] != false {
		t.Errorf("journal = %+v", got)
	}
}

func TestReviewerPoolLowIsSkippedAndJournaled(t *testing.T) {
	e, _ := reviewedLane(t, reviewerAdapter)
	rv := &scriptedReviewer{out: blockingAnswer()}
	useReviewer(t, rv)
	// A claude pool with no usage reading refuses (fails closed): the pool counts as low, and
	// no reviewer is built for the other vendor.
	pools, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", "pools", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	writePoolsConfig(t, string(pools))
	res, _, code := e.reviewer(t)
	if code != 0 || res.Outcome != "skipped" || res.Why != planner.SkipPoolLow || len(rv.calls) != 0 {
		t.Fatalf("review = %+v, code %d, calls %d", res, code, len(rv.calls))
	}
}

func TestReviewerIsReadFromTheDefaultBranchNotTheWorktree(t *testing.T) {
	// Without [reviewer] on the default branch, a lane that adds it to its own adapter gets no
	// reviewer: the foreman never schedules one and the command refuses.
	e, _ := reviewedLane(t, claimAdapter)
	if err := os.WriteFile(filepath.Join(e.info.Worktree, ".hyperion.toml"), []byte(reviewerAdapter), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := e.tick(t, "alive", "done\n"); s.Action != foreman.ActPush {
		t.Errorf("tick = %s: a lane switched a reviewer on", s.Action)
	}
	useReviewer(t, &scriptedReviewer{out: blockingAnswer()})
	if _, errb, code := e.reviewer(t); code != 1 || !strings.Contains(errb, "no [reviewer] model") {
		t.Errorf("code %d, stderr %q", code, errb)
	}

	// And the other way: a lane that removes it from its own adapter is still reviewed.
	e2, _ := reviewedLane(t, reviewerAdapter)
	if err := os.WriteFile(filepath.Join(e2.info.Worktree, ".hyperion.toml"), []byte(claimAdapter), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := e2.tick(t, "alive", "done\n"); s.Action != foreman.ActReviewer {
		t.Errorf("tick = %s: a lane switched its own reviewer off", s.Action)
	}
}

func TestReviewerRunsInTheBoxAsTheAdapterNamesIt(t *testing.T) {
	// The real runner, with a fake exec: no GitHub credential reaches the model, and the
	// model is the adapter's.
	e, _ := reviewedLane(t, reviewerAdapter)
	t.Setenv("GH_TOKEN", "secret")
	t.Setenv("GITHUB_TOKEN", "secret")
	var gotEnv, gotArgs []string
	var gotDir string
	old := reviewerRunner
	reviewerRunner = func() planner.Runner {
		return planner.ClaudeRunner{Exec: func(_ context.Context, dir string, env []string, _ []byte, _ string, args ...string) ([]byte, error) {
			gotDir, gotEnv, gotArgs = dir, env, args
			return []byte(`{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":` + blockingAnswer() + `}`), nil
		}}
	}
	t.Cleanup(func() { reviewerRunner = old })
	if res, _, code := e.reviewer(t); code != 0 || res.Outcome != "blocked" {
		t.Fatalf("review = %+v, code %d", res, code)
	}
	for _, kv := range gotEnv {
		if strings.HasPrefix(kv, "GH_TOKEN=") || strings.HasPrefix(kv, "GITHUB_TOKEN=") || strings.HasPrefix(kv, "HYPERION_BOARD_TOKEN=") {
			t.Errorf("the reviewer saw %s", strings.SplitN(kv, "=", 2)[0])
		}
	}
	joined := strings.Join(gotArgs, "\x00")
	for _, want := range []string{"--tools\x00\x00--strict-mcp-config", "--no-session-persistence", "--model\x00acme-reviewer-model", "--max-budget-usd\x001"} {
		if !strings.Contains(joined, want) {
			t.Errorf("argv lacks %q", want)
		}
	}
	if strings.Contains(gotDir, e.info.Worktree) || strings.Contains(gotDir, e.root) {
		t.Errorf("the reviewer ran in the project: %s", gotDir)
	}
}
