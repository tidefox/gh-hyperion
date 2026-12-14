package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tidefox/gh-hyperion/internal/push"
)

const fetchUsage = `  gh-hyperion fetch [-C dir] [--ff]
      Fetches the default branch of origin's repository as the GitHub App, with a
      read-only token, into origin/<default branch>. Only that branch: origin/<lane
      branch> records what push last pushed, so fetch leaves it alone. Needs what
      push needs; into a new empty repository with origin set, it makes a clone.
      With --ff, also fast-forwards dir's checkout when it is on the default branch
      with no tracked changes; never resets or stashes. Exits 0 on success, 3 when
      --ff refuses the checkout (dirty, on another branch, detached HEAD, diverged,
      or in the middle of a git operation), 1 on a fetch error, 2 on bad usage.`

const fetchFFBlockedExit = 3

func fetchCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "the lane's repository")
	ff := fs.Bool("ff", false, "fast-forward the checkout on the default branch when clean; never reset or stash")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+fetchUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	def, err := doFetch(ctx, *dir, stdout, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "fetch:", err)
		return 1
	}
	if *ff {
		res, err := fastForward(ctx, *dir, def)
		if err != nil {
			fmt.Fprintln(stderr, "fetch:", err)
			var blocked *ffBlockedError
			if errors.As(err, &blocked) {
				return fetchFFBlockedExit
			}
			return 1
		}
		if res.moved {
			fmt.Fprintf(stdout, "fetch: fast-forwarded %s from %s to %s\n", def, short(res.before), short(res.after))
		}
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

// ffBlockedError marks a checkout that --ff refuses to touch without human intervention
// (dirty, on another branch, detached HEAD, diverged, or mid-operation). It maps to exit 3
// so the foreman can distinguish a blocked checkout from a transient fetch error.
type ffBlockedError struct{ msg string }

func (e *ffBlockedError) Error() string { return e.msg }

func ffBlocked(format string, args ...any) error {
	return &ffBlockedError{msg: fmt.Sprintf(format, args...)}
}

type ffResult struct {
	before string
	after  string
	moved  bool
}

// fastForward advances dir's checkout to refs/remotes/origin/<def> with --ff-only when dir
// is on def with no tracked changes. It runs with hooks off and no token in the environment,
// and never resets or stashes the checkout.
func fastForward(ctx context.Context, dir, def string) (ffResult, error) {
	env := push.Env(os.Environ(), [2]string{"core.hooksPath", "/dev/null"})
	git := func(args ...string) (string, error) { return push.Git(ctx, dir, env, args...) }

	bare, err := git("rev-parse", "--is-bare-repository")
	if err != nil {
		return ffResult{}, err
	}
	if bare == "true" {
		return ffResult{}, ffBlocked("cannot fast-forward a bare repository")
	}
	for _, name := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD"} {
		p, err := git("rev-parse", "--git-path", name)
		if err != nil {
			return ffResult{}, err
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		if _, err := os.Stat(p); err == nil {
			return ffResult{}, ffBlocked("checkout is in the middle of a git operation (%s exists); finish or abort it first", name)
		}
	}
	branch, err := git("symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return ffResult{}, ffBlocked("checkout is on a detached HEAD, not default branch %s", def)
	}
	if branch != def {
		return ffResult{}, ffBlocked("checkout is on branch %s, not default branch %s", branch, def)
	}
	before, err := git("rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return ffResult{}, ffBlocked("branch %s has no commits yet", def)
	}
	st, err := git("status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return ffResult{}, err
	}
	if st != "" {
		return ffResult{}, ffBlocked("checkout has tracked changes (not reset or stashed)")
	}
	target := "refs/remotes/origin/" + def
	targetSHA, err := git("rev-parse", "--verify", "--quiet", target+"^{commit}")
	if err != nil {
		return ffResult{}, err
	}
	counts, err := git("rev-list", "--left-right", "--count", "HEAD..."+target)
	if err != nil {
		return ffResult{}, err
	}
	var ahead, behind int
	if _, err := fmt.Sscanf(counts, "%d %d", &ahead, &behind); err != nil {
		return ffResult{}, fmt.Errorf("unexpected git rev-list count %q", counts)
	}
	if ahead > 0 && behind > 0 {
		return ffResult{}, ffBlocked("branch %s has diverged from origin/%s (%d ahead, %d behind; not reset)", def, def, ahead, behind)
	}
	if behind == 0 {
		return ffResult{before: before, after: before, moved: false}, nil
	}
	if _, err := git("merge", "--ff-only", "--quiet", target); err != nil {
		return ffResult{}, ffBlocked("cannot fast-forward %s to origin/%s: %v", def, def, err)
	}
	after, err := git("rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return ffResult{}, err
	}
	if after != targetSHA {
		return ffResult{}, ffBlocked("branch %s is at %s after fast-forward, expected %s", def, short(after), short(targetSHA))
	}
	return ffResult{before: before, after: after, moved: after != before}, nil
}
