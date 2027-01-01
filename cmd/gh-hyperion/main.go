// Command gh-hyperion runs coding agents on a project. Run it as `gh hyperion`, on its
// own, or through the short alias `hyp`.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/attribution"
	"github.com/tidefox/gh-hyperion/internal/commitmsg"
)

const usage = `usage:
` + bareUsage + "\n" + attributionUsage + `
  gh-hyperion commits check [-C dir] <base> <head>
      Checks the form of every non-merge commit message in base..head: a
      conventional-commit subject of at most 256 characters, a blank line after
      it, and no emoji.
  gh-hyperion commits check-msg <file>
      Checks one commit message the same way, as the commit-msg hook does: exit 1 with
      the reason when it fails. Comment lines (#) and leading blank lines are ignored.
` + checkfixUsage + "\n" + initUsage + "\n" + adapterUsage + "\n" + boardUsage + "\n" + pushUsage + "\n" + rebaseUsage + "\n" + fetchUsage + "\n" + appUsage + "\n" + watchUsage + "\n" + wakeUsage + "\n" + needsYouUsage + "\n" + rulingUsage + "\n" + followUpsUsage + "\n" + chokeUsage + "\n" + foremanUsage + "\n" + nextUsage + "\n" + planUsage + "\n" + automergeUsage + "\n" + reviewerUsage + "\n" + issueUsage + "\n" + labelsUsage + "\n" + ghUsage + "\n" + tokenUsage + "\n" + credentialUsage + "\n" + doctorUsage + "\n" + homeUsage + "\n" + usageUsage + "\n" + paceUsage + "\n" + ciLedgerUsage + "\n" + statsUsage + "\n" + uiUsage + "\n" + harnessUsage + "\n" + settingsUsage

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

func run(args []string, stdout, stderr io.Writer) int {
	return runWith(args, os.Stdin, stdout, stderr)
}

type command struct {
	name string
	subs []string // nil when the first argument is not a subcommand
}

// commands names what runWith and the commands under it dispatch, for the short answer
// to a mistyped one.
var commands = []command{
	{"adapter", []string{"check"}},
	{"app", []string{"check"}},
	{"attribution", []string{"check"}},
	{"automerge", nil},
	{"board", []string{"list", "add", "move", "convert", "setup", "archive", "migrate", "edit", "split", "block", "unblock", "apply"}},
	{"brief", nil},
	{"choke", nil},
	{"ci-ledger", nil},
	{"claim", nil},
	{"commits", []string{"check", "check-msg", "check-fix"}},
	{"credential", []string{"get", "store", "erase"}},
	{"doctor", nil},
	{"fetch", nil},
	{"follow-ups", []string{"add", "drop"}},
	{"foreman", []string{"run", "start", "stop", "show", "pause", "halt", "resume", "can-claim"}},
	{"gh", nil},
	{"harness", []string{"setup"}},
	{"home", []string{"move"}},
	{"hook", []string{"heartbeat", "no-wait", "verify", "conductor-guard"}},
	{"in-review", nil},
	{"init", nil},
	{"issue", []string{"create", "edit", "close", "reopen", "comment"}},
	{"labels", []string{"sync"}},
	{"lane", []string{"headless", "start", "tail", "record", "sweep", "park", "resume", "review-wake", "escalate", "fresh-session", "report", "say", "hold", "release", "stop", "override", "done"}},
	{"needs-you", nil},
	{"next", nil},
	{"pace", nil},
	{"plan", nil},
	{"push", nil},
	{"rebase", nil},
	{"reviewer", nil},
	{"ruling", nil},
	{"settings", []string{"set"}},
	{"stats", nil},
	{"status", nil},
	{"tick", nil},
	{"token", nil},
	{"ui", nil},
	{"usage", []string{"record", "show"}},
	{"wake-decision", nil},
	{"watch", nil},
}

// unknown answers a command or subcommand that does not exist in a few lines, and says
// whether it did. Everything else is left to the dispatch.
func unknown(args []string, stderr io.Writer) bool {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "-help" || args[0] == "--help" {
		return false
	}
	what, name, names := "command", args[0], []string(nil)
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == args[0] })
	switch {
	case i < 0:
		for _, c := range commands {
			names = append(names, c.name)
		}
	case commands[i].subs == nil || len(args) < 2 || strings.HasPrefix(args[1], "-") || slices.Contains(commands[i].subs, args[1]):
		return false
	default:
		what, name, names = args[0]+" subcommand", args[1], commands[i].subs
	}
	// The name is cut so a pasted blob does not come back whole.
	fmt.Fprintf(stderr, "unknown %s %.64q\n%ss: %s\nRun 'hyp --help' for the usage.\n",
		what, name, what, strings.Join(names, ", "))
	return true
}

// runWith is run with a standard input, which only the hooks read.
func runWith(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if unknown(args, stderr) {
		return 2
	}
	switch {
	case len(args) == 0:
		return bareCmd(stdout, stderr)
	case len(args) >= 2 && args[0] == "attribution" && args[1] == "check":
		return attributionCheck(args[2:], stdout, stderr)
	case len(args) >= 2 && args[0] == "commits" && args[1] == "check":
		return commitsCheck(args[2:], stdout, stderr)
	case len(args) >= 2 && args[0] == "commits" && args[1] == "check-msg":
		return commitsCheckMsg(args[2:], stdout, stderr)
	case len(args) >= 2 && args[0] == "commits" && args[1] == "check-fix":
		return commitsCheckFix(args[2:], stdout, stderr)
	case len(args) >= 1 && args[0] == "init":
		return initCmd(args[1:], stdout, stderr)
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
	case len(args) >= 1 && args[0] == "follow-ups":
		return followUpsCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "ruling":
		return rulingCmd(args[1:], stdin, stdout, stderr)
	case len(args) >= 1 && args[0] == "choke":
		return chokeCmd(args[1:], stdin, stdout, stderr)
	case len(args) >= 1 && args[0] == "status":
		return statusCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "ui":
		return uiCmd(args[1:], stdout, stderr)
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
	case len(args) >= 1 && args[0] == "settings":
		return settingsCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "harness":
		return harnessCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "reviewer":
		return reviewerCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "gh":
		return ghCmd(args[1:], stdin, stdout, stderr)
	case len(args) >= 1 && args[0] == "doctor":
		return doctorCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "home":
		return homeCmd(args[1:], stdout, stderr)
	case len(args) >= 1 && args[0] == "usage":
		return usageCmd(args[1:], stdin, stdout, stderr)
	case len(args) >= 1 && args[0] == "pace":
		return paceCmd(args[1:], stdout, stderr)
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
