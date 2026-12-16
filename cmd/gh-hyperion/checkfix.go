package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/tidefox/gh-hyperion/internal/checkfix"
)

const checkfixUsage = `  gh-hyperion commits check-fix [-C dir] <base> <head>
      Checks every non-merge fix commit in base..head: in a temporary worktree it
      restores the commit's non-test files to their parent state and runs go test on
      the packages the commit touched, expecting at least one failure. A fix commit
      with no test file changed, or whose tests pass without the fix, fails (exit 1).
      A commit that cannot be built without the fix is reported, not failed. Exit 0
      when no fix commit fails, 1 when any fails, 2 on bad usage or a tool error.`

// checkfixWait bounds a whole check-fix run.
const checkfixWait = 15 * time.Minute

func commitsCheckFix(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("commits check-fix", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "git repository")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 2 {
		fmt.Fprintln(stderr, "usage:\n"+checkfixUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), checkfixWait)
	defer cancel()

	results, err := checkfix.Check(ctx, *dir, rest[0], rest[1])
	if err != nil {
		fmt.Fprintln(stderr, "commits check-fix:", err)
		return 2
	}
	var passed, failed, unbuildable int
	for _, r := range results {
		switch r.Status {
		case checkfix.StatusPass:
			passed++
		case checkfix.StatusUnbuildable:
			unbuildable++
			if r.Reason != "" {
				fmt.Fprintf(stdout, "%s: cannot build without the fix: %s\n", r.SHA, r.Reason)
			} else {
				fmt.Fprintf(stdout, "%s: cannot build without the fix\n", r.SHA)
			}
		case checkfix.StatusFail:
			failed++
			fmt.Fprintf(stdout, "%s: %s\n", r.SHA, r.Reason)
		}
	}
	if failed > 0 {
		return 1
	}
	if unbuildable > 0 {
		fmt.Fprintf(stdout, "commits check-fix: %d ok, %d unbuildable\n", passed, unbuildable)
		return 0
	}
	fmt.Fprintf(stdout, "commits check-fix: %d fix commits ok\n", passed)
	return 0
}
