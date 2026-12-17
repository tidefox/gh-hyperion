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

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/ghapp"
	"github.com/tidefox/gh-hyperion/internal/labels"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const labelsUsage = `  gh-hyperion labels sync [-C dir] [-R owner/repo] [--check|--apply] [--prune] [file]
      Syncs GitHub repository labels from a reviewed YAML file (default: adapter labels.file,
      else .github/labels.yml). Each entry has name, color, description and optional from:
      (a rename source). Prints one plan line per label: CREATE, EDIT, RENAME <from> -> <name>,
      OK, UNMANAGED, PRUNE (only with --prune), or CONFLICT (both from and target exist;
      refused before any write). Without --check or --apply, runs a dry run and exits 0.
      --check reads only and exits 1 on any CREATE, EDIT, RENAME, PRUNE or CONFLICT
      (UNMANAGED only reports). --apply performs creates, edits and renames with issues write
      and metadata read; --prune deletes unlisted labels only together with --apply. With no
      GitHub credential, prints a SKIP line naming the lost coverage and exits 0 for a dry
      run, 1 for --check and --apply. Exit 2 on bad usage.`

var (
	labelReadPerms  = map[string]string{"issues": "read", "metadata": "read"}
	labelWritePerms = map[string]string{"issues": "write", "metadata": "read"}
	errNoCredential = errors.New("no GitHub credential")
)

const labelsWait = 2 * time.Minute

func labelsCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "sync" {
		fmt.Fprintln(stderr, "usage:\n"+labelsUsage)
		return 2
	}
	return labelsSync(args[1:], stdout, stderr)
}

func labelsSync(args []string, stdout, stderr io.Writer) int {
	var dir, repoFlag string
	var check, apply, prune bool
	fs := flag.NewFlagSet("labels sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the repository")
	fs.StringVar(&repoFlag, "R", "", "owner/repo, instead of origin")
	fs.BoolVar(&check, "check", false, "exit 1 on any CREATE, EDIT, RENAME, PRUNE or CONFLICT; read-only")
	fs.BoolVar(&apply, "apply", false, "apply creates, edits and renames (and deletes only with --prune)")
	fs.BoolVar(&prune, "prune", false, "plan deletion of unlisted labels; deletes only with --apply")

	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) > 1 {
		fmt.Fprintln(stderr, "usage:\n"+labelsUsage)
		return 2
	}
	if check && apply {
		fmt.Fprintln(stderr, "labels sync: --check and --apply cannot be used together")
		return 2
	}

	var owner, name string
	if repoFlag != "" {
		m := ghRepoName.FindStringSubmatch(repoFlag)
		if m == nil || m[2] == "." || m[2] == ".." {
			fmt.Fprintf(stderr, "labels sync: -R %q is not owner/repo\n", repoFlag)
			return 2
		}
		owner, name = m[1], m[2]
	}

	filePath, err := resolveLabelsFile(dir, rest)
	if err != nil {
		fmt.Fprintln(stderr, "labels sync:", err)
		return 1
	}
	desired, err := labels.Load(filePath)
	if err != nil {
		fmt.Fprintln(stderr, "labels sync:", err)
		return 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), labelsWait)
	defer cancel()

	if owner == "" {
		remote, err := push.Origin(ctx, dir)
		if err != nil {
			fmt.Fprintln(stderr, "labels sync:", err)
			return 1
		}
		owner, name = remote.Owner, remote.Repo
	}

	readGH, err := openLabelsGitHub(ctx, owner, name, labelReadPerms, stderr)
	if err != nil {
		if errors.Is(err, errNoCredential) {
			if apply {
				fmt.Fprintf(stdout, "SKIP %s/%s: no GitHub credential; live labels not applied (%d labels in %s)\n",
					owner, name, len(desired), filePath)
				return 1
			}
			fmt.Fprintf(stdout, "SKIP %s/%s: no GitHub credential; live labels not checked (%d labels in %s)\n",
				owner, name, len(desired), filePath)
			if check {
				return 1
			}
			return 0
		}
		fmt.Fprintln(stderr, "labels sync:", err)
		return 1
	}

	readToken := readGH.Client.Token()
	readSource := readGH.Source
	remoteLabels, err := labels.NewRESTClient(apiBase, readToken, nil).ListLabels(ctx, owner, name)
	readGH.Close()
	if err != nil {
		fmt.Fprintln(stderr, "labels sync:", err)
		return 1
	}

	plan := labels.Build(desired, remoteLabels, prune)
	for _, s := range plan.Steps {
		fmt.Fprintln(stdout, s.Line())
	}

	if !check && !apply {
		return 0
	}
	if check {
		if plan.NeedsAttention() {
			return 1
		}
		return 0
	}

	// --apply mode.
	if plan.HasConflicts() {
		fmt.Fprintln(stderr, "labels sync: refused due to conflict(s); merge issue associations manually before applying")
		return 1
	}
	if !plan.HasWrites() {
		return 0
	}

	writeToken := readToken
	if readSource != "user" {
		writeGH, err := openLabelsGitHub(ctx, owner, name, labelWritePerms, stderr)
		if err != nil {
			fmt.Fprintln(stderr, "labels sync:", err)
			return 1
		}
		defer writeGH.Close()
		writeToken = writeGH.Client.Token()
	}

	writeClient := labels.NewRESTClient(apiBase, writeToken, nil)
	if err := labels.Apply(ctx, writeClient, owner, name, plan, prune); err != nil {
		fmt.Fprintln(stderr, "labels sync:", err)
		return 1
	}
	return 0
}

func resolveLabelsFile(dir string, rest []string) (string, error) {
	if len(rest) == 1 {
		return rest[0], nil
	}
	a, path, err := adapter.Load(dir)
	var nf *adapter.NotFoundError
	switch {
	case errors.As(err, &nf):
		return filepath.Join(dir, adapter.DefaultLabelsFile), nil
	case err != nil:
		return "", err
	default:
		return filepath.Join(filepath.Dir(path), a.Labels.File), nil
	}
}

// openLabelsGitHub opens a GitHub client for owner/repo with perms. When neither a GitHub
// App nor a user token is configured on the host, it returns errNoCredential so labels sync
// can print a SKIP line and fail closed according to mode.
func openLabelsGitHub(ctx context.Context, owner, repo string, perms map[string]string, stderr io.Writer) (*gitHub, error) {
	id, err := appID()
	if err != nil {
		return nil, err
	}
	if id != "" {
		app, err := loadApp()
		if err != nil {
			return nil, err
		}
		inst, err := app.Installation(ctx, owner, repo)
		if err != nil {
			return nil, fmt.Errorf("%w\n%s", err, app.Explain(ctx))
		}
		c, err := app.Mint(ctx, inst, repo, perms)
		if err != nil {
			return nil, err
		}
		return &gitHub{Client: c, Source: "app", close: func() { revoke(c, "labels", stderr) }}, nil
	}

	hasEnv := strings.TrimSpace(os.Getenv(board.TokenEnv)) != ""
	tokenPath := boardTokenPath()
	hasFile := false
	if tokenPath != "" {
		if _, err := os.Stat(tokenPath); err == nil || !errors.Is(err, os.ErrNotExist) {
			hasFile = true
		}
	}
	if hasEnv || hasFile {
		tok, err := board.Token(ctx, os.Getenv, tokenPath, ghToken)
		if err != nil {
			return nil, err
		}
		return &gitHub{Client: ghapp.NewClient(apiBase, tok, nil), Source: "user"}, nil
	}

	tok, err := ghToken(ctx)
	if err != nil || strings.TrimSpace(tok) == "" {
		return nil, errNoCredential
	}
	tok, err = board.Token(ctx, func(string) string { return "" }, "", func(context.Context) (string, error) {
		return tok, nil
	})
	if err != nil {
		return nil, err
	}
	return &gitHub{Client: ghapp.NewClient(apiBase, tok, nil), Source: "user"}, nil
}
