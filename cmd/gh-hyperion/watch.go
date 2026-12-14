package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

const watchUsage = `  gh-hyperion watch [-C dir] [--item id] [--since time] <pr>
      One look at a pull request's checks, never a wait. <pr> is 12, #12, owner/name#12 or the
      pull request's URL (the repository defaults to origin's). Prints a JSON verdict:
      pending, green, red, no-start (a check still queued after deadlines.ci_start_minutes),
      deadline (checks not done after deadlines.ci_minutes), merged or closed. A red,
      no-start or deadline verdict carries a "kind" (ci_failed, ci_cancelled, ci_infra,
      action_required, conflict, ci_no_start, ci_deadline) and, for each failing check, its
      URL and a command that prints its log. Every conclusion is mapped: success, neutral and
      skipped pass; failure, cancelled, timed_out, action_required, startup_failure and stale
      do not. The deadlines run from --since (RFC 3339), else from the push journaled for
      the item's head commit (--item, an ID from board list; without it, the lane whose
      worktree holds -C), else from the pull request's creation or its head commit's date,
      whichever is later. Reads as the GitHub App
      (HYPERION_APP_ID, else the app-id file beside app.pem), else with the board token. Exit 0 whenever a verdict was reached,
      1 on an API error, 2 on bad usage.`

// watchWait bounds one pass: the reads are the whole of it.
const watchWait = 2 * time.Minute

func watchCmd(args []string, stdout, stderr io.Writer) int {
	var dir, item, since string
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&item, "item", "", "the board item's ID, to take the clock from its journal")
	fs.StringVar(&since, "since", "", "when the head commit was pushed, RFC 3339")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+watchUsage)
		return 2
	}
	owner, name, number, err := watch.ParseRef(rest[0])
	if err != nil {
		fmt.Fprintln(stderr, "watch:", err)
		return 2
	}
	var flagSince time.Time
	if since != "" {
		if flagSince, err = time.Parse(time.RFC3339, since); err != nil {
			fmt.Fprintf(stderr, "watch: --since %q is not an RFC 3339 time\n", since)
			return 2
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), watchWait)
	defer cancel()
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "watch:", err)
		return 1
	}
	if owner == "" {
		remote, err := push.Origin(ctx, dir)
		if err != nil {
			fmt.Fprintln(stderr, "watch:", err)
			return 1
		}
		owner, name = remote.Owner, remote.Repo
	}
	gh, err := openGitHub(ctx, owner, name, readPerms, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "watch:", err)
		return 1
	}
	defer gh.Close()
	snap, err := watch.Fetch(ctx, gh.Client, owner, name, number)
	if err != nil {
		fmt.Fprintln(stderr, "watch:", err)
		return 1
	}
	var clock watch.Since
	switch {
	case !flagSince.IsZero():
		clock = watch.Since{Time: flagSince, Source: "flag"}
	default:
		proj := a.Project.Name
		jr, err := journal.New("")
		if err == nil && item == "" {
			// Run inside a lane's worktree, watch needs no --item: the lane is the one whose
			// worktree holds dir. Outside any lane there is no journal to read.
			var rec lanerec.Info
			switch rec, err = lanerec.FindState(jr, dir); {
			case errors.Is(err, lanerec.ErrNoLane):
				err = nil
			case err == nil:
				proj, item = rec.Project, rec.Item
			}
		}
		if err == nil && item != "" {
			var entries []journal.Entry
			if entries, err = jr.Read(proj, item); err == nil {
				clock, _ = foreman.SinceFor(entries, snap.Head)
			}
		}
		if err != nil {
			fmt.Fprintln(stderr, "watch:", err)
			return 1
		}
	}
	return printJSON(stdout, stderr, "watch", watch.Evaluate(snap, limitsOf(a), clock, time.Now()))
}

// limitsOf is the adapter's deadlines as durations.
func limitsOf(a *adapter.Adapter) watch.Limits {
	return watch.Limits{
		CI:      time.Duration(a.Deadlines.CIMinutes) * time.Minute,
		CIStart: time.Duration(a.Deadlines.CIStartMinutes) * time.Minute,
	}
}
