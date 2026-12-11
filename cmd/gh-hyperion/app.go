package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const appUsage = `  gh-hyperion app check [-C dir] [--slug s]
      Checks, as the GitHub App, its installation on origin's repository: selected
      repositories only, and neither the workflows nor the administration
      permission (docs/adr/0003-agent-credentials.md). Needs what push needs.`

// appCheck prints one line per rule, "ok" or "FAIL", in scripts/repo-settings.sh's form.
// A rule it cannot read fails: nothing passes on an error.
func appCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("app check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "a clone of the repository")
	slug := fs.String("slug", "", "the App's slug the key must belong to")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+appUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	name := *slug
	if name == "" {
		name = "(unknown)"
	}
	failed := false
	line := func(ok bool, rule string) {
		mark := "ok   "
		if !ok {
			mark, failed = "FAIL ", true
		}
		fmt.Fprintf(stdout, "%s %s\n", mark, rule)
	}

	var in ghapp.Installed
	remote, err := push.Origin(ctx, *dir)
	if err == nil {
		var app *ghapp.App
		if app, err = loadApp(); err == nil {
			in, err = app.InstallationOn(ctx, remote.Owner, remote.Repo)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "app check:", err)
	} else if *slug == "" {
		name = in.AppSlug
	}
	repo := remote.Owner + "/" + remote.Repo

	line(err == nil && (*slug == "" || in.AppSlug == *slug), "app "+name+": the key belongs to it and it is installed on "+repo)
	line(err == nil && in.Selection == "selected", "app "+name+": installed on selected repositories only")
	_, wf := in.Permissions["workflows"]
	_, adm := in.Permissions["administration"]
	line(err == nil && in.Permissions != nil && !wf && !adm, "app "+name+": no workflows or administration permission")
	if failed {
		return 1
	}
	return 0
}
