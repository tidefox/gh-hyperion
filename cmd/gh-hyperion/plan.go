package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/tidefox/gh-hyperion/internal/agentctx"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/planner"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const planUsage = `  gh-hyperion plan [-C dir] [--dry-run] [--force] [--json] [--model m] [--budget-usd n] [--timeout d]
      Shapes Inbox and orders Ready. One call to the planner (claude -p --json-schema, no
      tools, no GitHub credential) per change of the queue: the answer is cached by a hash of
      the queue and the prompt version, in the state directory, and a second run makes no call.
      The prompt includes the repository's directories at project.base (top two levels, capped;
      paths only, no file contents) as data. The proposal is checked in code before anything is
      written: an unknown item, a path outside the repository or one that is not in it at
      project.base (it must exist, or be a new file whose directory does), a dependency cycle or
      an Inbox item under a gates.human label rejects all of it. A plan that passes shapes each
      item it names (its hyperion block, its Size) and moves it from Inbox to Ready, then puts
      the Ready items in its order, which a claim follows after Priority. Values a person
      already wrote are kept; labels are never touched; a split or a question is only printed
      and the item stays where it is. When the planner is not installed, times out, runs over
      --budget-usd, or answers wrongly, Ready is ordered by priority, then age, Inbox is left
      alone, and the reason is printed and journaled. --dry-run writes nothing to the board.
      --force ignores the cache. The model is --model or $HYPERION_PLANNER_MODEL, else the
      harness's own. Exit 0 when a plan was made (a fallback is a plan), 1 if a write failed or
      the board could not be read, 2 on bad usage.`

// plannerRunner makes the Runner a plan calls; tests replace it.
var plannerRunner = func() planner.Runner { return planner.ClaudeRunner{} }

type planOpts struct {
	dir, model       string
	dry, force, json bool
	budget           float64
	timeout          time.Duration
}

// planReport is what a run prints with --json.
type planReport struct {
	Source   string         `json:"source"`
	Reason   string         `json:"reason,omitempty"`
	Hash     string         `json:"hash"`
	Called   bool           `json:"called"`
	Cached   bool           `json:"cached"`
	UpToDate bool           `json:"up_to_date"`
	DryRun   bool           `json:"dry_run"`
	Order    []planOrdered  `json:"order"`
	Acts     []planner.Act  `json:"acts"`
	Holds    []planner.Hold `json:"holds"`
	Failed   int            `json:"failed"`
	Failure  string         `json:"failure,omitempty"`
}

type planOrdered struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func planCmd(args []string, stdout, stderr io.Writer) int {
	o := planOpts{}
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.dir, "C", ".", "a directory in the project")
	fs.BoolVar(&o.dry, "dry-run", false, "write nothing to the board")
	fs.BoolVar(&o.force, "force", false, "ignore the cached plan and call the planner")
	fs.BoolVar(&o.json, "json", false, "print JSON")
	fs.StringVar(&o.model, "model", "", "the planner's model (default $HYPERION_PLANNER_MODEL, else the harness's own)")
	fs.Float64Var(&o.budget, "budget-usd", 1.0, "the most one planner call may spend")
	fs.DurationVar(&o.timeout, "timeout", 3*time.Minute, "the longest one planner call may take")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || o.budget <= 0 || o.timeout <= 0 {
		fmt.Fprintln(stderr, "usage:\n"+planUsage)
		return 2
	}
	if o.model == "" {
		o.model = strings.TrimSpace(os.Getenv("HYPERION_PLANNER_MODEL"))
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(sigCtx, o.timeout+5*time.Minute)
	defer cancel()
	rep, err := doPlan(ctx, o, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "plan:", err)
		return 1
	}
	if o.json {
		if code := printJSON(stdout, stderr, "plan", rep); code != 0 {
			return code
		}
	} else {
		printPlan(stdout, rep)
	}
	if rep.Failed > 0 {
		return 1
	}
	return 0
}

func doPlan(ctx context.Context, o planOpts, stderr io.Writer) (planReport, error) {
	a, adapterPath, err := loadProject(o.dir)
	if err != nil {
		return planReport{}, err
	}
	jr, err := journal.New("")
	if err != nil {
		return planReport{}, err
	}
	if !o.dry {
		// A plan that writes holds the claim's lock from before it reads the board until it
		// is done: a reorder must not land between a claim's read of the board and its pick,
		// and a second plan (the foreman's and one run by hand) must not ask the planner
		// about a queue the first is about to carry out.
		release, err := lane.Lock(filepath.Join(jr.Root, a.Project.Name, "claim.lock"))
		if err != nil {
			return planReport{}, fmt.Errorf("%w; try again in a moment", err)
		}
		defer release()
	}
	t, err := openTracker(ctx, a)
	if err != nil {
		return planReport{}, err
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return planReport{}, err
	}
	in := planner.Input{Items: items, Gates: a.Gates.Human, Sizes: t.Sizes()}
	// A tree that cannot be read is left nil: a proposal that shapes an item then fails its
	// path check, and the plan is the fallback, with the reason journaled.
	if tree, err := planner.ReadTree(ctx, filepath.Dir(adapterPath), a.Project.Base); err != nil {
		fmt.Fprintln(stderr, "plan:", err)
	} else {
		in.Tree = tree
	}
	cleanGit := push.Env(os.Environ(), [2]string{"core.hooksPath", "/dev/null"}, [2]string{"core.fsmonitor", "false"})
	if coData, ok, err := readCodeownersAt(ctx, filepath.Dir(adapterPath), cleanGit, a.Project.Base); err == nil && ok {
		in.Codeowners = agentctx.ParseCodeowners(coData)
	}
	cache, err := jr.File(a.Project.Name, planner.PlannerItem, ".cache")
	if err != nil {
		return planReport{}, err
	}
	out := planner.Decide(ctx, in, planner.Options{
		Runner: plannerRunner(), Model: o.model, BudgetUSD: o.budget, Timeout: o.timeout, Force: o.force, CachePath: cache,
	})
	if errors.Is(ctx.Err(), context.Canceled) {
		return planReport{}, ctx.Err()
	}
	rep := planReport{Source: out.Plan.Source, Reason: out.Plan.Reason, Hash: out.Hash, Called: out.Called, Cached: out.Cached, DryRun: o.dry,
		UpToDate: out.UpToDate, Order: []planOrdered{}, Acts: []planner.Act{}, Holds: out.Plan.Holds}
	if out.UpToDate {
		// This queue was planned and the plan carried out; whatever people have done to the
		// board since stands. Nothing is written or journaled, and --force plans again.
		return rep, nil
	}
	log := func(item, kind string, fields map[string]any) {
		if _, err := jr.Append(a.Project.Name, item, kind, fields); err != nil {
			fmt.Fprintln(stderr, "plan: journal:", err)
		}
	}
	if f := out.Failure; f != nil {
		rep.Failure = f.Kind
		// A fallback served from the cache was journaled when it happened.
		if !out.Cached {
			log(planner.PlannerItem, planner.KindFallback, map[string]any{"why": f.Kind, "detail": f.Detail, "hash": out.Hash, "dry_run": o.dry})
		}
	}

	acts, err := planner.Apply(ctx, t, a.Gates.Human, out.Plan, o.dry)
	if err != nil {
		return planReport{}, err
	}
	rep.Acts = acts
	for _, act := range acts {
		if act.Error != "" {
			rep.Failed++
		}
	}
	titles := map[string]string{}
	for _, it := range items {
		titles[it.ID] = oneLineTitle(it)
	}
	for _, id := range out.Plan.Order {
		rep.Order = append(rep.Order, planOrdered{ID: id, Title: titles[id]})
	}

	if !o.dry {
		shaped := map[string][]string{}
		for _, act := range acts {
			if act.Done && act.Item != "" {
				shaped[act.Item] = append(shaped[act.Item], act.Op)
			}
		}
		for _, sh := range out.Plan.Shapes {
			if ops := shaped[sh.ID]; len(ops) > 0 {
				log(sh.ID, planner.KindShaped, map[string]any{"ops": ops, "size": sh.Size, "type": sh.Spec.Type, "paths": sh.Spec.Paths,
					"done_when": sh.Spec.DoneWhen, "depends_on": sh.Spec.DependsOn, "conflicts_with": sh.Spec.ConflictsWith, "source": out.Plan.Source})
			}
		}
		for _, h := range out.Plan.Holds {
			log(h.ID, planner.KindHeld, map[string]any{"kind": h.Kind, "reason": h.Reason, "parts": h.Parts})
		}
		if rep.Failed == 0 {
			if err := planner.MarkApplied(cache, out.Hash); err != nil {
				fmt.Fprintln(stderr, "plan:", err)
			}
		}
		if out.Plan.Source != "fallback" {
			log(planner.PlannerItem, planner.KindPlan, map[string]any{"source": out.Plan.Source, "hash": out.Hash, "order": out.Plan.Order,
				"shaped": len(out.Plan.Shapes), "held": len(out.Plan.Holds), "failed": rep.Failed})
		}
	}
	return rep, nil
}

func oneLineTitle(it board.Item) string { return strings.Join(strings.Fields(it.Title), " ") }

// printPlan writes a run as lines: the source, each write, each hold and the order, tab-
// separated where there are columns.
func printPlan(w io.Writer, r planReport) {
	switch {
	case r.UpToDate:
		fmt.Fprintf(w, "plan: up to date; the queue has not changed since it was planned (queue %s; --force plans again)\n", r.Hash[:12])
		return
	case r.Source == "fallback" && r.Failure == "":
		fmt.Fprintf(w, "plan: %s\n", r.Reason)
	case r.Source == "fallback":
		fmt.Fprintf(w, "plan: fallback to priority, then age (%s)\n", r.Reason)
	default:
		call := "no call"
		if r.Called {
			call = "one call"
		}
		fmt.Fprintf(w, "plan: %s (%s, queue %s)\n", r.Source, call, r.Hash[:12])
	}
	for _, a := range r.Acts {
		state := "done"
		switch {
		case a.Error != "":
			state = "FAILED"
		case r.DryRun:
			state = "would"
		case !a.Done:
			state = "skipped"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", state, a.Op, dash(a.Item), strings.Join(strings.Fields(a.Detail+" "+a.Error), " "))
	}
	for _, h := range r.Holds {
		if h.Kind == "split" {
			var parts []string
			for _, p := range h.Parts {
				parts = append(parts, p.Title)
			}
			fmt.Fprintf(w, "hold\tsplit\t%s\t%s: %s\n", h.ID, h.Reason, strings.Join(parts, " | "))
		} else {
			fmt.Fprintf(w, "hold\tquestion\t%s\t%s\n", h.ID, h.Reason)
		}
	}
	for i, o := range r.Order {
		fmt.Fprintf(w, "order\t%d\t%s\t%s\n", i+1, o.ID, o.Title)
	}
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
