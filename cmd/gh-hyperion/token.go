package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tidefox/gh-hyperion/internal/push"
)

const tokenUsage = `  gh-hyperion token [-C dir] [-R owner/repo]
      Prints an installation token of the GitHub App for one repository (-R, else origin of
      -C) and nothing else, for the gh wrapper: GH_TOKEN=$(hyp token) gh "$@". It holds
      issues write and pull requests, contents, checks, statuses and actions read, so GitHub
      refuses an approval, a merge and a push made with it. It is served from a private cache for
      up to about fifty minutes. It refuses to print to a terminal.`

// tokenCmd is `hyp token`: a token for one process to put in GH_TOKEN. The write door is
// narrower than the git helper's in contents and wider in pull requests and issues (see
// tokenPerms); `hyp gh --` stays the read-only door.
func tokenCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("token", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "the repository, for its origin")
	repoFlag := fs.String("R", "", "owner/repo, instead of origin")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+tokenUsage)
		return 2
	}
	if f, ok := stdout.(*os.File); ok {
		if fi, err := f.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
			fmt.Fprintln(stderr, "token: refusing to print a token to a terminal; use it in a command: GH_TOKEN=$(hyp token) gh ...")
			return 2
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var remote push.Remote
	if *repoFlag != "" {
		m := ghRepoName.FindStringSubmatch(*repoFlag)
		if m == nil || m[2] == "." || m[2] == ".." {
			fmt.Fprintf(stderr, "token: -R %q is not owner/repo\n", *repoFlag)
			return 2
		}
		remote = push.Remote{Owner: m[1], Repo: m[2]}
	} else {
		var err error
		if remote, err = push.Origin(ctx, *dir); err != nil {
			fmt.Fprintln(stderr, "token:", err)
			return 1
		}
	}
	tok, err := hostToken(ctx, remote, tokenPerms, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "token:", err)
		return 1
	}
	fmt.Fprintln(stdout, tok)
	return 0
}
