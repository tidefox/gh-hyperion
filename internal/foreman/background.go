package foreman

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// What runs beside the watch loop: `hyp push` and `hyp rebase` run the project's own checks,
// and `hyp plan` asks a model, so none may hold up the other lanes.
// The loop only starts them and looks at them again; it stays a single thread of its own.

// Proc is a hyp command that runs beside the loop. Ending the context it was started with ends
// it.
type Proc interface {
	Done() bool            // has it ended; never waits
	Wait() (string, error) // waits for the end: standard output, and why it failed
}

type proc struct {
	done chan struct{}
	out  string
	err  error
}

// Background runs f beside the caller.
func Background(f func() (string, error)) Proc {
	p := &proc{done: make(chan struct{})}
	go func() {
		defer close(p.done)
		defer func() {
			if r := recover(); r != nil {
				p.err = fmt.Errorf("%v", r)
			}
		}()
		p.out, p.err = f()
	}()
	return p
}

func (p *proc) Done() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *proc) Wait() (string, error) {
	<-p.done
	return p.out, p.err
}

// maxPushes is how many pushes and rebases run at once, so that parallel test suites do not
// overload the host.
const maxPushes = 2

type runningPush struct {
	proc    Proc
	command string // "push" or "rebase"
	lane    LoopLane
	op      int // its number in the plan, for the log
}

// startPush starts the lane's push or rebase, or notes that the lane waits for a free slot. One
// past the cap is not queued: the lane is planned again when a slot frees.
func (l *Loop) startPush(ctx context.Context, lane LoopLane, op int, argv []string) {
	if len(l.pushes) >= maxPushes {
		l.waiting[lane.Item] = lane
		if !l.waitSaid[lane.Item] {
			l.waitSaid[lane.Item] = true
			l.Log(fmt.Sprintf("%s %s waits: %d pushes or rebases already running", lane.Item, argv[0], len(l.pushes)))
		}
		return
	}
	l.pushes[lane.Item] = runningPush{proc: l.Start(ctx, argv), command: argv[0], lane: lane, op: op}
	delete(l.waitSaid, lane.Item)
	l.Log(fmt.Sprintf("%s %s running in the background (%d of %d)", lane.Item, argv[0], len(l.pushes), maxPushes))
}

// reapPush waits for the item's push or rebase, logs how it ended and frees its slot.
func (l *Loop) reapPush(ctx context.Context, item string) (LoopLane, bool) {
	p := l.pushes[item]
	_, err := p.proc.Wait()
	delete(l.pushes, item)
	switch {
	case err == nil:
		l.Log(item + " " + p.command + " finished")
	case ctx.Err() == nil: // else the foreman ended it, which says nothing about the lane
		l.Log(fmt.Sprintf("%s stopped: op %d (hyp) failed: %v", item, p.op, err))
	}
	return p.lane, err == nil
}

func (l *Loop) pushItems() []string {
	items := make([]string, 0, len(l.pushes))
	for item := range l.pushes {
		items = append(items, item)
	}
	sort.Strings(items)
	return items
}

// reapPushes reaps every push and rebase that has ended, waiting for none, and returns the
// lanes of those that succeeded and how many ended.
func (l *Loop) reapPushes(ctx context.Context) (done []LoopLane, ended int) {
	for _, item := range l.pushItems() {
		if !l.pushes[item].proc.Done() {
			continue
		}
		ended++
		if lane, ok := l.reapPush(ctx, item); ok {
			done = append(done, lane)
		}
	}
	return done, ended
}

// afterPushes looks at once at the lanes whose push or rebase has just succeeded, so that
// auto-merge is armed, and then, a slot being free, at the lanes that waited for one.
func (l *Loop) afterPushes(ctx context.Context, done []LoopLane) {
	var waiting []LoopLane
	for _, lane := range l.waiting {
		waiting = append(waiting, lane)
	}
	sort.Slice(waiting, func(i, j int) bool { return waiting[i].Item < waiting[j].Item })
	for _, lane := range done {
		if ctx.Err() == nil {
			l.look(ctx, lane, true)
		}
	}
	for _, lane := range waiting {
		if ctx.Err() == nil {
			l.look(ctx, lane, false)
		}
	}
}

// drain waits for every push and rebase, the waiting ones included, and for the plan: --once
// ends only when what it started has.
func (l *Loop) drain(ctx context.Context) {
	for len(l.pushes) > 0 && ctx.Err() == nil {
		var done []LoopLane
		if lane, ok := l.reapPush(ctx, l.pushItems()[0]); ok {
			done = append(done, lane)
		}
		l.afterPushes(ctx, done)
	}
	if l.plan != nil {
		l.reapPlan(ctx)
	}
}

// stopBackground waits for what still runs, once its context has ended, so that no process
// outlives the foreman.
func (l *Loop) stopBackground() {
	for _, p := range l.pushes {
		p.proc.Wait()
	}
	if l.plan != nil {
		l.plan.Wait()
	}
}

// pollPlan says whether the plan still runs, and reaps and logs it once it has ended.
func (l *Loop) pollPlan(ctx context.Context) bool {
	if l.plan == nil {
		return false
	}
	if !l.plan.Done() {
		if !l.planSaid {
			l.planSaid = true
			l.Log("plan: running")
		}
		return true
	}
	l.reapPlan(ctx)
	return false
}

// startPlan starts `hyp plan`. Whether the queue changed, and whether a claim or a plan run by
// hand holds it off, are for that command to say.
func (l *Loop) startPlan(ctx context.Context) {
	if len(l.PlanArgv) == 0 {
		return
	}
	if l.Dry {
		l.Log("  would run: hyp plan (a dry run of the foreman asks no planner)")
		return
	}
	l.plan, l.planSaid, l.planHeldSaid = l.Start(ctx, l.PlanArgv), false, false
}

func (l *Loop) reapPlan(ctx context.Context) {
	out, err := l.plan.Wait()
	said := l.planSaid
	l.plan, l.planSaid, l.planHeldSaid = nil, false, false
	// A plan with a failed write exits 1 and still prints its report.
	var rep struct {
		Source   string            `json:"source"`
		Reason   string            `json:"reason"`
		Called   bool              `json:"called"`
		UpToDate bool              `json:"up_to_date"`
		Acts     []json.RawMessage `json:"acts"`
		Failed   int               `json:"failed"`
	}
	if jsonErr := json.Unmarshal([]byte(out), &rep); jsonErr != nil {
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			err = fmt.Errorf("it printed no report: %w", jsonErr)
		}
		l.Log("plan failed: " + strings.ReplaceAll(err.Error(), "\n", " "))
		return
	}
	if rep.UpToDate {
		if said {
			l.Log("plan finished: up to date")
		}
		return
	}
	called := "no call"
	if rep.Called {
		called = "one call"
	}
	line := "plan finished: " + rep.Source + ", " + called
	if rep.Reason != "" {
		line += ", " + rep.Reason
	}
	l.Log(fmt.Sprintf("%s; %d writes, %d failed", line, len(rep.Acts), rep.Failed))
}
