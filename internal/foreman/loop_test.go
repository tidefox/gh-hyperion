package foreman

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// fakeLoop is a Loop on a clock that only Sleep moves. at runs what the test scripts for a
// time (seconds from the start); the loop is ended at end.
type fakeLoop struct {
	*Loop
	start, now time.Time
	end        time.Duration
	at         map[int]func()

	lanes  []LoopLane
	turns  map[string]bool
	steps  map[string][]Step // by item: one per plan, then none
	fail   map[string]error  // by hyp argv[0] and last argument, joined with a space
	acts   []string
	logged []string
	ticks  []int
}

func newFakeLoop(end time.Duration) *fakeLoop {
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	f := &fakeLoop{start: start, now: start, end: end, at: map[int]func(){},
		turns: map[string]bool{}, steps: map[string][]Step{}, fail: map[string]error{}}
	sec := func() int { return int(f.now.Sub(start) / time.Second) }
	act := func(s string) { f.acts = append(f.acts, s) }
	f.Loop = &Loop{
		Interval: time.Minute, Poll: 2 * time.Second,
		Now: func() time.Time { return f.now },
		Sleep: func(_ context.Context, d time.Duration) error {
			for until := f.now.Add(d); f.now.Before(until); {
				f.now = f.now.Add(time.Second)
				if fn := f.at[sec()]; fn != nil {
					fn()
					delete(f.at, sec())
				}
			}
			if f.now.Sub(start) > f.end {
				return context.Canceled
			}
			return nil
		},
		Lanes: func(context.Context) ([]LoopLane, error) {
			f.ticks = append(f.ticks, sec())
			return f.lanes, nil
		},
		TurnRunning: func(item string) (bool, error) { return f.turns[item], nil },
		Plan: func(_ context.Context, item string) (Step, error) {
			act("plan " + item)
			if q := f.steps[item]; len(q) > 0 {
				f.steps[item] = q[1:]
				return q[0], nil
			}
			return Step{Item: item, Action: ActNone}, nil
		},
		Hyp: func(_ context.Context, argv []string) (string, error) {
			key := argv[0] + " " + argv[len(argv)-1]
			act(key)
			return "", f.fail[key]
		},
		// A push ends as soon as it starts, unless a test scripts it (background_test.go).
		Start: func(_ context.Context, argv []string) Proc {
			key := argv[0] + " " + argv[len(argv)-1]
			act(key)
			return &fakeProc{done: true, err: f.fail[key]}
		},
		Reopen:   func(_ context.Context, item, _ string, _ bool) error { act("reopen " + item); return nil },
		StopTurn: func(item string) error { act("stop " + item); return nil },
		Log:      func(s string) { f.logged = append(f.logged, s) },
	}
	return f
}

func (f *fakeLoop) run(t *testing.T) {
	t.Helper()
	if err := f.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func hypOp(argv ...string) Op { return Op{Op: "hyp", Argv: argv} }

func TestLoopTicksAtTheIntervalAndAtOnceWhenATurnEnds(t *testing.T) {
	f := newFakeLoop(2 * time.Minute)
	f.lanes = []LoopLane{{Item: "A", Headless: true}}
	f.turns["A"] = true
	f.at[9] = func() { f.turns["A"] = false }
	f.run(t)
	// 0: start; 10: the first look after the turn ended; 60 and 120: the interval, unmoved.
	if want := []int{0, 10, 60, 120}; len(f.ticks) != len(want) || f.ticks[1] != 10 || f.ticks[2] != 60 || f.ticks[3] != 120 {
		t.Fatalf("ticks at %v, want %v", f.ticks, want)
	}
}

// A woken turn may end before the next look at its lock: it must still be seen to have ended.
func TestLoopSeesATurnThatIsOverAsSoonAsItIsReopened(t *testing.T) {
	f := newFakeLoop(30 * time.Second)
	f.lanes = []LoopLane{{Item: "A", Headless: true}}
	f.steps["A"] = []Step{{Item: "A", Action: ActWake, Ops: []Op{{Op: "reopen"}}}}
	f.run(t)
	if len(f.ticks) != 2 || f.ticks[1] != 2 {
		t.Fatalf("ticks at %v, want 0 and 2", f.ticks)
	}
}

func TestLoopLooksAtOneLaneAgainAfterRecheckSeconds(t *testing.T) {
	f := newFakeLoop(50 * time.Second)
	f.lanes = []LoopLane{{Item: "A"}, {Item: "B"}}
	f.steps["A"] = []Step{{Item: "A", Action: ActNone, RecheckSecs: 20}}
	var at []int
	f.at[20] = func() { at = append(at, len(f.acts)) } // nothing before the time named
	f.at[22] = func() { at = append(at, len(f.acts)) }
	f.run(t)
	if got := strings.Join(f.acts, ","); got != "plan A,plan B,plan A" || at[0] != 2 || at[1] != 3 || len(f.ticks) != 1 {
		t.Fatalf("acts %q, counts %v, ticks %v", got, at, f.ticks)
	}
}

func TestLoopStopsALaneAtItsFirstFailedOpAndGoesOn(t *testing.T) {
	f := newFakeLoop(time.Second)
	f.Once = true
	f.lanes = []LoopLane{{Item: "A", Headless: true}, {Item: "B", Headless: true}}
	f.steps["A"] = []Step{{Item: "A", Action: ActWake, Ops: []Op{hypOp("brief", "A"), hypOp("wake-decision", "A"), {Op: "reopen"}}}}
	f.steps["B"] = []Step{{Item: "B", Action: ActClose, Ops: []Op{hypOp("board", "B"), {Op: "close_pane"}}}}
	f.fail["brief A"] = errors.New("no brief")
	f.run(t)
	if got := strings.Join(f.acts, ","); got != "plan A,brief A,plan B,board B,stop B" {
		t.Fatalf("acts %q", got)
	}
	if log := strings.Join(f.logged, "\n"); !strings.Contains(log, "A stopped: op 1 (hyp) failed: no brief") {
		t.Errorf("log:\n%s", log)
	}
}

// The risk: a plan that gets the foreman to merge, to run what is not listed, or to spend a
// wake on a lane it cannot type into.
func TestLoopRefusesAMergeAnUnlistedCommandAndAPaneOp(t *testing.T) {
	for name, ops := range map[string][]Op{
		"merge":    {hypOp("board", "Merge", "A")},
		"unlisted": {hypOp("claim", "A")},
		"pane op":  {hypOp("wake-decision", "A"), {Op: "send", Text: "status?"}},
		"unknown":  {{Op: "shell"}},
	} {
		f := newFakeLoop(time.Second)
		f.Once = true
		f.lanes = []LoopLane{{Item: "A", Headless: true}}
		f.steps["A"] = []Step{{Item: "A", Action: ActWake, Ops: append(ops, hypOp("brief", "A"))}}
		f.run(t)
		if got := strings.Join(f.acts, ","); got != "plan A" {
			t.Errorf("%s: acts %q", name, got)
		}
	}
}

func TestLoopLeavesAPaneLaneAndADryRunRunsNothing(t *testing.T) {
	f := newFakeLoop(2 * time.Minute)
	f.lanes = []LoopLane{{Item: "P", Pane: true}, {Item: "A", Headless: true}}
	f.Dry = true
	f.steps["A"] = []Step{{Item: "A", Action: ActWake, Ops: []Op{hypOp("brief", "A"), {Op: "reopen"}, {Op: "close_pane"}}}}
	f.run(t)
	if got := strings.Join(f.acts, ","); got != "plan A,plan A,plan A" {
		t.Fatalf("acts %q", got)
	}
	log := strings.Join(f.logged, "\n")
	if strings.Count(log, "P a pane lane") != 1 || !strings.Contains(log, "op 2: reopen") {
		t.Errorf("log:\n%s", log)
	}
}

// What follows a push is for the next plan: it is made at once, and pushes nothing more.
func TestLoopPlansAgainAfterAPushAndPushesOnce(t *testing.T) {
	f := newFakeLoop(time.Second)
	f.Once = true
	f.lanes = []LoopLane{{Item: "A", Headless: true}}
	push := Step{Item: "A", Action: ActPush, Ops: []Op{hypOp("push", "A"), hypOp("brief", "A")}}
	f.steps["A"] = []Step{push, push}
	f.run(t)
	if got := strings.Join(f.acts, ","); got != "plan A,push A,plan A" {
		t.Fatalf("acts %q", got)
	}
}

func TestLoopInterruptRunsNoFurtherOp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := newFakeLoop(time.Minute)
	f.lanes = []LoopLane{{Item: "A", Headless: true}, {Item: "B", Headless: true}}
	f.steps["A"] = []Step{{Item: "A", Action: ActClose, Ops: []Op{hypOp("board", "A"), {Op: "close_pane"}}}}
	f.Hyp = func(context.Context, []string) (string, error) { cancel(); return "", nil }
	f.Sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	if err := f.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.acts, ","); got != "plan A" {
		t.Fatalf("acts %q", got)
	}
}

func TestASecondForemanIsRefusedNamingTheFirst(t *testing.T) {
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	if _, running, err := RunningForeman(jr, "acme-widgets"); err != nil || running {
		t.Fatal("no foreman yet:", running, err)
	}
	release, err := HoldRun(jr, "acme-widgets", RunInfo{PID: 4242, Since: since, Dir: "/src/acme-widgets"})
	if err != nil {
		t.Fatal(err)
	}
	info, running, err := RunningForeman(jr, "acme-widgets")
	if err != nil || !running || info.PID != 4242 || !info.Since.Equal(since) {
		t.Fatalf("running: %+v %v %v", info, running, err)
	}
	if _, err := HoldRun(jr, "acme-widgets", RunInfo{PID: 1}); err == nil || !strings.Contains(err.Error(), "pid 4242") {
		t.Fatalf("second: %v", err)
	}
	release()
	if _, running, _ := RunningForeman(jr, "acme-widgets"); running {
		t.Fatal("still running after release")
	}
	release, err = HoldRun(jr, "acme-widgets", RunInfo{PID: 1})
	if err != nil {
		t.Fatal(err)
	}
	release()
}
