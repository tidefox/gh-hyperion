package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/attribution"
	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const pushUsage = `  gh-hyperion push [-C dir] [--force] [--title t] [--body-file f] [--no-pr] [--reopen-pr]
      Pushes the checked-out branch as the GitHub App and opens its pull request
      if none is open. Needs HYPERION_APP_ID; the key is HYPERION_APP_KEY, else
      $XDG_CONFIG_HOME/hyperion/app.pem. Never pushes the default branch. Before pushing,
      it looks up every pull request whose head is this branch, open or not, and refuses
      with nothing pushed when one already merged (always: start a new branch from a fresh
      base), when one closed without merging unless --reopen-pr is passed (and none is
      open), or (unless --no-pr) when the branch adds no commits to the default branch. In
      a lane, with a pull request to open, it first runs commands.pre_pr (read from the
      project's main checkout, run in the worktree, within deadlines.lane_turn_minutes); if
      that fails, nothing is pushed and the failure is journaled as pre_pr_failed. In a
      lane, a pull request opened with no body gets "Closes owner/name#N" for the lane's
      issue (same repository only) and a line naming the lane; a --body-file body is kept,
      with that line added only if it does not already close the issue. Then commands.scan,
      if the project sets one, reads the title and the body (before any token exists); if it
      fails, nothing is pushed. In a lane the scan is the project root's; outside one it
      is the adapter at -C, or none, so there it is the caller's choice, not a boundary.
      An open pull request is not rewritten. With review.reviewers or review.teams in the
      adapter (read like pre_pr), push asks them to review when it opens a pull request and
      again each time it updates one, forced or not, never the App or the author; a request
      that fails is a warning and the push stands. Before any token, every commit the push
      adds (on HEAD, on no ref of origin) must pass the attribution check with the policy
      of that same adapter (attribution.bots, trailer, human_coauthor), or nothing is pushed.`

// pushURL is where a push goes, and apiBase the REST API; tests point them at fakes. Neither
// comes from the environment: the API base receives the App's JWT, which can mint any token
// the App can.
var (
	pushURL = func(r push.Remote) string { return r.URL() }
	apiBase = ghapp.DefaultAPI
)

func pushCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("push", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "the lane's repository")
	force := fs.Bool("force", false, "replace a rebased branch, only if the remote is still what hyp last pushed")
	title := fs.String("title", "", "pull request title (default: the subject of HEAD)")
	bodyFile := fs.String("body-file", "", "file holding the pull request body")
	noPR := fs.Bool("no-pr", false, "push only")
	reopenPR := fs.Bool("reopen-pr", false, "push and open a new pull request even if an earlier one closed without merging")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+pushUsage)
		return 2
	}
	opts := pushOptions{
		dir:      *dir,
		force:    *force,
		title:    *title,
		bodyFile: *bodyFile,
		noPR:     *noPR,
		reopenPR: *reopenPR,
	}
	// No limit here: the pre_pr check has the adapter's, and the push after it has pushTimeout.
	if err := doPushOptions(context.Background(), opts, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "push:", err)
		return 1
	}
	return 0
}

type pushOptions struct {
	dir      string
	force    bool
	title    string
	bodyFile string
	noPR     bool
	reopenPR bool
}

// minuteUnit is what a minute of the adapter's deadlines is; a test shortens it.
var minuteUnit = time.Minute

// pushTimeout bounds the push and the pull request, which start once pre_pr has passed.
const pushTimeout = 5 * time.Minute

func doPush(ctx context.Context, dir string, force bool, title, bodyFile string, noPR bool, stdout, stderr io.Writer) error {
	return doPushOptions(ctx, pushOptions{dir: dir, force: force, title: title, bodyFile: bodyFile, noPR: noPR}, stdout, stderr)
}

func doPushOptions(ctx context.Context, opts pushOptions, stdout, stderr io.Writer) (err error) {
	dir, force, title, bodyFile, noPR, reopenPR := opts.dir, opts.force, opts.title, opts.bodyFile, opts.noPR, opts.reopenPR
	var pushed pushRecord
	defer func() { journalPush(dir, &pushed, err, stderr) }()
	branch, err := push.Branch(ctx, dir)
	if err != nil {
		return err
	}
	remote, err := push.Origin(ctx, dir)
	if err != nil {
		return err
	}
	if title == "" && !noPR {
		if title, err = push.Subject(ctx, dir); err != nil {
			return err
		}
	}
	var body string
	if bodyFile != "" && !noPR {
		b, err := os.ReadFile(bodyFile)
		if err != nil {
			return err
		}
		body = string(b)
	}
	// What the pull request says is settled before anything leaves this machine, so a lane
	// record that cannot be read stops the push and not just its description.
	if !noPR {
		if body, err = laneBody(dir, remote, body); err != nil {
			return err
		}
	}

	// The project's own check, before anything leaves this machine and before any token
	// exists: it runs code the lane wrote. A push with no pull request to open skips it.
	if !noPR {
		fail, err := runPrePR(ctx, dir, stdout)
		if err != nil {
			return err
		}
		if fail != nil {
			pushed.prePR, pushed.branch = fail, branch
			return errors.New(fail.message())
		}
		// The title and the body are what GitHub will show, so the project's filter sees
		// them, once, as they will be sent: the project's command, before any token.
		if err := scanTexts(ctx, dir, []string{scanPRTitle, scanPRBody}, []string{title, body}); err != nil {
			return err
		}
	}
	// The project's attribution policy holds for every commit this push adds, in a lane or
	// not, before any token exists.
	if err := checkAttribution(dir); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()

	// Copy the branch out of the lane's repository before any token exists.
	stage, err := push.NewStage(ctx, dir, branch)
	if err != nil {
		return err
	}
	defer stage.Close()

	app, err := loadApp()
	if err != nil {
		return err
	}
	inst, err := app.InstallationOn(ctx, remote.Owner, remote.Repo)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, app.Explain(ctx))
	}

	base, head, err := pushBranch(ctx, app, inst.ID, remote, dir, branch, stage, force, noPR, reopenPR, stderr)
	if err != nil {
		return err
	}
	pushed.sha, pushed.branch = head, branch
	fmt.Fprintf(stdout, "push: %s -> %s/%s\n", branch, remote.Owner, remote.Repo)
	if noPR {
		return nil
	}

	// Opening a pull request reads both branches: without contents read, GitHub answers
	// "not all refs are readable". Read only: this token cannot push.
	pr, err := app.Mint(ctx, inst.ID, remote.Repo, map[string]string{"pull_requests": "write", "contents": "read", "metadata": "read"})
	if err != nil {
		return err
	}
	defer revoke(pr, "push", stderr)
	open, err := pr.OpenPR(ctx, remote.Owner, remote.Repo, branch)
	if err != nil {
		return err
	}
	if open == nil {
		if open, err = pr.CreatePR(ctx, remote.Owner, remote.Repo, branch, base, title, body); err != nil {
			return err
		}
		pushed.pr, pushed.url = open.Number, open.URL
		fmt.Fprintf(stdout, "push: opened #%d %s\n", open.Number, open.URL)
		requestReview(ctx, pr, dir, remote, open, inst.AppSlug, &pushed, stdout, stderr)
		return nil
	}
	pushed.pr, pushed.url = open.Number, open.URL
	fmt.Fprintf(stdout, "push: updated #%d %s\n", open.Number, open.URL)
	// The commits are up, so the reviewers are asked again: one who has reviewed is not told of
	// a new push by GitHub unless asked.
	requestReview(ctx, pr, dir, remote, open, inst.AppSlug, &pushed, stdout, stderr)
	return nil
}

// checkAttribution runs the attribution check (ADR 0001) on the commits HEAD holds that no
// ref of origin does, with the policy of the adapter that governs dir: its bots, trailer and
// human_coauthor. No adapter, attribution turned off or no bots: nothing to check.
func checkAttribution(dir string) error {
	a, _, err := governingAdapter(dir)
	if err != nil {
		return fmt.Errorf("the attribution policy cannot be read: %w", err)
	}
	if a == nil || !a.Attribution.Enabled || len(a.Attribution.Bots) == 0 {
		return nil
	}
	p := attribution.Policy{BotEmails: a.Attribution.Bots, Trailer: a.Attribution.Trailer}
	if a.Attribution.HumanCoauthor != "" {
		p.Coauthors = []string{attribution.EmailOf(a.Attribution.HumanCoauthor)}
	}
	commits, err := attribution.Unpushed(dir, "HEAD", "origin")
	if err != nil {
		return err
	}
	bad := attribution.Check(p, commits)
	if len(bad) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("refusing to push: commits break the project's attribution policy (amend them; the commit-msg hook writes the trailers):")
	for _, v := range bad {
		b.WriteString("\n  " + v.String())
	}
	return errors.New(b.String())
}

// reviewTargets are the users and teams to ask: the adapter's review.reviewers and
// review.teams, without the App itself and without the pull request's author, whom GitHub
// refuses to ask. A login is compared without regard to case and without a "[bot]" suffix.
func reviewTargets(a *adapter.Adapter, appSlug, author string) (users, teams []string) {
	if a == nil {
		return nil, nil
	}
	bare := func(s string) string { return strings.TrimSuffix(strings.ToLower(s), "[bot]") }
	for _, r := range a.Review.Reviewers {
		if (appSlug != "" && bare(r) == bare(appSlug)) || (author != "" && bare(r) == bare(author)) {
			continue
		}
		users = append(users, r)
	}
	return users, a.Review.Teams
}

// requestReview asks the adapter's reviewers to review pull request pr, which push has just
// opened or updated, with the token push already holds for the pull request. The adapter is
// read as pre_pr is: in a lane from the project root the lane record names, else from -C. A
// project with no review.reviewers or review.teams, and no adapter, asks nobody. A request
// that fails is a warning, on stderr and in the journal: the commits are already up.
func requestReview(ctx context.Context, gh *ghapp.Client, dir string, remote push.Remote, pr *ghapp.PR, appSlug string, p *pushRecord, stdout, stderr io.Writer) {
	warn := func(err error) {
		p.reviewErr = err.Error()
		fmt.Fprintln(stderr, "push: warning: review was not requested:", err)
	}
	a, _, err := governingAdapter(dir)
	if err != nil {
		warn(fmt.Errorf("the adapter cannot be read: %w", err))
		return
	}
	users, teams := reviewTargets(a, appSlug, pr.Author())
	if len(users) == 0 && len(teams) == 0 {
		return
	}
	if err := gh.RequestReviewers(ctx, remote.Owner, remote.Repo, pr.Number, users, teams); err != nil {
		warn(err)
		return
	}
	for _, t := range teams {
		users = append(users, "team "+t)
	}
	p.reviewers = users
	fmt.Fprintf(stdout, "push: requested review from %s\n", strings.Join(users, ", "))
}

// prePRFailure is a commands.pre_pr that did not pass, for the journal and the error.
type prePRFailure struct {
	sha, command, why, output string
	exit                      int
	timedOut                  bool
}

// Output limits, as the Stop hook's verify has them: what the journal keeps, what the error
// shows. Both keep the end of the output, where a check says why it failed.
const (
	prePRJournalOutput = 8000
	prePRErrorOutput   = 4000
)

func (f *prePRFailure) reason() string {
	return fmt.Sprintf("`%s` failed before the pull request was opened (%s): run it in the worktree, fix what it reports, commit, and end your turn", oneLine(f.command, 200), f.why)
}

func (f *prePRFailure) message() string {
	return fmt.Sprintf("commands.pre_pr failed, so nothing was pushed: %s\nthe end of its output:\n%s", f.reason(), tailText(f.output, prePRErrorOutput))
}

// runPrePR runs the adapter's commands.pre_pr for the lane that holds dir, in its worktree.
// Outside a lane, or for a project that leaves pre_pr out, it does nothing. Like verify, it
// is Hyperion's check and not the lane's: the adapter is read from the project's main
// checkout named by the record in the state directory, never from the worktree the agent
// controls, and the command runs with no GitHub credential in its environment. A failed
// check returns a *prePRFailure; an error is a check that could not be set up, which stops
// the push too.
func runPrePR(ctx context.Context, dir string, stdout io.Writer) (*prePRFailure, error) {
	jr, err := journal.New("")
	if err != nil {
		return nil, err
	}
	rec, err := lanerec.FindState(jr, dir)
	if errors.Is(err, lanerec.ErrNoLane) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if rec.Root == "" {
		return nil, errors.New("the lane record has no project root, so commands.pre_pr cannot be read; claim the lane again")
	}
	a, _, err := adapter.Load(rec.Root)
	if err != nil {
		return nil, fmt.Errorf("the adapter cannot be loaded, so commands.pre_pr cannot be read: %w", err)
	}
	command := a.Commands.PrePR
	if command == "" {
		return nil, nil
	}
	env := lane.LaneEnv(os.Environ())
	sha, err := push.Git(ctx, rec.Worktree, push.Env(os.Environ()), "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	timeout := time.Duration(a.Deadlines.LaneTurnMinutes) * minuteUnit
	fmt.Fprintf(stdout, "push: running commands.pre_pr: %s\n", oneLine(command, 200))
	out, code, timedOut := hook.ShellEnv(ctx, rec.Worktree, command, env, timeout)
	if code == 0 && !timedOut {
		return nil, nil
	}
	why := fmt.Sprintf("exit code %d", code)
	if timedOut {
		why = "it did not finish within " + timeout.String()
	}
	return &prePRFailure{sha: sha, command: command, why: why, output: strings.TrimRight(out, "\n"), exit: code, timedOut: timedOut}, nil
}

// checkBranchPRs refuses a branch whose pull request already merged (always) or closed
// without merging (unless reopenPR is set, or an open pull request already exists).
func checkBranchPRs(branch string, prs []ghapp.PR, reopenPR bool) error {
	var open, closed *ghapp.PR
	for i := range prs {
		p := &prs[i]
		if p.Merged() {
			return fmt.Errorf("refusing to push %s: pull request #%d (%s) already merged; the work is merged, start a new branch from a fresh base", branch, p.Number, p.URL)
		}
		if p.State == "open" && open == nil {
			open = p
		}
		if p.State != "open" && closed == nil {
			closed = p
		}
	}
	if open == nil && closed != nil && !reopenPR {
		return fmt.Errorf("refusing to push %s: pull request #%d (%s) was closed without merging; pass --reopen-pr to push and open a new pull request", branch, closed.Number, closed.URL)
	}
	return nil
}

// addsToBase reports whether head adds at least one commit to remote branch base on url.
// It checks against GitHub's tip of base without modifying dir: equal SHAs are empty at
// once; if dir already holds base's commit, ancestry is checked locally; otherwise base is
// fetched into a throwaway stage so ancestry is checked against the real remote tip.
func addsToBase(ctx context.Context, dir, url, authHeader, base, head string) (bool, error) {
	baseStage, err := push.NewFetchStage(ctx, dir, base)
	if err != nil {
		return false, err
	}
	defer baseStage.Close()
	baseSHA, err := baseStage.RemoteHead(ctx, url, authHeader)
	if err != nil {
		return false, err
	}
	if baseSHA == "" {
		return true, nil
	}
	if head == baseSHA {
		return false, nil
	}
	clean := push.Env(os.Environ())
	if _, err := push.Git(ctx, dir, clean, "cat-file", "-e", baseSHA+"^{commit}"); err == nil {
		if _, err := push.Git(ctx, dir, clean, "merge-base", "--is-ancestor", head, baseSHA); err == nil {
			return false, nil
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return true, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err := baseStage.Fetch(ctx, url, authHeader); err != nil {
		return false, err
	}
	tmp, err := os.MkdirTemp("", "hyp-base-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	format, err := push.Git(ctx, dir, clean, "rev-parse", "--show-object-format")
	if err != nil {
		return false, err
	}
	if _, err := push.Git(ctx, tmp, clean, "init", "--quiet", "--bare", "--template=", "--object-format="+format); err != nil {
		return false, err
	}
	if err := baseStage.Deliver(ctx, tmp); err != nil {
		return false, err
	}
	if _, err := push.Git(ctx, tmp, clean, "cat-file", "-e", head+"^{commit}"); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return true, nil
	}
	if _, err := push.Git(ctx, tmp, clean, "merge-base", "--is-ancestor", head, "refs/remotes/origin/"+base); err == nil {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return true, nil
}

// pushBranch pushes the staged branch with a token that can write contents and read pull
// requests, revoked as soon as the push is done, and returns the repository's default branch
// and the commit pushed. Before pushing it checks every pull request on the branch (merged,
// or closed without --reopen-pr) and, when a pull request will be opened, that the branch
// adds commits to the default branch. With force, the lease is the commit hyp last pushed
// from this branch, so a commit someone else added to the pull request since is never dropped.
func pushBranch(ctx context.Context, app *ghapp.App, inst int64, remote push.Remote, dir, branch string, stage *push.Stage, force, noPR, reopenPR bool, stderr io.Writer) (defaultBranch, head string, err error) {
	gh, err := app.Mint(ctx, inst, remote.Repo, map[string]string{"contents": "write", "pull_requests": "read", "metadata": "read"})
	if err != nil {
		return "", "", err
	}
	defer revoke(gh, "push", stderr)
	repo, err := gh.Repo(ctx, remote.Owner, remote.Repo)
	if err != nil {
		return "", "", err
	}
	if branch == repo.DefaultBranch {
		return "", "", fmt.Errorf("refusing to push %s, the default branch: a lane pushes only its own branch", branch)
	}
	prs, err := gh.BranchPRs(ctx, remote.Owner, remote.Repo, branch)
	if err != nil {
		return "", "", err
	}
	if err := checkBranchPRs(branch, prs, reopenPR); err != nil {
		return "", "", err
	}
	head, err = stage.Head(ctx)
	if err != nil {
		return "", "", err
	}
	url := pushURL(remote)
	if !noPR {
		adds, err := addsToBase(ctx, dir, url, gh.GitAuthHeader(), repo.DefaultBranch, head)
		if err != nil {
			return "", "", err
		}
		if !adds {
			return "", "", fmt.Errorf("refusing to push %s: it adds no commits to %s (a pull request would be empty)", branch, repo.DefaultBranch)
		}
	}
	var lease string
	if force {
		at, err := stage.RemoteHead(ctx, url, gh.GitAuthHeader())
		if err != nil {
			return "", "", err
		}
		if at != "" {
			if lease = push.Pushed(ctx, dir, branch); lease == "" {
				return "", "", fmt.Errorf("%s exists on GitHub but hyp has no record of pushing it: fetch it and check before forcing", branch)
			}
		}
	}
	if err := stage.Push(ctx, url, gh.GitAuthHeader(), lease); err != nil {
		if lease != "" {
			return "", "", fmt.Errorf("%w\n(the branch moved on GitHub since hyp last pushed it: someone added a commit; fetch it before forcing)", err)
		}
		return "", "", err
	}
	if err := push.RecordPushed(ctx, dir, branch, head); err != nil {
		return "", "", err
	}
	return repo.DefaultBranch, head, nil
}

func loadApp() (*ghapp.App, error) {
	id := os.Getenv("HYPERION_APP_ID")
	if id == "" {
		return nil, fmt.Errorf("HYPERION_APP_ID is not set (the App ID from the App's settings page)")
	}
	path := os.Getenv("HYPERION_APP_KEY")
	if path == "" {
		cfg := os.Getenv("XDG_CONFIG_HOME")
		if cfg == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			cfg = filepath.Join(home, ".config")
		}
		path = filepath.Join(cfg, "hyperion", "app.pem")
	}
	key, err := ghapp.LoadKey(path)
	if err != nil {
		return nil, err
	}
	return &ghapp.App{ID: id, Key: key, API: apiBase}, nil
}

// revoke ends a token as soon as its act is done; a failure is reported, not fatal, since
// the token expires within the hour anyway.
func revoke(c *ghapp.Client, cmd string, stderr io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := c.Revoke(ctx); err != nil {
		fmt.Fprintln(stderr, cmd+": warning:", err)
	}
}

// pushRecord is what a push did, for the journal.
type pushRecord struct {
	sha, branch, url string
	pr               int
	prePR            *prePRFailure // commands.pre_pr stopped the push
	reviewers        []string      // who review was requested from, users and "team <slug>"
	reviewErr        string        // why review was not requested, when it was wanted and failed
}

// journalPush records a push in the lane's journal when dir is a lane: the commit pushed and
// its pull request (the foreman starts the deadlines from it and finds the pull request by
// it), or the failure, which the foreman counts. Outside a lane it does nothing, and a
// journal that cannot be written is a warning: the push itself is done.
func journalPush(dir string, p *pushRecord, pushErr error, stderr io.Writer) {
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "push: warning: the journal was not written:", err)
		return
	}
	// The worktree's lane.json only says which lane to look up; the record is the state
	// directory's, so an agent cannot aim a push entry at another lane's journal.
	rec, err := lanerec.FindState(jr, dir)
	if errors.Is(err, lanerec.ErrNoLane) {
		return
	}
	if err == nil && p.sha != "" {
		fields := map[string]any{"sha": p.sha, "branch": p.branch, "pr": p.pr, "url": p.url}
		if len(p.reviewers) > 0 {
			fields["reviewers"] = p.reviewers
		}
		if p.reviewErr != "" {
			fields["review_error"] = clipText(p.reviewErr, 500)
		}
		_, err = jr.Append(rec.Project, rec.Item, lanerec.KindPush, fields)
	}
	switch f := p.prePR; {
	case err == nil && f != nil:
		// Not a push failure: the lane can fix it, so the foreman wakes it (and counts push_failed
		// only for a push that failed). The branch is recorded with the commit that was checked.
		_, err = jr.Append(rec.Project, rec.Item, lanerec.KindPrePRFailed, map[string]any{
			"sha": f.sha, "branch": p.branch, "command": f.command, "exit": f.exit, "timed_out": f.timedOut,
			"reason": f.reason(), "output": tailText(f.output, prePRJournalOutput),
		})
	case err == nil && pushErr != nil:
		_, err = jr.Append(rec.Project, rec.Item, lanerec.KindPushFailed, map[string]any{"reason": "push failed", "output": clipText(pushErr.Error(), 1500)})
	}
	if err != nil {
		fmt.Fprintln(stderr, "push: warning: the journal was not written:", err)
	}
}

// clipText keeps the first n bytes of s, cut at a rune boundary.
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

// tailText keeps the last n bytes of s, cut at a rune boundary and marked when cut.
func tailText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return "(cut)\n" + s
}
