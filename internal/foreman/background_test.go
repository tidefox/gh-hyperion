package foreman

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// The pushes and plans of the watch loop: the behaviour the Rex-driven tests of
// rex/foreman.lua check, with no Rex, on a clock that only the loop's sleeping moves.

// fakeProc runs until the test ends it, until it is waited for, or until its context ends.
type fakeProc struct {
	done   bool
	out    string
	err    error
	ctx    context.Context
	onWait func()
}

func (p *fakeProc) Done() bool { return p.done }

func (p *fakeProc) Wait() (string, error) {
	if p.onWait != nil {
		p.onWait()
	}
	p.done = true
	return p.out, p.err
}

// bgLoop is a fakeLoop whose lanes plan a push until theirs has succeeded, and whose
// background commands run until the test ends them. events is what happened, in order.
type bgLoop struct {
	*fakeLoop
	events []string
	procs  map[string]*fakeProc // by item, or "plan": the latest
	pushed map[string]bool
	always bool // a lane plans a push even after one succeeded
}

func newBgLoop(end time.Duration, items ...string) *bgLoop {
	b := &bgLoop{fakeLoop: newFakeLoop(end), procs: map[string]*fakeProc{}, pushed: map[string]bool{}}
	for _, item := range items {
		b.lanes = append(b.lanes, LoopLane{Item: item, Headless: true})
	}
	b.Plan = func(_ context.Context, item string) (Step, error) {
		b.event("tick " + item)
		if q := b.steps[item]; len(q) > 0 {
			b.steps[item] = q[1:]
			return q[0], nil
		}
		if b.pushed[item] && !b.always {
			return Step{Item: item, Action: ActNone}, nil
		}
		return Step{Item: item, Action: ActPush, Ops: []Op{hypOp("push", item)}}, nil
	}
	b.Start = func(ctx context.Context, argv []string) Proc {
		name := "plan"
		if argv[0] == "push" {
			name = argv[1]
		}
		b.event("start " + name)
		p := &fakeProc{ctx: ctx}
		p.onWait = func() {
			if !p.done {
				b.finish(name, "", ctx.Err())
			}
		}
		b.procs[name] = p
		return p
	}
	return b
}

func (b *bgLoop) event(s string) { b.events = append(b.events, s) }

func (b *bgLoop) finish(name, out string, err error) {
	p := b.procs[name]
	p.done, p.out, p.err = true, out, err
	if err == nil && name != "plan" {
		b.pushed[name] = true
	}
	b.event("end " + name)
}

// on runs f at a second of the fake clock, after a mark that opens its section of the events.
func (b *bgLoop) on(sec int, mark string, f func()) {
	b.at[sec] = func() {
		b.event("-- " + mark)
		if f != nil {
			f()
		}
	}
}

// section is the events between the mark and the next one; "" is those before the first.
func (b *bgLoop) section(mark string) string {
	var out []string
	in := mark == ""
	for _, e := range b.events {
		if strings.HasPrefix(e, "-- ") {
			if in {
				break
			}
			in = e == "-- "+mark
			continue
		}
		if in {
			out = append(out, e)
		}
	}
	return strings.Join(out, "; ")
}

func (b *bgLoop) want(t *testing.T, mark, want string) {
	t.Helper()
	if got := b.section(mark); got != want {
		t.Errorf("%q: events\n  got  %s\n  want %s", mark, got, want)
	}
}

func (b *bgLoop) wantLog(t *testing.T, sub string, n int) {
	t.Helper()
	if log := strings.Join(b.logged, "\n"); strings.Count(log, sub) != n {
		t.Errorf("want %d lines with %q:\n%s", n, sub, log)
	}
}

func TestLoopRunsTwoPushesBesideItself(t *testing.T) {
	b := newBgLoop(100*time.Second, "A", "B", "C")
	b.Claim = &Claiming{
		Now: b.Now, Log: b.Log,
		Slots: func(int) (int, string, error) { return 1, "", nil },
		Gate: func(context.Context, int) (ClaimGate, error) {
			return ClaimGate{ClaimDecision: ClaimDecision{Allow: true}}, nil
		},
		Prepare: func(context.Context) *ClaimHold { return nil },
		Claim: func(context.Context) ClaimResult {
			b.event("claim")
			return ClaimResult{Outcome: ClaimNone}
		},
	}
	b.Running = func() int { return 3 }
	b.on(30, "nothing finished", nil)
	b.on(70, "one finished", func() { b.finish("A", "", nil) })
	b.on(80, "the rest finished", func() {
		b.finish("B", "", errors.New("push: refused by the fake"))
		b.finish("C", "", errors.New("timed out after 2h5m0s"))
	})
	b.run(t)

	b.want(t, "", "tick A; start A; tick B; start B; tick C; claim")
	b.want(t, "nothing finished", "tick C") // the interval: the pushing lanes are left alone
	// The finished lane is looked at again at once, and the waiting one takes the free slot.
	b.want(t, "one finished", "end A; tick A; tick C; start C")
	b.want(t, "the rest finished", "end B; end C")
	b.wantLog(t, "A push finished", 1)
	b.wantLog(t, "B stopped: op 1 (hyp) failed: push: refused by the fake", 1)
	b.wantLog(t, "C stopped: op 1 (hyp) failed: timed out after 2h5m0s", 1)
	b.wantLog(t, "C push waits: 2 pushes already running", 1)
}

func TestLoopTickReapsAFinishedPush(t *testing.T) {
	b := newBgLoop(61*time.Second, "A")
	// The push ends in the second of the interval tick, which reaps it before it looks.
	b.on(60, "after", func() { b.finish("A", "", nil) })
	b.run(t)
	b.want(t, "after", "end A; tick A")
}

// The look right after a push never starts the next one, so a push that the plan keeps asking
// for cannot run in a tight loop.
func TestLoopDoesNotPushAgainRightAfterAPush(t *testing.T) {
	b := newBgLoop(61*time.Second, "A")
	b.always = true
	b.on(10, "finished", func() { b.finish("A", "", nil) })
	b.on(59, "interval", nil)
	b.run(t)
	b.want(t, "finished", "end A; tick A")
	b.want(t, "interval", "tick A; start A; end A") // the last push is ended by the stop
}

// A recheck that comes due while the lane's push runs plans nothing.
func TestLoopLeavesAPushingLaneAtItsRecheck(t *testing.T) {
	b := newBgLoop(30*time.Second, "A")
	b.steps["A"] = []Step{{Item: "A", Action: ActNone, RecheckSecs: 5}}
	b.on(1, "after", func() { b.startPush(context.Background(), b.lanes[0], 1, []string{"push", "A"}) })
	b.run(t)
	b.want(t, "after", "start A; end A") // ended by the stop
}

func TestLoopOnceWaitsForItsPushes(t *testing.T) {
	b := newBgLoop(time.Second, "A", "B", "C")
	b.Once = true
	b.run(t)
	b.want(t, "", "tick A; start A; tick B; start B; tick C; "+
		"end A; tick A; tick C; start C; end B; tick B; end C; tick C")
}

func TestLoopStopEndsWhatRunsBesideItAndLeavesTheLanes(t *testing.T) {
	b := newBgLoop(10*time.Second, "A")
	b.PlanArgv = []string{"plan"}
	b.run(t)
	for name, p := range b.procs {
		if !p.done || p.ctx.Err() == nil {
			t.Errorf("%s: done %v, context %v", name, p.done, p.ctx.Err())
		}
	}
	if !slices.Contains(b.events, "end A") || !slices.Contains(b.events, "end plan") {
		t.Errorf("events: %v", b.events)
	}
	b.wantLog(t, "failed", 0)
	if len(b.acts) != 0 { // no op ran on the lane: no wake, stop or close
		t.Errorf("acts: %v", b.acts)
	}
}

func TestLoopPlansBesideItselfAndClaimsWaitForThePlan(t *testing.T) {
	b := newBgLoop(250*time.Second, "A")
	b.pushed["A"] = true
	b.PlanArgv = []string{"plan"}
	free := 0
	b.Claim = &Claiming{
		Now: b.Now, Log: b.Log,
		Slots: func(int) (int, string, error) { return free, "", nil },
		Gate: func(context.Context, int) (ClaimGate, error) {
			return ClaimGate{ClaimDecision: ClaimDecision{Allow: true}}, nil
		},
		Prepare: func(context.Context) *ClaimHold { return nil },
		Claim: func(context.Context) ClaimResult {
			b.event("claim")
			free = 0
			return ClaimResult{Outcome: ClaimMade, Text: "B"}
		},
	}
	b.Running = func() int { return 1 }
	// The second tick closes a lane, which asks for a claim, while the first plan still runs.
	b.steps["A"] = []Step{{Item: "A", Action: ActNone}, {Item: "A", Action: ActClose, ClaimNext: true}}
	b.on(50, "planning", func() { free = 1 })
	b.on(130, "finished", func() {
		b.finish("plan", `{"source":"planner","called":true,"acts":[{}],"failed":0}`, nil)
	})
	b.on(190, "up to date", func() {
		b.finish("plan", `{"source":"cache","up_to_date":true}`, nil)
	})
	b.run(t)

	b.want(t, "", "tick A; start plan")
	b.want(t, "planning", "tick A; tick A") // no second plan, no claim
	b.want(t, "finished", "end plan; tick A; claim; start plan")
	b.wantLog(t, "plan: running", 1)
	b.wantLog(t, "not claiming yet: waiting for running plan to finish", 1)
	b.wantLog(t, "plan finished: planner, one call; 1 writes, 0 failed", 1)
	b.wantLog(t, "plan finished: up to date", 0) // it was never seen running
}

func TestLoopSaysWhyAPlanFailed(t *testing.T) {
	for name, c := range map[string]struct {
		out  string
		err  error
		want string
	}{
		"timeout":       {"", errors.New("timed out after 8m0s"), "plan failed: timed out after 8m0s"},
		"an error":      {"", errors.New("plan: no board\nat all"), "plan failed: plan: no board at all"},
		"failed writes": {`{"source":"planner","called":true,"reason":"r","acts":[{},{}],"failed":1}`, errors.New("exit status 1"), "plan finished: planner, one call, r; 2 writes, 1 failed"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBgLoop(61*time.Second, "A")
			b.pushed["A"] = true
			b.PlanArgv = []string{"plan"}
			b.on(5, "ended", func() { b.finish("plan", c.out, c.err) })
			b.run(t)
			b.wantLog(t, c.want, 1)
		})
	}
}

func TestLoopDryRunAsksNoPlanner(t *testing.T) {
	b := newBgLoop(time.Second, "A")
	b.Once, b.Dry = true, true
	b.PlanArgv = []string{"plan"}
	b.run(t)
	b.want(t, "", "tick A")
	b.wantLog(t, "would run: hyp plan", 1)
}

func TestBackgroundIsDoneOnlyWhenItsFunctionReturns(t *testing.T) {
	release := make(chan struct{})
	p := Background(func() (string, error) { <-release; return "out", nil })
	if p.Done() {
		t.Fatal("done while running")
	}
	close(release)
	if out, err := p.Wait(); out != "out" || err != nil || !p.Done() {
		t.Fatalf("%q %v", out, err)
	}
}
