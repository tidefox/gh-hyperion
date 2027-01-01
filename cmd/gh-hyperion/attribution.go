package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/attribution"
)

const attributionUsage = `  gh-hyperion attribution check [flags] <base> <head>
      Checks the non-merge commits in base..head: a bot-authored commit needs an
      Assisted-by: <harness>:<model> trailer, names no co-author but the supervising
      human (--coauthor, repeatable; else the adapter's attribution.human_coauthor, if
      the repository has an adapter), and no bot signs off. With --pr-title, also checks
      the pull request title as a conventional commit subject of at most 256 characters
      when the merge method (--merge-method, else the adapter's merge.auto) is squash or
      unset; rebase and merge keep the per-commit checks unchanged.

  gh-hyperion attribution check [flags] --merged <rev>
      Checks the one commit rev, as it stands on the default branch after a merge: a squash
      commit by a bot must carry its Assisted-by trailer in the last paragraph (what git
      interpret-trailers --parse reads) and no co-author but the supervising human. Bot
      emails come from --bot-email or the adapter's attribution.bots. Run it on main's tip
      after a squash merge; exit 1 reports a commit that lost its trailer.`

func attributionCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("attribution check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var bots list
	fs.Var(&bots, "bot-email", "author email of a bot account (repeatable)")
	botsFile := fs.String("bots-file", "", "file of bot emails, one per line; # starts a comment")
	trailer := fs.String("trailer", attribution.DefaultTrailer, "trailer key a bot commit must carry")
	var coauthors list
	fs.Var(&coauthors, "coauthor", "the supervising human a bot commit may name as co-author, \"Name <email>\" or an email (repeatable; default: the adapter's attribution.human_coauthor)")
	prTitle := fs.String("pr-title", "", "pull request title to check as a conventional commit subject for squash merges")
	mergeMethod := fs.String("merge-method", "", "merge method: squash, rebase or merge (default: the adapter's merge.auto)")
	merged := fs.String("merged", "", "check this one commit as merged: bot trailers in its last paragraph (no range)")
	dir := fs.String("C", ".", "git repository")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	prTitleSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "pr-title" {
			prTitleSet = true
		}
	})
	method := strings.TrimSpace(*mergeMethod)
	switch method {
	case "", "squash", "rebase", "merge":
	default:
		fmt.Fprintf(stderr, "attribution check: invalid --merge-method %q (want squash, rebase or merge)\n", method)
		return 2
	}
	if *merged != "" && fs.NArg() != 0 {
		fmt.Fprintln(stderr, "attribution check: --merged takes a revision, not a range")
		return 2
	}
	if len(coauthors) == 0 || len(bots) == 0 || (prTitleSet && method == "") {
		a, _, err := adapter.Load(*dir)
		var none *adapter.NotFoundError
		switch {
		case errors.As(err, &none):
		case err != nil:
			fmt.Fprintln(stderr, err)
			return 2
		default:
			if len(coauthors) == 0 && a.Attribution.HumanCoauthor != "" {
				coauthors = append(coauthors, a.Attribution.HumanCoauthor)
			}
			if method == "" {
				method = a.Merge.Auto
			}
			if *merged != "" && len(bots) == 0 {
				bots = append(bots, a.Attribution.Bots...)
			}
		}
	}
	for i, c := range coauthors {
		coauthors[i] = attribution.EmailOf(c)
	}
	if *merged == "" && fs.NArg() != 2 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if *botsFile != "" {
		more, err := readList(*botsFile)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		bots = append(bots, more...)
	}
	if len(bots) == 0 {
		fmt.Fprintln(stderr, "attribution check: no bot emails given (--bot-email or --bots-file)")
		return 2
	}
	var commits []attribution.Commit
	var err error
	if *merged != "" {
		commits, err = attribution.Log(*dir, *merged+"^", *merged)
	} else {
		commits, err = attribution.Log(*dir, fs.Arg(0), fs.Arg(1))
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	bad := attribution.Check(attribution.Policy{BotEmails: bots, Trailer: *trailer, Coauthors: coauthors}, commits)
	for _, v := range bad {
		fmt.Fprintln(stdout, v)
	}
	// A repeated trailer is not a violation, but it is cheaper to amend before the push.
	for _, v := range attribution.Duplicates(commits) {
		fmt.Fprintln(stdout, "warning: "+v.String())
	}
	var titleErr error
	if prTitleSet && (method == "" || method == "squash") {
		if err := validPRTitle(*prTitle); err != nil {
			titleErr = err
			fmt.Fprintf(stdout, "pr-title: %v\n", err)
		}
	}
	if len(bad) > 0 || titleErr != nil {
		return 1
	}
	fmt.Fprintf(stdout, "attribution: %d commits ok\n", len(commits))
	return 0
}

func readList(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out, sc.Err()
}
