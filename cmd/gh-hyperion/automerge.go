package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const automergeUsage = `  gh-hyperion automerge [-C dir] <pr-number>
      Turns on GitHub's auto-merge for a pull request, as the GitHub App, with the method
      the adapter's [merge] auto names (squash, merge or rebase). Without that key it
      refuses. GitHub merges the pull request once the branch rules are met; hyp never
      merges. Only a pull request that is open, whose head is in this repository (not a
      fork) and whose author is the App; a person's pull request is not ours to arm.
      Auto-merge already on is said and is not an error. Needs what push needs. Exit 0
      when it is on, 1 on a refusal or an error, 2 on bad usage.`

func automergeCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("automerge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "the project's repository")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+automergeUsage)
		return 2
	}
	n, err := strconv.Atoi(rest[0])
	if err != nil || n < 1 {
		fmt.Fprintf(stderr, "automerge: %q is not a pull request number\nusage:\n%s\n", rest[0], automergeUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := doAutomerge(ctx, *dir, n, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "automerge:", err)
		return 1
	}
	return 0
}

// doAutomerge arms auto-merge on pull request n of dir's origin repository. Everything the
// adapter and the arguments can refuse is refused before a token exists; what only GitHub
// knows (the head, the author, the state) is read with the token, and refused before the
// request that arms anything.
func doAutomerge(ctx context.Context, dir string, n int, stdout, stderr io.Writer) error {
	a, _, err := governingAdapter(dir)
	if err != nil {
		return fmt.Errorf("the adapter cannot be read, so merge.auto is unknown: %w", err)
	}
	if a == nil {
		return errors.New("there is no adapter, so merge.auto is not set and auto-merge is off")
	}
	method := a.Merge.Auto
	if method == "" {
		return errors.New(`merge.auto is not set in the adapter, so auto-merge is off for this project; set [merge] auto = "squash", "merge" or "rebase" to allow it`)
	}
	remote, err := push.Origin(ctx, dir)
	if err != nil {
		return err
	}
	app, err := loadApp()
	if err != nil {
		return err
	}
	inst, err := app.InstallationOn(ctx, remote.Owner, remote.Repo)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, app.Explain(ctx))
	}
	gh, err := app.Mint(ctx, inst.ID, remote.Repo, map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"})
	if err != nil {
		return err
	}
	defer revoke(gh, "automerge", stderr)

	st, err := gh.MergeState(ctx, remote.Owner, remote.Repo, n)
	if err != nil {
		return err
	}
	where := fmt.Sprintf("%s/%s#%d", remote.Owner, remote.Repo, n)
	if err := armable(st, remote, inst.AppSlug); err != nil {
		return fmt.Errorf("%s: %w", where, err)
	}
	if st.AutoMerge {
		fmt.Fprintf(stdout, "automerge: %s: auto-merge is already on\n", where)
		return nil
	}
	if err := gh.EnableAutoMerge(ctx, st.ID, method); err != nil {
		return fmt.Errorf("%s: %w", where, err)
	}
	fmt.Fprintf(stdout, "automerge: %s: auto-merge is on (%s); GitHub merges it once the branch rules are met\n", where, method)
	return nil
}

// armable says why a pull request is not Hyperion's to arm: it is not open, its head is
// another repository's (a fork), or its author is not the App. The App is the author when
// GraphQL gives the login of a Bot that is the App's slug, or the login is the slug and
// "[bot]", which only a bot account can be called: a person who registered the slug as a
// user name is not the App.
func armable(st ghapp.MergeState, remote push.Remote, appSlug string) error {
	if st.State != "OPEN" {
		return fmt.Errorf("it is %s, not open", strings.ToLower(st.State))
	}
	if want := remote.Owner + "/" + remote.Repo; !strings.EqualFold(st.HeadRepo, want) {
		if st.HeadRepo == "" {
			return errors.New("its head repository is gone, so it is not a branch of this repository")
		}
		return fmt.Errorf("its head is in %s, not %s: a fork's pull request is not ours to arm", st.HeadRepo, want)
	}
	if appSlug == "" {
		return errors.New("the installation does not name the App, so its pull requests cannot be told from a person's")
	}
	login := strings.ToLower(st.Author)
	slug := strings.ToLower(appSlug)
	if login == slug+"[bot]" || (st.AuthorIsBot && login == slug) {
		return nil
	}
	return fmt.Errorf("its author is %q, not the App (%s[bot]): a person's pull request is not ours to arm", st.Author, appSlug)
}
