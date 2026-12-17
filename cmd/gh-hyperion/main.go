// Command gh-hyperion runs coding agents on a project. Run it as `gh hyperion`, on its
// own, or through the short alias `hyp`.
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
	"github.com/tidefox/gh-hyperion/internal/commitmsg"
)

const usage = `usage:
  gh-hyperion attribution check [flags] <base> <head>
      Checks the non-merge commits in base..head: a bot-authored commit needs an
      Assisted-by: <harness>:<model> trailer, names no co-author but the supervising
      human (--coauthor, repeatable; else the adapter's attribution.human_coauthor, if
      the repository has an adapter), and no bot signs off.
  gh-hyperion commits check [-C dir] <base> <head>
      Checks the form of every non-merge commit message in base..head: a
      conventional-commit subject of at most 72 characters, a blank line after
      it, and no emoji.
  gh-hyperion commits check-msg <file>
      Checks one commit message the same way, as the commit-msg hook does: exit 1 with
      the reason when it fails. Comment lines (#) and leading blank lines are ignored.
` + checkfixUsage + "\n" + adapterUsage + "\n" + boardUsage + "\n" + pushUsage + "\n" + rebaseUsage + "\n" + fetchUsage + "\n" + appUsage + "\n" + watchUsage + "\n" + wakeUsage + "\n" + needsYouUsage + "\n" + chokeUsage + "\n" + foremanUsage + "\n" + nextUsage + "\n" + planUsage + "\n" + automergeUsage + "\n" + issueUsage + "\n" + labelsUsage + "\n" + ghUsage + "\n" + tokenUsage + "\n" + credentialUsage + "\n" + doctorUsage + "\n" + usageUsage + "\n" + ciLedgerUsage + "\n" + statsUsage

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

func run(args []string, stdout, stderr io.Writer) int {
	return runWith(args, os.Stdin, stdout, stderr)
}

// runWith is run with a standard input, which only the hooks read.
func runWith(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	switch {
	case len(args) >= 2 && args[0] == "attribution" && args[1] == "check":
		return attributionCheck(args[2:], stdout, stderr)
	case len(args) >= 2 && args[0] == "commits" && args[1] == "check":
		return commitsCheck(args[2:], stdout, stderr)
	case len(args) >= 2 && args[0] == "commits" && args[1] == "check-msg":
		return commitsCheckMsg(args[2:], stdout, stderr)
	case len(args) >= 2 && args[0] == "commits" && args[1] == "check-fix":
		return commitsCheckFix(args[2:], stdout, stderr)
	case len(args) >= 2 && args[0] == "adapter" && args[1] == "check":
		return adapterCheck(args[2:], stdout, stderr)
	case len(args) >= 2 && args[0] == "app" && args[1] == "check":
		return appCheck(args[2:], stdout, stderr)
	case len(args) >= 1 && args[0] == "board":
		return boardCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "claim":
		return claimCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "lane":
		return laneCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "hook":
		return hookCmd(args[1:], stdin, stdout, stderr)
	case len(args) >= 1 && args[0] == "brief":
		return briefCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "push":
		return pushCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "rebase":
		return rebaseCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "fetch":
		return fetchCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "wake-decision":
		return wakeDecisionCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "needs-you":
		return needsYouCmd(args[1:], stdin, stdout, stderr)
	case len(args) >= 1 && args[0] == "choke":
		return chokeCmd(args[1:], stdin, stdout, stderr)
	case len(args) >= 1 && args[0] == "status":
		return statusCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "next":
		return nextCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "tick":
		return tickCmd(args[1:], stdin, stdout, stderr)
	case len(args) >= 1 && args[0] == "in-review":
		return inReviewCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "foreman":
		return foremanCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "plan":
		return planCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "watch":
		return watchCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "issue":
		return issueCmd(args[1:], stdin, stdout, stderr)
	case len(args) >= 1 && args[0] == "labels":
		return labelsCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "automerge":
		return automergeCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "gh":
		return ghCmd(args[1:], stdin, stdout, stderr)
	case len(args) >= 1 && args[0] == "doctor":
		return doctorCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "usage":
		return usageCmd(args[1:], stdin, stdout, stderr)
	case len(args) >= 1 && args[0] == "ci-ledger":
		return ciLedgerCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "stats":
		return statsCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "token":
		return tokenCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "credential":
		return credentialCmd(args[1:], stdin, stdout, stderr)
	}
	fmt.Fprintln(stderr, usage)
	return 2
}

func commitsCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("commits check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "git repository")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 2 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	commits, err := attribution.Log(*dir, fs.Arg(0), fs.Arg(1))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	failed := 0
	for _, c := range commits {
		if err := commitmsg.Message(c.Message); err != nil {
			fmt.Fprintf(stdout, "%s: %v\n", c.SHA, err)
			failed++
		}
	}
	if failed > 0 {
		return 1
	}
	fmt.Fprintf(stdout, "commits: %d commits ok\n", len(commits))
	return 0
}

// commitsCheckMsg is the form check on the message file git hands a commit-msg hook.
func commitsCheckMsg(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	b, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if err := commitmsg.Message(commitmsg.Strip(string(b))); err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	return 0
}

func attributionCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("attribution check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var bots list
	fs.Var(&bots, "bot-email", "author email of a bot account (repeatable)")
	botsFile := fs.String("bots-file", "", "file of bot emails, one per line; # starts a comment")
	trailer := fs.String("trailer", attribution.DefaultTrailer, "trailer key a bot commit must carry")
	var coauthors list
	fs.Var(&coauthors, "coauthor", "the supervising human a bot commit may name as co-author, \"Name <email>\" or an email (repeatable; default: the adapter's attribution.human_coauthor)")
	dir := fs.String("C", ".", "git repository")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if len(coauthors) == 0 {
		a, _, err := adapter.Load(*dir)
		var none *adapter.NotFoundError
		switch {
		case errors.As(err, &none):
		case err != nil:
			fmt.Fprintln(stderr, err)
			return 2
		case a.Attribution.HumanCoauthor != "":
			coauthors = append(coauthors, a.Attribution.HumanCoauthor)
		}
	}
	for i, c := range coauthors {
		coauthors[i] = attribution.EmailOf(c)
	}
	if fs.NArg() != 2 {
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
	commits, err := attribution.Log(*dir, fs.Arg(0), fs.Arg(1))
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
	if len(bad) > 0 {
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
