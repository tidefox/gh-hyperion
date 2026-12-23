package foreman

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// The watch loop of `hyp foreman run`. It decides nothing: Plan does, and the loop carries the
// ops out in order, as rex/foreman.lua does. It has no clock, board or process of its own, so
// that it can be tested with no wait.

// LoopLane is a lane this host runs.
type LoopLane struct {
	Item, Ref string
	Headless  bool // its turn lock says whether it runs
	Pane      bool // it lives in a terminal pane, which this loop does not have: logged and left
}

// Loop is one foreman run. Every func must be set.
type Loop struct {
	Interval time.Duration // between ticks
	Poll     time.Duration // between looks at the turn locks
	Once     bool
	Dry      bool // log what would run and run nothing

	Now   func() time.Time
	Sleep func(context.Context, time.Duration) error // returns an error when ctx ends

	Lanes       func(context.Context) ([]LoopLane, error)
	TurnRunning func(item string) (bool, error)
	Plan        func(ctx context.Context, item string) (Step, error)
	Hyp         func(ctx context.Context, argv []string) (stdout string, err error)
	Reopen      func(ctx context.Context, item, prompt string, fresh bool) error
	StopTurn    func(item string) error
	Log         func(line string)

	// Start runs a hyp command beside the loop: a push, and the plan.
	Start func(ctx context.Context, argv []string) Proc
	// PlanArgv is the `hyp plan` started after each tick's looks, one at a time; none when empty.
	PlanArgv []string

	// Claim, when set, fills the free slots after each tick's looks. Running is then the lanes
	// on the board as the last Lanes read them, this host's or not.
	Claim   *Claiming
	Running func() int

	running  map[string]bool // by headless item: its turn lock was held at the last look
	rechecks map[string]recheck
	left     map[string]bool // pane lanes already logged
	closed   int             // lanes closed in this tick, which have left their slots already

	pushes   map[string]runningPush // by item: a lane whose push runs is left alone
	waiting  map[string]LoopLane    // by item: its push found no free slot
	waitSaid map[string]bool        // by item: that wait has been logged

	plan                   Proc // the plan that runs, if one does
	planSaid, planHeldSaid bool // logged: that it runs, and that a claim waits for it
}

// ErrSkipTick is Lanes saying that the tick cannot be made and that it has logged why.
var ErrSkipTick = errors.New("tick skipped")

type recheck struct {
	at   time.Time
	lane LoopLane
}

// loopAllowed are the only hyp commands run from a plan; anything else is refused, as is
// anything naming a merge. The plan comes from Plan, but the loop does not take its word.
var loopAllowed = map[string]bool{
	"brief": true, "wake-decision": true, "needs-you": true, "in-review": true,
	"board": true, "lane": true, "push": true, "rebase": true, "automerge": true, "reviewer": true,
}

func opAllowed(op Op) error {
	if op.Op != "hyp" {
		return nil
	}
	if len(op.Argv) == 0 || !loopAllowed[op.Argv[0]] {
		return fmt.Errorf("not a command the foreman runs: %q", strings.Join(op.Argv, " "))
	}
	for _, a := range op.Argv {
		if strings.EqualFold(a, "merge") {
			return errors.New("the foreman never merges")
		}
	}
	return nil
}

// Run ticks now and then every Interval until ctx ends (or once). It also ticks as soon as a
// headless lane's turn ends, looks at one lane again when its plan names a time, and at a
// pushed lane as soon as its push ends. Only a first tick that cannot read the lanes is an
// error. When it returns, what it started beside itself has ended.
func (l *Loop) Run(ctx context.Context) error {
	l.running, l.rechecks, l.left = map[string]bool{}, map[string]recheck{}, map[string]bool{}
	l.pushes, l.waiting, l.waitSaid = map[string]runningPush{}, map[string]LoopLane{}, map[string]bool{}
	l.plan = nil
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		l.stopBackground()
	}()
	if err := l.tick(ctx); err != nil && ctx.Err() == nil {
		return fmt.Errorf("cannot read the lanes: %w", err)
	}
	if l.Once {
		l.drain(ctx)
		return nil
	}
	next := l.Now().Add(l.Interval)
	for ctx.Err() == nil {
		now := l.Now()
		wake := next
		for _, r := range l.rechecks {
			if r.at.Before(wake) {
				wake = r.at
			}
		}
		if (len(l.running) > 0 || len(l.pushes) > 0) && now.Add(l.Poll).Before(wake) {
			wake = now.Add(l.Poll)
		}
		if err := l.Sleep(ctx, wake.Sub(now)); err != nil {
			return nil
		}
		ended := l.turnEnded()
		if due := !l.Now().Before(next); due || ended {
			if err := l.tick(ctx); err != nil && ctx.Err() == nil {
				l.Log("status failed: " + err.Error())
			}
			if due {
				if next = next.Add(l.Interval); !next.After(l.Now()) {
					next = l.Now().Add(l.Interval)
				}
			}
		}
		if done, ended := l.reapPushes(ctx); ended > 0 {
			l.afterPushes(ctx, done)
		}
		l.lookAgain(ctx)
	}
	return nil
}

// turnEnded looks at every headless lane's turn lock and says whether one was let go.
func (l *Loop) turnEnded() bool {
	ended := false
	for item, was := range l.running {
		is, err := l.TurnRunning(item)
		if err != nil {
			l.Log(item + " cannot look at its turn lock: " + err.Error())
			continue
		}
		ended = ended || was && !is
		l.running[item] = is
	}
	return ended
}

func (l *Loop) tick(ctx context.Context) error {
	lanes, err := l.Lanes(ctx)
	if errors.Is(err, ErrSkipTick) {
		return nil
	}
	if err != nil {
		return err
	}
	l.closed = 0
	running := map[string]bool{}
	for _, lane := range lanes {
		if lane.Headless {
			running[lane.Item] = l.running[lane.Item]
		}
	}
	l.running = running
	l.reapPushes(ctx)                 // a finished push frees its slot, and its lane is looked at below
	l.waiting = map[string]LoopLane{} // the looks note again which lanes still wait
	for _, lane := range lanes {
		if ctx.Err() != nil {
			break
		}
		l.look(ctx, lane, false)
	}
	planning := l.pollPlan(ctx)
	if l.Claim != nil && ctx.Err() == nil {
		// A plan holds the claim lock until its writes are done.
		if !planning {
			l.Claim.Fill(ctx, l.Running()-l.closed)
		} else if l.Claim.Wait(ctx) && !l.planHeldSaid {
			l.planHeldSaid = true
			l.Log("not claiming yet: waiting for running plan to finish")
		}
	}
	if !planning && ctx.Err() == nil {
		l.startPlan(ctx)
	}
	return nil
}

// lookAgain looks at the lanes whose recheck time has come.
func (l *Loop) lookAgain(ctx context.Context) {
	var due []string
	for item, r := range l.rechecks {
		if !r.at.After(l.Now()) {
			due = append(due, item)
		}
	}
	sort.Strings(due)
	for _, item := range due {
		if ctx.Err() != nil {
			return
		}
		lane := l.rechecks[item].lane
		delete(l.rechecks, item)
		l.look(ctx, lane, false)
	}
}

// look plans one lane and carries the plan out. Nothing that goes wrong here reaches another
// lane. A lane whose push runs is left alone, so that no second act is planned for it.
// followUp is the look right after a push, which starts no other.
func (l *Loop) look(ctx context.Context, lane LoopLane, followUp bool) {
	defer func() {
		if p := recover(); p != nil {
			l.Log(fmt.Sprintf("%s stopped: %v", lane.Item, p))
		}
	}()
	if _, pushing := l.pushes[lane.Item]; pushing {
		return
	}
	delete(l.waiting, lane.Item) // set again if this look finds no free slot
	if lane.Pane {
		if !l.left[lane.Item] {
			l.left[lane.Item] = true
			l.Log(lane.Item + " a pane lane: hyp foreman run watches no pane, so it is left")
		}
		return
	}
	if lane.Headless {
		// Looked at before the plan: a turn that ends while it is made is seen by the next look.
		if is, err := l.TurnRunning(lane.Item); err == nil {
			l.running[lane.Item] = is
		}
	}
	step, err := l.Plan(ctx, lane.Item)
	if err != nil {
		if ctx.Err() == nil {
			l.Log(lane.Item + " tick failed: " + err.Error())
		}
		return
	}
	if step.Action != ActNone {
		l.Log(strings.Join([]string{lane.Item, lane.Ref, step.Action, step.Kind, "-", step.Reason}, " "))
	}
	pushed, ok := l.runOps(ctx, lane, step, followUp)
	if pushed {
		return // what follows is for the plan made once the push has ended
	}
	if ok {
		if step.Action == ActClose {
			l.closed++
		}
		if l.Claim != nil {
			l.Claim.Observe(step)
		}
	}
	if _, pending := l.rechecks[lane.Item]; step.RecheckSecs > 0 && step.Action == ActNone && !l.Once && !pending {
		// A second past the time the plan named, so the look is never a moment early.
		l.rechecks[lane.Item] = recheck{at: l.Now().Add(time.Duration(step.RecheckSecs+1) * time.Second), lane: lane}
	}
}

// runOps carries out a plan's ops in order and stops at the first that fails. It says whether
// it came to a push, which runs beside the loop or waits for a slot (what follows a push is for
// the next plan to say), and else whether the plan was carried out.
func (l *Loop) runOps(ctx context.Context, lane LoopLane, step Step, followUp bool) (pushed, ok bool) {
	for _, op := range step.Ops {
		if op.Op == "send" || op.Op == "key" {
			// Before any op runs: half a wake would spend the budget and wake nobody.
			l.Log(lane.Item + " the plan needs a pane, so the lane is left")
			return false, false
		}
	}
	for i, op := range step.Ops {
		if ctx.Err() != nil {
			return false, false
		}
		if err := opAllowed(op); err != nil {
			l.Log(lane.Item + " stopped: " + err.Error())
			return false, false
		}
		line := fmt.Sprintf("  op %d: %s", i+1, op.Op)
		if op.Op == "hyp" {
			line += " " + strings.Join(op.Argv, " ")
		}
		l.Log(line)
		if l.Dry {
			continue
		}
		var err error
		switch op.Op {
		case "hyp":
			if op.Argv[0] == "push" {
				if followUp {
					l.Log("  left to the next tick")
					return false, true
				}
				l.startPush(ctx, lane, i+1, op.Argv)
				return true, true
			}
			var out string
			if out, err = l.Hyp(ctx, op.Argv); err == nil {
				if out = strings.TrimSpace(out); op.Argv[0] == "automerge" && out != "" {
					l.Log("  " + strings.ReplaceAll(out, "\n", " "))
				}
			}
		case "reopen":
			if err = l.Reopen(ctx, lane.Item, op.Prompt, op.Fresh); err == nil && lane.Headless {
				l.running[lane.Item] = true // so that even a turn already over is seen to end
			}
		case "close_pane":
			// A headless lane has no pane: closing it is stopping its turn.
			if lane.Headless {
				err = l.StopTurn(lane.Item)
			}
		default:
			err = fmt.Errorf("unknown op %q", op.Op)
		}
		if err != nil {
			l.Log(fmt.Sprintf("%s stopped: op %d (%s) failed: %v", lane.Item, i+1, op.Op, err))
			return false, false
		}
	}
	return false, true
}
