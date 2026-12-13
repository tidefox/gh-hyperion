package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const issueUsage = `  gh-hyperion issue create [-C dir] --title t [--body-file f] [--label l]... [--milestone m]
  gh-hyperion issue edit [-C dir] <n> [--title t] [--body-file f] [--add-label l]...
                         [--remove-label l]... [--milestone m | --no-milestone]
  gh-hyperion issue close [-C dir] <n> [--reason completed|not_planned] [--comment-file f]
  gh-hyperion issue reopen [-C dir] <n> [--comment-file f]
  gh-hyperion issue comment [-C dir] <n> --body-file f
      Acts on an issue as the GitHub App, with a token for the one repository (origin of
      -C) that holds issues write and metadata read, revoked when the command ends; a
      comment also holds pull requests write, so it works on a pull request too. Every
      text (title, body, comment) goes through the adapter's commands.scan first, before
      a token exists; a text it stops is not sent. --body-file and --comment-file read
      standard input when given -. A milestone is a number, or the title of an open
      milestone (a title that is only digits is read as a number); an unknown title is an
      error, and no milestone is created. A label that does not exist is made by GitHub
      when it is added; removing a label the issue lacks is an error. close and reopen
      with --comment-file post the comment first. create prints the number and URL.
      Exit 0 on success, 1 on a refusal or error, 2 on bad usage.`

var (
	issuePerms        = map[string]string{"issues": "write", "metadata": "read"}
	issueCommentPerms = map[string]string{"issues": "write", "pull_requests": "write", "metadata": "read"}
)

// maxIssueText bounds a text read for an issue: GitHub takes 65536 characters.
const maxIssueText = 1 << 20

// issueAct is one act on an issue: the texts to scan first, the token it needs, and what it
// does with that token.
type issueAct struct {
	kinds, texts []string
	perms        map[string]string
	run          func(ctx context.Context, gh *ghapp.Client, remote push.Remote) error
}

func issueCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	usage := func() int {
		fmt.Fprintln(stderr, "usage:\n"+issueUsage)
		return 2
	}
	if len(args) == 0 {
		return usage()
	}
	var (
		fs  = flag.NewFlagSet("issue "+args[0], flag.ContinueOnError)
		dir = fs.String("C", ".", "the repository")
	)
	fs.SetOutput(stderr)
	title := fs.String("title", "", "the title")
	bodyFile := fs.String("body-file", "", "a file holding the body, - for standard input")
	commentFile := fs.String("comment-file", "", "a file holding a comment, - for standard input")
	milestone := fs.String("milestone", "", "a milestone number, or the title of an open milestone")
	noMilestone := fs.Bool("no-milestone", false, "take the milestone off")
	reason := fs.String("reason", "", "completed or not_planned")
	var labels, addLabels, removeLabels list
	fs.Var(&labels, "label", "a label to put on the issue (repeatable)")
	fs.Var(&addLabels, "add-label", "a label to add (repeatable)")
	fs.Var(&removeLabels, "remove-label", "a label to remove (repeatable)")

	rest, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return usage()
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	var number int
	if args[0] != "create" {
		if len(rest) != 1 {
			return usage()
		}
		if number, err = strconv.Atoi(rest[0]); err != nil || number < 1 {
			fmt.Fprintf(stderr, "issue: %q is not an issue number\n", rest[0])
			return usage()
		}
	} else if len(rest) != 0 {
		return usage()
	}
	bad := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "issue "+args[0]+": "+format+"\n", a...)
		return 2
	}
	// The only flags an act takes, so a flag that belongs to another is not ignored.
	allowed := map[string][]string{
		"create":  {"C", "title", "body-file", "label", "milestone"},
		"edit":    {"C", "title", "body-file", "add-label", "remove-label", "milestone", "no-milestone"},
		"close":   {"C", "reason", "comment-file"},
		"reopen":  {"C", "comment-file"},
		"comment": {"C", "body-file"},
	}
	ok, known := allowed[args[0]]
	if !known {
		return usage()
	}
	for name := range set {
		if !slices.Contains(ok, name) {
			return bad("--%s is not a flag of this act", name)
		}
	}
	if (set["title"] && strings.TrimSpace(*title) == "") || (set["milestone"] && strings.TrimSpace(*milestone) == "") {
		return bad("--title and --milestone may not be empty")
	}

	read := func(path string) (string, error) { return readIssueText(path, stdin) }
	var act issueAct
	switch args[0] {
	case "create":
		if strings.TrimSpace(*title) == "" {
			return bad("--title is required")
		}
		body := ""
		act.kinds, act.texts = []string{scanIssueTitle}, []string{*title}
		if set["body-file"] {
			if body, err = read(*bodyFile); err != nil {
				fmt.Fprintln(stderr, "issue create:", err)
				return 1
			}
			act.kinds, act.texts = append(act.kinds, scanIssueBody), append(act.texts, body)
		}
		act.perms = issuePerms
		act.run = func(ctx context.Context, gh *ghapp.Client, r push.Remote) error {
			m, err := resolveMilestone(ctx, gh, r, *milestone)
			if err != nil {
				return err
			}
			is, err := gh.CreateIssue(ctx, r.Owner, r.Repo, ghapp.NewIssue{Title: *title, Body: body, Labels: labels, Milestone: m})
			if err != nil {
				return err
			}
			fmt.Fprintf(stdout, "issue: created #%d %s\n", is.Number, is.URL)
			return nil
		}
	case "edit":
		if set["milestone"] && set["no-milestone"] {
			return bad("--milestone and --no-milestone together")
		}
		for _, l := range addLabels {
			if slices.Contains(removeLabels, l) {
				return bad("label %q is both added and removed", l)
			}
		}
		if !set["title"] && !set["body-file"] && !set["milestone"] && !set["no-milestone"] && len(addLabels) == 0 && len(removeLabels) == 0 {
			return bad("nothing to change: give --title, --body-file, --add-label, --remove-label, --milestone or --no-milestone")
		}
		var patch ghapp.IssuePatch
		if set["title"] {
			patch.Title = title
			act.kinds, act.texts = append(act.kinds, scanIssueTitle), append(act.texts, *title)
		}
		if set["body-file"] {
			body, err := read(*bodyFile)
			if err != nil {
				fmt.Fprintln(stderr, "issue edit:", err)
				return 1
			}
			patch.Body = &body
			act.kinds, act.texts = append(act.kinds, scanIssueBody), append(act.texts, body)
		}
		patch.NoMilestone = *noMilestone
		act.perms = issuePerms
		act.run = func(ctx context.Context, gh *ghapp.Client, r push.Remote) error {
			m, err := resolveMilestone(ctx, gh, r, *milestone)
			if err != nil {
				return err
			}
			patch.Milestone = m
			did := []string{}
			step := func(what string, err error) error {
				if err != nil {
					done := "nothing"
					if len(did) > 0 {
						done = strings.Join(did, ", ")
					}
					return fmt.Errorf("%s failed (done before it: %s): %w", what, done, err)
				}
				did = append(did, what)
				return nil
			}
			if patch.Title != nil || patch.Body != nil || patch.Milestone > 0 || patch.NoMilestone {
				if err := step("fields", gh.EditIssue(ctx, r.Owner, r.Repo, number, patch)); err != nil {
					return err
				}
			}
			if len(addLabels) > 0 {
				if err := step("add labels", gh.AddLabels(ctx, r.Owner, r.Repo, number, addLabels)); err != nil {
					return err
				}
			}
			for _, l := range removeLabels {
				if err := step("remove label "+strconv.Quote(l), gh.RemoveLabel(ctx, r.Owner, r.Repo, number, l)); err != nil {
					return err
				}
			}
			fmt.Fprintf(stdout, "issue: edited #%d (%s)\n", number, strings.Join(did, ", "))
			return nil
		}
	case "close", "reopen":
		if args[0] == "close" && set["reason"] && *reason != "completed" && *reason != "not_planned" {
			return bad("--reason is completed or not_planned, not %q", *reason)
		}
		var comment string
		if set["comment-file"] {
			if comment, err = read(*commentFile); err != nil {
				fmt.Fprintf(stderr, "issue %s: %v\n", args[0], err)
				return 1
			}
			if strings.TrimSpace(comment) == "" {
				return bad("the comment is empty")
			}
			act.kinds, act.texts = []string{scanComment}, []string{comment}
		}
		act.perms = issuePerms
		act.run = func(ctx context.Context, gh *ghapp.Client, r push.Remote) error {
			if set["comment-file"] {
				if err := gh.Comment(ctx, r.Owner, r.Repo, number, comment); err != nil {
					return fmt.Errorf("the comment was not posted, and the issue is unchanged: %w", err)
				}
			}
			patch := ghapp.IssuePatch{State: "closed", StateReason: *reason}
			if args[0] == "reopen" {
				patch = ghapp.IssuePatch{State: "open", StateReason: "reopened"}
			}
			if err := gh.EditIssue(ctx, r.Owner, r.Repo, number, patch); err != nil {
				if set["comment-file"] {
					return fmt.Errorf("the comment was posted, but the issue is not changed: %w", err)
				}
				return err
			}
			if args[0] == "close" {
				why := ""
				if *reason != "" {
					why = " (" + *reason + ")"
				}
				fmt.Fprintf(stdout, "issue: closed #%d%s\n", number, why)
			} else {
				fmt.Fprintf(stdout, "issue: reopened #%d\n", number)
			}
			return nil
		}
	case "comment":
		if !set["body-file"] {
			return bad("--body-file is required")
		}
		comment, err := read(*bodyFile)
		if err != nil {
			fmt.Fprintln(stderr, "issue comment:", err)
			return 1
		}
		if strings.TrimSpace(comment) == "" {
			return bad("the comment is empty")
		}
		act.kinds, act.texts = []string{scanComment}, []string{comment}
		act.perms = issueCommentPerms
		act.run = func(ctx context.Context, gh *ghapp.Client, r push.Remote) error {
			if err := gh.Comment(ctx, r.Owner, r.Repo, number, comment); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "issue: commented on #%d\n", number)
			return nil
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := doIssueAct(ctx, *dir, act, stderr); err != nil {
		fmt.Fprintf(stderr, "issue %s: %v\n", args[0], err)
		return 1
	}
	return 0
}

// doIssueAct scans the act's texts, and only then mints the token and runs the act.
func doIssueAct(ctx context.Context, dir string, act issueAct, stderr io.Writer) error {
	if err := scanTexts(ctx, dir, act.kinds, act.texts); err != nil {
		return err
	}
	remote, err := push.Origin(ctx, dir)
	if err != nil {
		return err
	}
	app, err := loadApp()
	if err != nil {
		return err
	}
	inst, err := app.Installation(ctx, remote.Owner, remote.Repo)
	if err != nil {
		return fmt.Errorf("%w\n%s", err, app.Explain(ctx))
	}
	gh, err := app.Mint(ctx, inst, remote.Repo, act.perms)
	if err != nil {
		return err
	}
	defer revoke(gh, "issue", stderr)
	return act.run(ctx, gh, remote)
}

// resolveMilestone turns a --milestone value into a number: digits are the number, anything
// else is the title of an open milestone, which must exist exactly once. Empty is none (0).
func resolveMilestone(ctx context.Context, gh *ghapp.Client, r push.Remote, spec string) (int, error) {
	if spec == "" {
		return 0, nil
	}
	if n, err := strconv.Atoi(spec); err == nil {
		if n < 1 {
			return 0, fmt.Errorf("milestone %q is not a number of a milestone", spec)
		}
		return n, nil
	}
	open, err := gh.OpenMilestones(ctx, r.Owner, r.Repo)
	if err != nil {
		return 0, err
	}
	var found []int
	var titles []string
	for _, m := range open {
		titles = append(titles, strconv.Quote(m.Title))
		if m.Title == spec {
			found = append(found, m.Number)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return 0, fmt.Errorf("no open milestone is titled %q (open: %s); nothing was changed, and no milestone is created", spec, strings.Join(clipList(titles, 10), ", "))
	}
	return 0, fmt.Errorf("%d open milestones are titled %q (numbers %v); give the number", len(found), spec, found)
}

func clipList(s []string, n int) []string {
	if len(s) > n {
		return append(s[:n:n], "...")
	}
	if len(s) == 0 {
		return []string{"none"}
	}
	return s
}

// readIssueText reads a text from a file, or from stdin for "-", up to maxIssueText.
func readIssueText(path string, stdin io.Reader) (string, error) {
	src := stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		src = f
	}
	b, err := io.ReadAll(io.LimitReader(src, maxIssueText+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxIssueText {
		return "", errors.New("the text is over 1 MiB; GitHub takes far less")
	}
	return string(b), nil
}
