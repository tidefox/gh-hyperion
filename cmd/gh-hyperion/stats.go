package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/push"
	"github.com/tidefox/gh-hyperion/internal/stats"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

const statsUsage = `  gh-hyperion stats [-C dir] [-R owner/repo] [--project name] [--since d]
      [--by size,model] [--json]
      Read-only factory metrics from the journals, the host usage ledger (pools.toml and
      usage-<pool>.json) and GitHub, with no model: merged changes per week of quota,
      the operator's share against the factory's (merged changes, weekly quota and lane
      hours; the quota split is an estimate that names its basis, and is unknown when the
      factory's estimate exceeds what the account used), first-push green rate, rework requests, and headless lanes against pane lanes
      (first-push green, wakes, turn-end delay, cost per merged change). --by size,model
      prints that comparison per Size x harness/model too, marking a cell with fewer than 5
      lanes as thin. It also prints, per exact model x effort x Size, the lanes, median weekly
      and short window cost, first-push green rate and wakes per lane, marking a median of
      fewer than 3 readings as too few to compare. --since takes a duration (7d,
      2w, 24h), a UTC date (YYYY-MM-DD) or an RFC 3339 timestamp, and defaults to 7d.
      Reads GitHub as the GitHub App (pull_requests: read, metadata: read), else with
      the board token, and writes nothing anywhere. Exit 0 on success, 1 on an API,
      journal or config error, 2 on bad usage.`

// statsWait bounds one stats pass across paginated pull requests and reviews.
const statsWait = 3 * time.Minute

// statsPerms are the narrow read-only permissions hyp stats requests from GitHub.
var statsPerms = map[string]string{"pull_requests": "read", "metadata": "read"}

// statsNow is the clock for hyp stats; tests replace it.
var statsNow = time.Now

func statsCmd(args []string, stdout, stderr io.Writer) int {
	var dir, repoFlag, projectFlag, sinceSpec, by string
	var asJSON bool
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&repoFlag, "R", "", "owner/repo, instead of origin")
	fs.StringVar(&projectFlag, "project", "", "project journal name (default: adapter project.name, else repo name)")
	fs.StringVar(&sinceSpec, "since", "", "start of period: duration (7d, 2w, 24h), YYYY-MM-DD or RFC 3339 (default: 7d)")
	fs.StringVar(&by, "by", "", "size,model: compare the lanes per Size x harness/model too")
	fs.BoolVar(&asJSON, "json", false, "emit JSON instead of text")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 0 {
		fmt.Fprintln(stderr, "usage:\n"+statsUsage)
		return 2
	}

	if by != "" && by != "size,model" && by != "model,size" {
		fmt.Fprintf(stderr, "stats: --by %q: only size,model is supported\n", by)
		return 2
	}

	now := statsNow().UTC()
	since, err := stats.ParseSince(sinceSpec, now)
	if err != nil {
		fmt.Fprintln(stderr, "stats:", err)
		return 2
	}

	var owner, name string
	if repoFlag != "" {
		m := ghRepoName.FindStringSubmatch(repoFlag)
		if m == nil || m[2] == "." || m[2] == ".." {
			fmt.Fprintf(stderr, "stats: -R %q is not owner/repo\n", repoFlag)
			return 2
		}
		owner, name = m[1], m[2]
	}

	var botLogins []string
	project := projectFlag
	if a, _, aerr := adapter.Load(dir); aerr == nil {
		if project == "" {
			project = a.Project.Name
		}
		botLogins = a.Attribution.Bots
	} else {
		var none *adapter.NotFoundError
		if !errors.As(aerr, &none) {
			fmt.Fprintln(stderr, "stats:", aerr)
			return 1
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), statsWait)
	defer cancel()

	if owner == "" {
		remote, err := push.Origin(ctx, dir)
		if err != nil {
			fmt.Fprintln(stderr, "stats:", err)
			return 1
		}
		owner, name = remote.Owner, remote.Repo
	}
	if project == "" {
		project = name
	}

	stateRoot, err := journal.DefaultRoot()
	if err != nil {
		fmt.Fprintln(stderr, "stats:", err)
		return 1
	}
	cfgDir, err := quota.DefaultConfigDir()
	if err != nil {
		fmt.Fprintln(stderr, "stats:", err)
		return 1
	}

	gh, err := openGitHub(ctx, owner, name, statsPerms, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "stats:", err)
		return 1
	}
	defer gh.Close()

	rep, err := stats.Collect(ctx, gh.Client, owner, name, stats.Options{
		Project:   project,
		Repo:      owner + "/" + name,
		StateRoot: stateRoot,
		ConfigDir: cfgDir,
		BotLogins: botLogins,
		Since:     since,
		Until:     now,

		BySizeModel: by != "",
	})
	if err != nil {
		fmt.Fprintln(stderr, "stats:", err)
		return 1
	}

	if asJSON {
		return printJSON(stdout, stderr, "stats", rep)
	}
	if err := stats.Format(stdout, rep); err != nil {
		fmt.Fprintln(stderr, "stats:", err)
		return 1
	}
	return 0
}
