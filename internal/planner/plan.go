package planner

import (
	"context"
	"errors"
	"time"
)

// Options says how a plan is made.
type Options struct {
	Runner     Runner
	Model      string        // passed to the harness; empty for its default
	BudgetUSD  float64       // the most one call may spend
	Timeout    time.Duration // the longest one call may take
	Force      bool          // ignore the cache and call the planner
	CachePath  string        // where to keep the answer to a queue; empty for no cache
	RetryAfter time.Duration // how long a cached failure stands before the planner is tried again
	Now        func() time.Time
}

// Outcome is the plan, and how it was reached.
type Outcome struct {
	Plan   Plan
	Hash   string
	Called bool // the planner was called
	Cached bool // the answer came from the cache
	// UpToDate says the plan for this very queue was already carried out on the board, so
	// nothing is written again: people may have moved things since, and a plan that put them
	// back would undo that.
	UpToDate bool
	Failure  *Failure // why the plan is a fallback; nil when the planner's answer was used
}

// Decide plans the queue: the cached answer to this queue if there is one, else one planner
// call, else the fallback. The reason for a fallback is in Outcome.Failure. Whatever the
// planner says is checked by Validate before it is used.
func Decide(ctx context.Context, in Input, o Options) Outcome {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.RetryAfter == 0 {
		o.RetryAfter = 10 * time.Minute
	}
	if o.Timeout <= 0 {
		o.Timeout = 3 * time.Minute
	}
	out := Outcome{Hash: Hash(in, o.Model)}
	if len(in.Queue()) == 0 {
		out.Plan = Fallback(in, "nothing is waiting in Inbox or Ready")
		return out
	}
	fallback := func(f *Failure, store bool) Outcome {
		out.Failure = f
		out.Plan = Fallback(in, f.Error())
		if store && o.CachePath != "" {
			saveCache(o.CachePath, entry{Hash: out.Hash, Time: o.Now().UTC(), Failure: f})
		}
		return out
	}

	if o.CachePath != "" && !o.Force {
		if e := loadCache(o.CachePath); e.Hash == out.Hash {
			switch {
			case e.Applied && e.Proposal != nil:
				plan, err := Validate(in, *e.Proposal)
				if err != nil {
					plan = Fallback(in, "the plan carried out is no longer valid on this board")
				}
				plan.Source = "cache"
				out.Plan, out.Cached, out.UpToDate = plan, true, true
				return out
			case e.Applied && e.Failure != nil && o.Now().Sub(e.Time) < o.RetryAfter:
				out.Cached, out.UpToDate = true, true
				return fallback(e.Failure, false)
			case e.Proposal != nil:
				if plan, err := Validate(in, *e.Proposal); err == nil {
					plan.Source = "cache"
					out.Plan, out.Cached = plan, true
					return out
				}
			case e.Failure != nil && o.Now().Sub(e.Time) < o.RetryAfter:
				out.Cached = true
				return fallback(e.Failure, false)
			}
		}
	}

	prompt, err := BuildPrompt(in)
	if err != nil {
		return fallback(&Failure{TooLarge, err.Error()}, true)
	}
	callCtx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	out.Called = true
	raw, err := o.Runner.Run(callCtx, Request{System: prompt.System, Prompt: prompt.User, Schema: Schema, Model: o.Model, BudgetUSD: o.BudgetUSD})
	if err != nil {
		var f *Failure
		if !errors.As(err, &f) {
			f = &Failure{Errored, oneLine(err.Error())}
		}
		// A caller cancellation (such as SIGTERM stopping a background plan) is not a
		// planner failure to cache for RetryAfter.
		return fallback(f, !errors.Is(ctx.Err(), context.Canceled))
	}
	prop, err := Decode(raw)
	if err != nil {
		return fallback(&Failure{Invalid, oneLine(err.Error())}, true)
	}
	prop = prompt.Resolve(prop)
	plan, err := Validate(in, prop)
	if err != nil {
		return fallback(&Failure{Invalid, oneLine(err.Error())}, true)
	}
	out.Plan = plan
	if o.CachePath != "" {
		saveCache(o.CachePath, entry{Hash: out.Hash, Time: o.Now().UTC(), Proposal: &prop})
	}
	return out
}

// The journal entries the planner writes. The project's planner journal is the file for the
// item named PlannerItem; an item's own journal gets Shaped and Held. None of them ends in
// "_failed", so the brief does not read them as a lane's failure.
const (
	PlannerItem  = "planner"       // the journal item for facts about the plan, not one item
	KindPlan     = "plan"          // a plan was applied: source, order, how many shaped and held
	KindFallback = "plan_fallback" // the planner gave nothing usable: why, and the queue hash
	KindShaped   = "shaped"        // an item was shaped: size, type, paths, done_when
	KindHeld     = "plan_held"     // the planner proposed a split or a question for an item
)
