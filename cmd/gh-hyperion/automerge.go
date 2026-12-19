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

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/attribution"
	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const automergeUsage = `  gh-hyperion automerge [-C dir] [--item id] <pr-number>
      Turns on GitHub's auto-merge for a pull request, as the GitHub App, with the method
      [merge] auto names in the adapter on the repository's default branch (squash, merge
      or rebase). That adapter is read from GitHub, never from -C, so a local file cannot
      switch it on; without the key the command refuses. GitHub merges the pull request
      once the branch rules are met; hyp never merges. Only a pull request that is open,
      whose head is in this repository (not a fork) and whose author is the App is armed.
      For squash, the distinct attribution trailers (Assisted-by and the supervising human's
      Co-authored-by, never an AI tool) of the pull request's commits are passed as the
      commit body so they survive the squash; the headline stays GitHub's default. Auto-merge
      already on is said and is not an error. With --item, the result (automerge or
      automerge_failed) is appended to that item's lane journal. Needs what push needs.
      Exit 0 when it is on, 1 on a refusal or an error, 2 on bad usage.`

type automergeResult struct {
	method  string
	already bool
}

func automergeCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("automerge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "the project's repository")
	item := fs.String("item", "", "board item ID to journal the result under")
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
	res, err := doAutomerge(ctx, *dir, n, stdout, stderr)
	if strings.TrimSpace(*item) != "" {
		journalAutomerge(*dir, strings.TrimSpace(*item), n, res, err, stderr)
	}
	if err != nil {
		fmt.Fprintln(stderr, "automerge:", err)
		return 1
	}
	return 0
}

// journalAutomerge records the outcome of arming auto-merge on pull request n in item's
// journal when the foreman invokes hyp automerge --item. A journal write error is a warning
// so the arming result itself stands.
func journalAutomerge(dir, item string, pr int, res automergeResult, armErr error, stderr io.Writer) {
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "automerge: warning: the journal was not written:", err)
		return
	}
	appendAutomerge(a.Project.Name, item, pr, res, armErr, stderr)
}

// appendAutomerge writes journalAutomerge's entry for a project and item already known.
func appendAutomerge(project, item string, pr int, res automergeResult, armErr error, stderr io.Writer) {
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "automerge: warning: the journal was not written:", err)
		return
	}
	jr.Now = clock
	if armErr != nil {
		_, err = jr.Append(project, item, lanerec.KindAutoMergeFailed, map[string]any{
			"pr":    pr,
			"error": clipText(oneLine(armErr.Error(), 500), 500),
		})
	} else {
		fields := map[string]any{"pr": pr, "method": res.method}
		if res.already {
			fields["already"] = true
		}
		_, err = jr.Append(project, item, lanerec.KindAutoMerge, fields)
	}
	if err != nil {
		fmt.Fprintln(stderr, "automerge: warning: the journal was not written:", err)
	}
}

// doAutomerge arms auto-merge on pull request n of dir's origin repository. Whether the
// project allows it is read from the repository on GitHub, never from a directory the
// caller names: merge.auto is the adapter's on the default branch, which a pull request
// must get past the project's own review to change. The local adapter is not consulted at
// all, or an agent could arm a project that never opted in. So the order is: mint the
// token, read the default branch's adapter and refuse without the key, and only then ask
// GitHub about the pull request, and refuse one that is not Hyperion's to arm, before the
// request that arms anything.
func doAutomerge(ctx context.Context, dir string, n int, stdout, stderr io.Writer) (automergeResult, error) {
	remote, err := push.Origin(ctx, dir)
	if err != nil {
		return automergeResult{}, err
	}
	app, err := loadApp()
	if err != nil {
		return automergeResult{}, err
	}
	inst, err := app.InstallationOn(ctx, remote.Owner, remote.Repo)
	if err != nil {
		return automergeResult{}, fmt.Errorf("%w\n%s", err, app.Explain(ctx))
	}
	gh, err := app.Mint(ctx, inst.ID, remote.Repo, map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"})
	if err != nil {
		return automergeResult{}, err
	}
	defer revoke(gh, "automerge", stderr)

	a, err := mergeAdapter(ctx, gh, remote)
	if err != nil {
		return automergeResult{}, err
	}
	return armPullRequest(ctx, gh, remote, inst.AppSlug, a, n, stdout)
}

// armPullRequest arms auto-merge on pull request n with the method of a, the adapter on the
// default branch that mergeAdapter returned, after the checks that make it Hyperion's to arm.
// gh needs contents write and pull requests write. Auto-merge already on is said, not an error.
func armPullRequest(ctx context.Context, gh *ghapp.Client, remote push.Remote, appSlug string, a *adapter.Adapter, n int, stdout io.Writer) (automergeResult, error) {
	st, err := gh.MergeState(ctx, remote.Owner, remote.Repo, n)
	if err != nil {
		return automergeResult{}, err
	}
	where := fmt.Sprintf("%s/%s#%d", remote.Owner, remote.Repo, n)
	if err := armable(st, remote, appSlug); err != nil {
		return automergeResult{}, fmt.Errorf("%s: %w", where, err)
	}
	if st.AutoMerge {
		fmt.Fprintf(stdout, "automerge: %s: auto-merge is already on\n", where)
		return automergeResult{method: a.Merge.Auto, already: true}, nil
	}
	var commitBody string
	if a.Merge.Auto == "squash" {
		commits, err := gh.PRCommits(ctx, remote.Owner, remote.Repo, n)
		if err != nil {
			return automergeResult{}, fmt.Errorf("%s: %w", where, err)
		}
		commitBody = squashBody(commits, a.Attribution)
	}
	if err := gh.EnableAutoMerge(ctx, st.ID, a.Merge.Auto, commitBody); err != nil {
		return automergeResult{}, fmt.Errorf("%s: %w", where, err)
	}
	fmt.Fprintf(stdout, "automerge: %s: auto-merge is on (%s); GitHub merges it once the branch rules are met\n", where, a.Merge.Auto)
	return automergeResult{method: a.Merge.Auto}, nil
}

// automergeOff is what mergeAdapter returns when auto-merge is off for the project: the
// default branch has no adapter, or its adapter does not set merge.auto. That is the project's
// choice and not a failure, so hyp push stays quiet about it (isAutomergeOff).
type automergeOff string

func (e automergeOff) Error() string { return string(e) }

func isAutomergeOff(err error) bool {
	var off automergeOff
	return errors.As(err, &off)
}

// mergeAdapter reads the adapter on the repository's default branch and verifies merge.auto
// is set. A default branch with no adapter, an adapter without the key, and an adapter that
// is not valid all mean auto-merge is off, and each says which.
func mergeAdapter(ctx context.Context, gh *ghapp.Client, remote push.Remote) (*adapter.Adapter, error) {
	repo, err := gh.Repo(ctx, remote.Owner, remote.Repo)
	if err != nil {
		return nil, err
	}
	where := fmt.Sprintf("the default branch (%s) of %s/%s", repo.DefaultBranch, remote.Owner, remote.Repo)
	data, err := gh.FileAt(ctx, remote.Owner, remote.Repo, adapter.FileName, repo.DefaultBranch)
	if errors.Is(err, ghapp.ErrNotFound) {
		return nil, automergeOff(fmt.Sprintf("%s has no %s, so merge.auto is not set and auto-merge is off", where, adapter.FileName))
	}
	if err != nil {
		return nil, err
	}
	// The name is only for the messages; the checks are those of adapter.Load.
	a, err := adapter.Parse(data, "/"+remote.Repo+"/"+adapter.FileName)
	if err != nil {
		return nil, fmt.Errorf("the adapter on %s is not valid, so merge.auto is unknown: %w", where, err)
	}
	if a.Merge.Auto == "" {
		return nil, automergeOff(fmt.Sprintf(`merge.auto is not set in the adapter on %s, so auto-merge is off for this project; set [merge] auto = "squash", "merge" or "rebase" there to allow it`, where))
	}
	return a, nil
}

// squashBody collects the distinct attribution trailers (attr.Trailer, default Assisted-by)
// and allowed Co-authored-by trailers of commits, in order of first appearance (tools first,
// then co-authors). By ADR 0009, a bot's commit names no co-author but the supervising human
// (attr.HumanCoauthor, matched by email without case); with none set, no Co-authored-by is
// kept, so an AI tool never lands as a co-author on the squash commit.
func squashBody(commits []ghapp.PRCommit, attr adapter.Attribution) string {
	key := attr.Trailer
	if key == "" {
		key = attribution.DefaultTrailer
	}
	var humanEmail string
	if attr.HumanCoauthor != "" {
		humanEmail = strings.ToLower(attribution.EmailOf(attr.HumanCoauthor))
	}
	var tools, coauthors []string
	seenTool := map[string]bool{}
	seenCoauthor := map[string]bool{}
	for _, c := range commits {
		for _, t := range attribution.Trailers(c.Message) {
			switch {
			case strings.EqualFold(t.Key, key):
				if t.Value == "" {
					continue
				}
				norm := strings.ToLower(t.Value)
				if !seenTool[norm] {
					seenTool[norm] = true
					tools = append(tools, key+": "+t.Value)
				}
			case strings.EqualFold(t.Key, "Co-authored-by"):
				if humanEmail == "" {
					continue
				}
				email := strings.ToLower(trailerEmail(t.Value))
				if email == "" || email != humanEmail || seenCoauthor[email] {
					continue
				}
				seenCoauthor[email] = true
				coauthors = append(coauthors, "Co-authored-by: "+t.Value)
			}
		}
	}
	return strings.Join(append(tools, coauthors...), "\n")
}

// trailerEmail returns the address inside "<...>" in s, or "" when s has none or it holds
// whitespace or nested angle brackets.
func trailerEmail(s string) string {
	i := strings.IndexByte(s, '<')
	if i < 0 {
		return ""
	}
	rest := s[i+1:]
	j := strings.IndexByte(rest, '>')
	if j <= 0 {
		return ""
	}
	addr := rest[:j]
	if strings.ContainsAny(addr, " \t\r\n<>") {
		return ""
	}
	return addr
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
