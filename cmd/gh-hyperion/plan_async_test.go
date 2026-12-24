package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/planner"
)

type blockingRunner struct {
	started chan struct{}
	release chan struct{}
	reply   string
	calls   int
}

func (b *blockingRunner) Run(ctx context.Context, _ planner.Request) (json.RawMessage, error) {
	b.calls++
	select {
	case <-b.started:
	default:
		close(b.started)
	}
	select {
	case <-b.release:
		return json.RawMessage(b.reply), nil
	case <-ctx.Done():
		return nil, &planner.Failure{Kind: planner.Timeout, Detail: ctx.Err().Error()}
	}
}

// TestPlanHoldsClaimLockAgainstConcurrentClaimAndPlan verifies that while a slow planner is
// running inside hyp plan, neither a concurrent hyp claim nor a second hyp plan can run
// beside it; once it finishes, the lock is released and the next run sees the queue up to date.
func TestPlanHoldsClaimLockAgainstConcurrentClaimAndPlan(t *testing.T) {
	oldWait := lane.LockWait
	lane.LockWait = 50 * time.Millisecond
	t.Cleanup(func() { lane.LockWait = oldWait })

	e := newPlanEnv(t, planAnswer, writeAll)
	trustRepo(t, e.root) // for the claim below
	br := &blockingRunner{
		started: make(chan struct{}),
		release: make(chan struct{}),
		reply:   planAnswer,
	}
	plannerRunner = func() planner.Runner { return br }

	type result struct {
		rep planReport
		err error
	}
	done := make(chan result, 1)
	go func() {
		var errb bytes.Buffer
		rep, err := doPlan(context.Background(), planOpts{dir: e.sub, budget: 1, timeout: 30 * time.Second}, &errb)
		done <- result{rep, err}
	}()

	select {
	case <-br.started:
	case <-time.After(5 * time.Second):
		t.Fatal("planner did not start")
	}

	// A concurrent hyp plan refuses on claim.lock after the wait limit without calling the planner again.
	code, _, errb := hyp("plan", "-C", e.sub)
	if code != 1 || !strings.Contains(errb, "another claim or plan is running") {
		t.Errorf("concurrent plan: code %d, err %q", code, errb)
	}
	// A concurrent hyp claim also refuses on claim.lock after the wait limit.
	code, _, errb = hyp("claim", "-C", e.sub, "--model", "test-model")
	if code != 1 || !strings.Contains(errb, "another claim or plan is running") {
		t.Errorf("concurrent claim: code %d, err %q", code, errb)
	}

	close(br.release)
	res := <-done
	if res.err != nil {
		t.Fatalf("first plan failed: %v", res.err)
	}
	if !res.rep.Called || res.rep.Failed != 0 || br.calls != 1 {
		t.Fatalf("report = %+v, calls = %d", res.rep, br.calls)
	}

	// After it finishes, the lock is free and a follow-up plan sees the queue up to date.
	code, out, errb := hyp("plan", "-C", e.sub, "--json")
	if code != 0 {
		t.Fatalf("follow-up plan: code %d, out %q, err %q", code, out, errb)
	}
	var rep planReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.UpToDate || rep.Called || br.calls != 1 {
		t.Fatalf("follow-up plan should be up to date with no second call: %+v (calls=%d)", rep, br.calls)
	}
}

// TestPlanCancelDoesNotCacheFailure verifies that cancelling hyp plan (as SIGTERM does when a
// background plan process is stopped) aborts without writing a fallback or poisoning the cache.
func TestPlanCancelDoesNotCacheFailure(t *testing.T) {
	e := newPlanEnv(t, planAnswer, writeAll)
	br := &blockingRunner{
		started: make(chan struct{}),
		release: make(chan struct{}),
		reply:   planAnswer,
	}
	plannerRunner = func() planner.Runner { return br }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		var errb bytes.Buffer
		_, err := doPlan(ctx, planOpts{dir: e.sub, budget: 1, timeout: 30 * time.Second}, &errb)
		done <- err
	}()

	select {
	case <-br.started:
	case <-time.After(5 * time.Second):
		t.Fatal("planner did not start")
	}
	cancel()

	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("doPlan after cancel = %v, want context.Canceled", err)
	}
	if w := e.writes(); len(w) != 0 {
		t.Fatalf("cancelled plan wrote to the board: %v", w)
	}
	if es := e.journal(t, planner.PlannerItem); len(es) != 0 {
		t.Fatalf("cancelled plan journaled fallback: %+v", es)
	}

	// The next run must call the planner rather than hitting a cached failure.
	plannerRunner = func() planner.Runner { return e.run }
	code, out, errb := hyp("plan", "-C", e.sub, "--json")
	if code != 0 {
		t.Fatalf("next plan failed: code %d, out %q, err %q", code, out, errb)
	}
	var rep planReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Called || rep.Source != "planner" || e.run.calls != 1 {
		t.Fatalf("next plan = %+v, calls = %d", rep, e.run.calls)
	}
}
