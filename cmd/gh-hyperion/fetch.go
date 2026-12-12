package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/tidefox/gh-hyperion/internal/push"
)

const fetchUsage = `  gh-hyperion fetch [-C dir]
      Fetches the default branch of origin's repository as the GitHub App, with a
      read-only token, into origin/<default branch>. Only that branch: origin/<lane
      branch> records what push last pushed, so fetch leaves it alone. Needs what
      push needs; into a new empty repository with origin set, it makes a clone.`

func fetchCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "the lane's repository")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+fetchUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if _, err := doFetch(ctx, *dir, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "fetch:", err)
		return 1
	}
	return 0
}

// doFetch fetches only the default branch and returns its name. A lane branch's remote-tracking ref is push's
// lease for --force: moving it to what is on GitHub now would let a forced push drop a
// commit someone else added to the pull request.
func doFetch(ctx context.Context, dir string, stdout, stderr io.Writer) (string, error) {
	remote, err := push.Origin(ctx, dir)
	if err != nil {
		return "", err
	}
	app, err := loadApp()
	if err != nil {
		return "", err
	}
	inst, err := app.Installation(ctx, remote.Owner, remote.Repo)
	if err != nil {
		return "", fmt.Errorf("%w\n%s", err, app.Explain(ctx))
	}
	gh, err := app.Mint(ctx, inst, remote.Repo, map[string]string{"contents": "read", "metadata": "read"})
	if err != nil {
		return "", err
	}
	defer revoke(gh, "fetch", stderr)
	repo, err := gh.Repo(ctx, remote.Owner, remote.Repo)
	if err != nil {
		return "", err
	}
	stage, err := push.NewFetchStage(ctx, dir, repo.DefaultBranch)
	if err != nil {
		return "", err
	}
	defer stage.Close()
	if err := stage.Fetch(ctx, pushURL(remote), gh.GitAuthHeader()); err != nil {
		return "", err
	}
	if err := stage.Deliver(ctx, dir); err != nil {
		return "", err
	}
	head, err := stage.Head(ctx)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(stdout, "fetch: %s/%s %s -> origin/%s at %s\n", remote.Owner, remote.Repo, repo.DefaultBranch, repo.DefaultBranch, head)
	return repo.DefaultBranch, nil
}
