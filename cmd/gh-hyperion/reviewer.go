package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/planner"
	"github.com/tidefox/gh-hyperion/internal/push"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

const reviewerUsage = `  gh-hyperion reviewer [-C dir] <item>
      Tier M only. Reads a lane's head commit once with a fresh reviewer, before the push, and
      journals what it said: reviewer_passed, reviewer_blocked (blocking findings, for the
      brief) or reviewer_skipped (it did not run, with why). The foreman runs it ahead of the
      push; it is not a gate a person runs. The packet is built here from the item, the diff
      against the base, the verify verdict at the head and a not-checked line; the reviewer is
      one headless claude call with no tools, no MCP, an empty scratch directory and no GitHub
      credential, held to the [reviewer] timeout and budget. review.reviewer and the [reviewer] table are read from
      the adapter on the default branch, never from the lane's worktree. A head that already has
      a review is not read again. Exit 0 whatever the review said; 1 when nothing could be
      decided (no such lane, not tier M), 2 on bad usage. With review.reviewer = "none" (the
      default) it calls nothing and journals reviewer_skipped with why "off".`

// reviewerRunner makes the Runner a review calls; tests replace it.
var reviewerRunner = func() planner.Runner { return planner.ClaudeRunner{} }

// reviewerResult is what `hyp reviewer` prints.
type reviewerResult struct {
	Item    string `json:"item"`
	SHA     string `json:"sha"`
	Outcome string `json:"outcome"` // passed, blocked, skipped or already
	Source  string `json:"source,omitempty"`
	Why     string `json:"why,omitempty"`
}

func reviewerCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("reviewer", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "a directory in the project")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+reviewerUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), foremanWait*4)
	defer cancel()
	res, err := doReviewer(ctx, *dir, rest[0], stderr)
	if err != nil {
		fmt.Fprintln(stderr, "reviewer:", err)
		return 1
	}
	return printJSON(stdout, stderr, "reviewer", res)
}

func doReviewer(ctx context.Context, dir, ref string, stderr io.Writer) (reviewerResult, error) {
	e, err := openLaneEnv(ctx, dir)
	if err != nil {
		return reviewerResult{}, err
	}
	items, err := e.t.List(ctx, "")
	if err != nil {
		return reviewerResult{}, err
	}
	item, err := board.Find(items, ref)
	if err != nil {
		return reviewerResult{}, err
	}
	l, err := e.local(item)
	if err != nil {
		return reviewerResult{}, err
	}
	if !l.Local {
		return reviewerResult{}, fmt.Errorf("%s has no lane on this host", item.Ref())
	}
	cleanGit := push.Env(os.Environ(), [2]string{"core.hooksPath", "/dev/null"}, [2]string{"core.fsmonitor", "false"})
	head, err := push.Git(ctx, l.Worktree, cleanGit, "rev-parse", "HEAD")
	if err != nil {
		return reviewerResult{}, fmt.Errorf("the lane's worktree %s: %w", l.Worktree, err)
	}
	head = strings.TrimSpace(head)
	res := reviewerResult{Item: item.ID, SHA: head}
	if _, done := foreman.ReviewerAt(l.Entries, head); done {
		res.Outcome = "already"
		return res, nil
	}
	baseRef := l.Base
	if baseRef == "" {
		baseRef = e.a.Project.Base
	}

	// The reviewer's settings come from the adapter on the default branch, so a branch cannot
	// weaken or switch off its own review.
	ra, _, aerr := readAdapterAt(ctx, l.Worktree, cleanGit, baseRef)
	if aerr != nil {
		return res, fmt.Errorf("the adapter at %s: %w", baseRef, aerr)
	}
	if ra == nil {
		return res, fmt.Errorf("no %s at %s", adapter.FileName, baseRef)
	}
	rv := ra.Reviewer
	_, rvModel, rvOn := ra.Review.ReviewerSetting()
	if tier := itemTier(item); tier != board.TierM {
		return res, fmt.Errorf("%s is tier %s: the reviewer reads tier M only", item.Ref(), orDash(tier))
	}

	journalSkip := func(why, detail string, vendor string, called bool) (reviewerResult, error) {
		fields := map[string]any{"sha": head, "why": why, "detail": oneLine(detail, 300), "called": called}
		if rvModel != "" {
			fields["model"] = rvModel
		}
		if vendor != "" {
			fields["harness"] = vendor
		}
		if _, err := e.jr.Append(e.a.Project.Name, item.ID, lanerec.KindReviewerSkipped, fields); err != nil {
			return res, err
		}
		res.Outcome, res.Why = "skipped", why
		fmt.Fprintf(stderr, "reviewer: skipped (%s): %s\n", why, oneLine(detail, 200))
		return res, nil
	}

	if !rvOn {
		return journalSkip(planner.SkipOff, `review.reviewer is "none"`, "", false)
	}

	runs, err := reviewerRunsSince(e.jr, e.a.Project.Name, e.now.Add(-7*24*time.Hour))
	if err != nil {
		return res, err
	}
	choice := planner.PickReviewer(l.Harness, reviewerLowPools(ctx, e.jr, e.now), runs, rv.WeeklyCap)
	if !choice.Run {
		return journalSkip(choice.Skip, choice.Detail, "", false)
	}
	res.Source = choice.Source

	packet, perr := reviewPacket(ctx, e, item, l, cleanGit, baseRef, head)
	if perr != nil {
		return res, perr
	}
	review, fail := planner.RunReview(ctx, packet, planner.ReviewOptions{
		Runner: reviewerRunner(), Model: rvModel, BudgetUSD: float64(rv.BudgetUSD), Timeout: time.Duration(rv.TimeoutMinutes) * time.Minute,
	})
	if fail != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return res, ctx.Err()
		}
		return journalSkip(fail.Kind, fail.Detail, choice.Vendor, fail.Kind != planner.Down && fail.Kind != planner.TooLarge)
	}

	fields := map[string]any{
		"sha": head, "harness": choice.Vendor, "model": rvModel, "source": choice.Source, "called": true,
		"summary": review.Summary, "spec": review.Spec, "standards": review.Standards, "nits": review.Nits,
	}
	kind := lanerec.KindReviewerPassed
	if review.Verdict == planner.ReviewChanges {
		kind = lanerec.KindReviewerBlocked
		fields["round"] = foreman.ReviewerRounds(l.Entries) + 1
	}
	if _, err := e.jr.Append(e.a.Project.Name, item.ID, kind, fields); err != nil {
		return res, err
	}
	res.Outcome = "passed"
	if kind == lanerec.KindReviewerBlocked {
		res.Outcome = "blocked"
	}
	return res, nil
}

// itemTier is the review tier of an item: the board's Tier field when it holds one, else
// derived from the item's class and size.
func itemTier(item board.Item) string {
	if t := validTier(item.Tier); t != "" {
		return t
	}
	spec, _, err := lane.ParseSpec(item.Body)
	if err != nil {
		return lane.Tier("", item.Size, false)
	}
	return lane.Tier(spec.Class, item.Size, false)
}

// reviewPacket builds what the reviewer reads, from the item, the lane's journal and git run
// with the lane's hooks and config off. The diff is the lane's own work: merge-base to head.
func reviewPacket(ctx context.Context, e *laneEnv, item board.Item, l localLane, env []string, baseRef, head string) (planner.ReviewPacket, error) {
	mb, err := push.Git(ctx, l.Worktree, env, "merge-base", baseRef, head)
	if err != nil {
		return planner.ReviewPacket{}, fmt.Errorf("the merge base of %s and the head: %w", baseRef, err)
	}
	mb = strings.TrimSpace(mb)
	files, err := diffPathsAt(ctx, l.Worktree, env, baseRef, head)
	if err != nil {
		return planner.ReviewPacket{}, fmt.Errorf("the lane's diff against %s: %w", baseRef, err)
	}
	diff, err := gitRaw(ctx, l.Worktree, env, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", mb, head)
	if err != nil {
		return planner.ReviewPacket{}, err
	}
	var subjects []string
	if out, err := push.Git(ctx, l.Worktree, env, "log", "--format=%s", mb+".."+head); err == nil {
		for _, s := range strings.Split(strings.TrimSpace(out), "\n") {
			if s = strings.TrimSpace(s); s != "" {
				subjects = append(subjects, s)
			}
		}
	}
	spec, _, _ := lane.ParseSpec(item.Body)
	return planner.ReviewPacket{
		Goal: spec.Goal, DoneWhen: spec.DoneWhen, Acceptance: spec.Acceptance, Paths: spec.Paths,
		Base: mb, Head: head, Subjects: subjects, Files: files, Diff: string(diff),
		Verify:     fmt.Sprintf("%s at %s", lanerec.VerdictAt(foreman.Run(l.Entries), head), head),
		CI:         fmt.Sprintf("not run at %s: the branch is not pushed", head),
		NotChecked: planner.NotCheckedLine(),
	}, nil
}

// reviewerRunsSince counts the reviews of every item of the project that spent a call on the
// reviewer since the given time: a review that passed or blocked, and a skip after a call.
func reviewerRunsSince(jr *journal.Journal, project string, since time.Time) (int, error) {
	ids, err := jr.Items(project)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		entries, err := jr.Read(project, id)
		if err != nil {
			return 0, err
		}
		for _, en := range entries {
			if en.Time.Before(since) {
				continue
			}
			switch en.Kind {
			case lanerec.KindReviewerPassed, lanerec.KindReviewerBlocked:
				n++
			case lanerec.KindReviewerSkipped:
				if called, _ := en.Fields["called"].(bool); called {
					n++
				}
			}
		}
	}
	return n, nil
}

// reviewerLowPools says which vendors' pools are low, by the host's pool gates: a vendor with a
// pool that refuses a claim now has no room for a review either. No pools file, or none for a
// vendor, means not low.
func reviewerLowPools(ctx context.Context, jr *journal.Journal, now time.Time) map[string]bool {
	low := map[string]bool{}
	cfgDir, err := quota.DefaultConfigDir()
	if err != nil {
		return low
	}
	cfg, err := quota.LoadConfig(cfgDir)
	if err != nil {
		return low
	}
	for _, vendor := range []string{"claude", "agy"} {
		if len(cfg.PoolsForHarness(vendor)) == 0 {
			continue
		}
		_ = quota.PollHarness(ctx, jr.Root, cfg, vendor, "", now)
		if _, qerr := quota.CheckHarness(jr.Root, cfg, vendor, 0, now); qerr != nil {
			low[vendor] = true
		}
	}
	return low
}
