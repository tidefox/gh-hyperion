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
	"unicode/utf8"

	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const pushUsage = `  gh-hyperion push [-C dir] [--force] [--title t] [--body-file f] [--no-pr]
      Pushes the checked-out branch as the GitHub App and opens its pull request
      if none is open. Needs HYPERION_APP_ID; the key is HYPERION_APP_KEY, else
      $XDG_CONFIG_HOME/hyperion/app.pem. Never pushes the default branch.`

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
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+pushUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := doPush(ctx, *dir, *force, *title, *bodyFile, *noPR, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "push:", err)
		return 1
	}
	return 0
}

func doPush(ctx context.Context, dir string, force bool, title, bodyFile string, noPR bool, stdout, stderr io.Writer) (err error) {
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
	inst, err := app.Installation(ctx, remote.Owner, remote.Repo)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, app.Explain(ctx))
	}

	base, head, err := pushBranch(ctx, app, inst, remote, dir, branch, stage, force, stderr)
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
	pr, err := app.Mint(ctx, inst, remote.Repo, map[string]string{"pull_requests": "write", "contents": "read", "metadata": "read"})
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
		return nil
	}
	pushed.pr, pushed.url = open.Number, open.URL
	fmt.Fprintf(stdout, "push: updated #%d %s\n", open.Number, open.URL)
	return nil
}

// pushBranch pushes the staged branch with a token that can only write contents, revoked as
// soon as the push is done, and returns the repository's default branch and the commit pushed. With force, the
// lease is the commit hyp last pushed from this branch, so a commit someone else added to
// the pull request since is never dropped.
func pushBranch(ctx context.Context, app *ghapp.App, inst int64, remote push.Remote, dir, branch string, stage *push.Stage, force bool, stderr io.Writer) (defaultBranch, head string, err error) {
	gh, err := app.Mint(ctx, inst, remote.Repo, map[string]string{"contents": "write", "metadata": "read"})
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
	url := pushURL(remote)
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
	head, err = stage.Head(ctx)
	if err != nil {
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
		_, err = jr.Append(rec.Project, rec.Item, lanerec.KindPush, map[string]any{"sha": p.sha, "branch": p.branch, "pr": p.pr, "url": p.url})
	}
	if err == nil && pushErr != nil {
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
