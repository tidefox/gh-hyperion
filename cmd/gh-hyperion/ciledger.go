package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/tidefox/gh-hyperion/internal/ciledger"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const ciLedgerUsage = `  gh-hyperion ci-ledger [-C dir] [-R owner/repo] [--since d] [--group workflow,job,event,pr,attempt] [--json]
      Read-only report of GitHub Actions billed CI minutes from the Actions API (runs, jobs,
      timing), grouped by any subset of workflow, job, event, pr and attempt. Shows period
      totals, a projection to the end of the UTC billing month, minutes spent on reruns and
      failed attempts (flakes), and jobs skipped by path filters or conditions. --since takes
      a duration (7d, 24h), a UTC date (YYYY-MM-DD) or an RFC 3339 timestamp, and defaults to
      the start of the current UTC billing month. Reads as the GitHub App (actions: read,
      metadata: read), else with the board token, and writes nothing anywhere. Exit 0 on
      success, 1 on an API or repository error, 2 on bad usage.`

// ciLedgerWait bounds one ledger pass across paginated runs, jobs and timing reads.
const ciLedgerWait = 3 * time.Minute

// ciLedgerNow is the clock for hyp ci-ledger; tests replace it.
var ciLedgerNow = time.Now

func ciLedgerCmd(args []string, stdout, stderr io.Writer) int {
	var dir, repoFlag, sinceSpec, groupSpec string
	var asJSON bool
	fs := flag.NewFlagSet("ci-ledger", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the repository, for its origin")
	fs.StringVar(&repoFlag, "R", "", "owner/repo, instead of origin")
	fs.StringVar(&sinceSpec, "since", "", "start of period: duration (7d, 24h), YYYY-MM-DD or RFC 3339 (default: start of UTC month)")
	fs.StringVar(&groupSpec, "group", "", "comma-separated dimensions: workflow,job,event,pr,attempt (default: all)")
	fs.BoolVar(&asJSON, "json", false, "emit JSON instead of a table")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 0 {
		fmt.Fprintln(stderr, "usage:\n"+ciLedgerUsage)
		return 2
	}

	now := ciLedgerNow().UTC()
	since, err := ciledger.ParseSince(sinceSpec, now)
	if err != nil {
		fmt.Fprintln(stderr, "ci-ledger:", err)
		return 2
	}
	group, err := ciledger.ParseGroup(groupSpec)
	if err != nil {
		fmt.Fprintln(stderr, "ci-ledger:", err)
		return 2
	}

	var owner, name string
	if repoFlag != "" {
		m := ghRepoName.FindStringSubmatch(repoFlag)
		if m == nil || m[2] == "." || m[2] == ".." {
			fmt.Fprintf(stderr, "ci-ledger: -R %q is not owner/repo\n", repoFlag)
			return 2
		}
		owner, name = m[1], m[2]
	}

	ctx, cancel := context.WithTimeout(context.Background(), ciLedgerWait)
	defer cancel()

	if owner == "" {
		remote, err := push.Origin(ctx, dir)
		if err != nil {
			fmt.Fprintln(stderr, "ci-ledger:", err)
			return 1
		}
		owner, name = remote.Owner, remote.Repo
	}

	gh, err := openGitHub(ctx, owner, name, logPerms, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "ci-ledger:", err)
		return 1
	}
	defer gh.Close()

	fetcher := ciledger.NewRESTFetcher(apiBase, gh.Client.Token(), nil)
	details, err := ciledger.Fetch(ctx, fetcher, owner, name, since)
	if err != nil {
		fmt.Fprintln(stderr, "ci-ledger:", err)
		return 1
	}

	ledger := ciledger.Build(owner+"/"+name, details, group, since, now)
	if asJSON {
		return printJSON(stdout, stderr, "ci-ledger", ledger)
	}
	if err := ciledger.Format(stdout, ledger); err != nil {
		fmt.Fprintln(stderr, "ci-ledger:", err)
		return 1
	}
	return 0
}
