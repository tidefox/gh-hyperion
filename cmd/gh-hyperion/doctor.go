package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const doctorUsage = `  gh-hyperion doctor [-C dir]
      Says what a host still needs before plain "git push" and "gh" act as the GitHub App
      (docs/host-identity.md): the App's ID and key, its installation on origin's repository,
      hyp on PATH, git's credential helper and useHttpPath, and the gh wrapper ahead of gh
      on PATH. One
      line per rule, "ok" or "FAIL", a "fix:" line under each FAIL; exit 1 when any fails.
      It then reads, as the App, the repository settings Hyperion relies on (auto-merge, the merge
      method merge.auto names, the rules on the base branch and on a lane branch), checks the
      board token's project scope and that the board opens, and checks that any harness in
      harness.order needing folder trust ahead of time (Claude Code) has already trusted this
      repository. A setting it cannot read is a FAIL.
      Last, one "info" line per path a lane's harness loads from outside the repository (user
      instruction files, skills and their links, plugins, settings, MCP configuration), with
      whether the user can write it; those never fail the run. It writes nothing.`

// ghWrapperMarker is the line of scripts/gh-wrapper that tells it from the real gh.
const ghWrapperMarker = "hyperion-gh-wrapper"

const (
	pathKey   = "credential.useHttpPath"
	githubURL = "https://github.com"
)

// doctorCmd is `hyp doctor`.
func doctorCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "a clone of the repository")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+doctorUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	failed := false
	line := func(ok bool, rule, fix string) {
		if ok {
			fmt.Fprintf(stdout, "ok    %s\n", rule)
			return
		}
		failed = true
		fmt.Fprintf(stdout, "FAIL  %s\n", rule)
		for _, l := range strings.Split(fix, "\n") {
			fmt.Fprintf(stdout, "      fix: %s\n", l)
		}
	}

	app, err := loadApp()
	line(err == nil, "the App's ID and key load", fmt.Sprint(err)+
		"\nthe ID is on the App's settings page; the key is ~/.config/hyperion/app.pem (mode 600)")

	remote, oerr := push.Origin(ctx, *dir)
	var inst int64
	var ierr error
	switch {
	case err != nil:
		line(false, "the App is installed on this repository", "load the App first")
	case oerr != nil:
		line(false, "the App is installed on this repository", fmt.Sprint(oerr)+"\nrun in a clone of the repository, or pass -C")
	default:
		inst, ierr = app.Installation(ctx, remote.Owner, remote.Repo)
		fix := ""
		if ierr != nil {
			fix = fmt.Sprint(ierr) + "\n" + app.Explain(ctx)
		}
		line(ierr == nil, "the App is installed on "+remote.Owner+"/"+remote.Repo, fix)
	}

	_, herr := exec.LookPath("hyp")
	line(herr == nil, "hyp is on PATH (the helper and the wrapper call it by name)",
		"put the binary on PATH as hyp: ln -s <path>/gh-hyperion ~/.local/bin/hyp")

	hs := credentialHelpers(ctx, *dir)
	line(len(hs) == 1 && isHypHelper(hs[0]), "hyp is the only credential helper git asks for github.com",
		"git config --global --replace-all credential.https://github.com.helper ''\n"+
			"git config --global --add credential.https://github.com.helper '!hyp credential'\n"+
			"(the empty entry drops other helpers: git hands a token to every helper to store, and a storing one writes it to disk)")

	useHTTPPath := gitConfig(ctx, *dir, pathKey, "bool") == "true"
	line(useHTTPPath, "git sends the repository path to the helper (useHttpPath)",
		"git config --global credential.https://github.com.useHttpPath true")

	gh, lerr := exec.LookPath("gh")
	line(lerr == nil && isGhWrapper(gh), "the first gh on PATH is the Hyperion wrapper",
		"ln -s <this repository>/scripts/gh-wrapper ~/.local/bin/gh   # and put ~/.local/bin first on PATH")

	providerKeys(stdout)

	doctorRepo(ctx, *dir, doctorAccess{app, err, remote, oerr, inst, ierr}, line, stdout, stderr)

	if failed {
		return 1
	}
	return 0
}

// providerKeys prints one info line naming the provider API keys set on the host, never their
// values. A lane's launch removes them (lane.ProviderKeyVars); this tells the owner that the
// host has them, which would put any other tool run from it on metered billing. It never fails.
func providerKeys(stdout io.Writer) {
	var set []string
	for _, k := range lane.ProviderKeyVars {
		if os.Getenv(k) != "" {
			set = append(set, k)
		}
	}
	if len(set) == 0 {
		fmt.Fprintln(stdout, "info  no provider API key is set on the host")
		return
	}
	fmt.Fprintf(stdout, "info  provider API keys set on the host: %s (a lane's launch removes them)\n", strings.Join(set, ", "))
}

// gitConfig reads the value git would use for key on github.com in dir's configuration
// (every scope), or "" when none is set. typ is "" or "bool".
func gitConfig(ctx context.Context, dir, key, typ string) string {
	args := []string{"-C", dir, "config"}
	if typ != "" {
		args = append(args, "--type="+typ)
	}
	args = append(args, "--get-urlmatch", key, githubURL)
	out, err := exec.CommandContext(ctx, "git", args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// credentialHelpers lists the credential helpers git runs for https://github.com in dir, in
// the order it runs them: every credential.helper and credential.https://github.com.helper
// in every scope, where an empty value drops the ones before it. It is empty when the list
// cannot be read.
func credentialHelpers(ctx context.Context, dir string) []string {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "config", "--get-regexp",
		`^credential\.(https://github\.com\.)?helper$`).Output()
	if err != nil {
		return nil
	}
	var hs []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimRight(l, "\r"); l == "" {
			continue
		}
		_, v, _ := strings.Cut(l, " ")
		if v == "" {
			hs = nil
			continue
		}
		hs = append(hs, v)
	}
	return hs
}

// isHypHelper reports whether a credential.helper value runs this program's credential
// command: "!hyp credential", "!gh-hyperion credential", or either by path.
func isHypHelper(v string) bool {
	if !strings.HasPrefix(v, "!") {
		return false
	}
	f := strings.Fields(v[1:])
	if len(f) != 2 || f[1] != "credential" {
		return false
	}
	switch filepath.Base(f[0]) {
	case "hyp", "gh-hyperion":
		return true
	}
	return false
}

// isGhWrapper reports whether the file at path is scripts/gh-wrapper (or a link to it).
func isGhWrapper(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := f.Read(head)
	return strings.HasPrefix(string(head[:n]), "#!") && strings.Contains(string(head[:n]), ghWrapperMarker)
}
