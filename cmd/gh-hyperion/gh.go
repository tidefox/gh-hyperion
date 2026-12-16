package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/push"
)

const ghUsage = `  gh-hyperion gh [-C dir] [-R owner/repo] -- <gh args...>
      Runs the gh CLI once with a short-lived, read-only token of the GitHub App, for the
      Hyperion project at -C (default .; must hold a valid .hyperion.toml), for scripts on
      a host with no gh login. Pass -C <dir> from another checkout to read a second
      Hyperion project; -R, when given, must match -C's origin. The token is read-only,
      narrowed to that repository and the permissions the command needs, exists for one
      process and is revoked when gh exits, however it exits. On a host where the agent
      shares the user, a concurrent process could read it while gh runs; that is why it is
      read-only. Allowed: pr view|list|checks|diff|status, issue view|list|status,
      label list, run list|view|download, workflow list|view, release list|view, repo view,
      and api <endpoint> (GET only: no -X other than GET, no -f -F --field --raw-field
      --input, no graphql). Anything else, a directory with no valid .hyperion.toml, any
      --hostname, and a -R or --repo naming another repository, exits 2 before a token is
      minted. The exit code is gh's.`

// ghBin is the gh CLI; a test points it at a script.
var ghBin = "gh"

// ghAllowed lists the read-only gh commands, by group, and the installation permissions
// each group needs (every one at "read"). The token holds these and nothing more, so the
// allowlist and the token agree: a gh command that wrote would find the token refused.
// pr reads actions too: gh's checks and status queries ask each check for its workflow run,
// and GitHub refuses the whole query ("Resource not accessible by integration") without it.
var ghAllowed = map[string]struct {
	subs  []string
	perms []string
}{
	"pr":       {[]string{"view", "list", "checks", "diff", "status"}, []string{"pull_requests", "checks", "statuses", "contents", "actions", "metadata"}},
	"issue":    {[]string{"view", "list", "status"}, []string{"issues", "metadata"}},
	"label":    {[]string{"list"}, []string{"issues", "metadata"}},
	"run":      {[]string{"list", "view", "download"}, []string{"actions", "metadata"}},
	"workflow": {[]string{"list", "view"}, []string{"actions", "metadata"}},
	"release":  {[]string{"list", "view"}, []string{"contents", "metadata"}},
	"repo":     {[]string{"view"}, []string{"contents", "metadata"}},
}

// ghAPIPerms is what `api` gets: the union of every group's.
var ghAPIPerms = []string{"pull_requests", "checks", "statuses", "contents", "issues", "actions", "metadata"}

var ghRepoName = regexp.MustCompile(`^([A-Za-z0-9-]+)/([A-Za-z0-9._-]+)$`)

func read(names ...string) map[string]string {
	m := map[string]string{}
	for _, n := range names {
		m[n] = "read"
	}
	return m
}

func ghRefuse(format string, a ...any) error {
	return fmt.Errorf("refused: "+format, a...)
}

// ghCheck decides whether gh may run these arguments against repo, and which read-only
// permissions its token needs. It looks at nothing but the arguments, so a refusal is
// reached before any token exists. It is strict on purpose: an argument that merely looks
// like a refused flag is refused too.
func ghCheck(args []string, repo push.Remote) (map[string]string, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return nil, ghRefuse("name a gh command first, such as: pr view 5")
	}
	same := repo.Owner + "/" + repo.Repo
	if vals := optValues(args, "hostname", 0); len(vals) > 0 {
		return nil, ghRefuse("--hostname: the token is for github.com only")
	}
	for _, v := range optValues(args, "repo", 'R') {
		if !strings.EqualFold(v, same) && !strings.EqualFold(v, "github.com/"+same) {
			return nil, ghRefuse("-R/--repo %q: the token is for %s only", v, same)
		}
	}
	for _, a := range args {
		if !strings.Contains(a, "://") {
			continue
		}
		// A link to this repository's own page is a way to name a pull request or run;
		// any other URL could name another host.
		if args[0] != "api" && len(a) >= len("https://github.com/"+same+"/") &&
			strings.EqualFold(a[:len("https://github.com/"+same+"/")], "https://github.com/"+same+"/") {
			continue
		}
		return nil, ghRefuse("%q: a URL other than a page of %s", a, same)
	}

	if args[0] == "api" {
		return ghCheckAPI(args[1:])
	}
	g, ok := ghAllowed[args[0]]
	if !ok || len(args) < 2 || strings.HasPrefix(args[1], "-") {
		return nil, ghRefuse("gh %s is not on the read-only list (see usage)", strings.Join(args[:min(len(args), 2)], " "))
	}
	for _, s := range g.subs {
		if s != args[1] {
			continue
		}
		perms := read(g.perms...)
		switch args[0] + " " + args[1] {
		case "run view":
			// gh reads a failed job's annotations, which are check runs.
			perms["checks"] = "read"
		case "workflow view":
			// --yaml reads the workflow file from the repository.
			if hasFlag(args, "yaml", 'y') {
				perms["contents"] = "read"
			}
		}
		return perms, nil
	}
	return nil, ghRefuse("gh %s %s is not on the read-only list (see usage)", args[0], args[1])
}

// ghCheckAPI checks `gh api` arguments (without the word api): a GET of one endpoint.
func ghCheckAPI(args []string) (map[string]string, error) {
	if len(args) == 0 {
		return nil, ghRefuse("api needs an endpoint")
	}
	for _, v := range optValues(args, "method", 'X') {
		if !strings.EqualFold(v, "GET") {
			return nil, ghRefuse("api: only GET is allowed, not %q", v)
		}
	}
	for _, f := range []struct {
		long  string
		short byte
	}{{"field", 'F'}, {"raw-field", 0}, {"field", 'f'}, {"input", 0}} {
		if len(optValues(args, f.long, f.short)) > 0 {
			return nil, ghRefuse("api: --%s (or its short form) would make the request a POST", f.long)
		}
	}
	for _, a := range args {
		if strings.Contains(a, "://") {
			return nil, ghRefuse("api: %q: give an endpoint path, not a URL", a)
		}
		if strings.Contains(strings.ToLower(a), "method-override") {
			return nil, ghRefuse("api: %q: a header may not change the method", a)
		}
		if p := strings.ToLower(strings.TrimLeft(a, "/")); p == "graphql" || strings.HasPrefix(p, "graphql/") || strings.HasPrefix(p, "graphql?") {
			return nil, ghRefuse("api: graphql is not allowed")
		}
	}
	return read(ghAPIPerms...), nil
}

// optValues returns the value of every use of a flag in args: --long v, --long=v, -S v, -Sv,
// -S=v, and the short flag inside a cluster such as -iSv. A use without a value gives "".
// The result is empty when the flag is not there. short 0 means no short form.
func optValues(args []string, long string, short byte) []string {
	var out []string
	next := func(i int) string {
		if i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	for i, a := range args {
		switch {
		case a == "--"+long:
			out = append(out, next(i))
		case strings.HasPrefix(a, "--"+long+"="):
			out = append(out, strings.TrimPrefix(a, "--"+long+"="))
		case short != 0 && len(a) > 1 && a[0] == '-' && a[1] != '-':
			if at := strings.IndexByte(a[1:], short); at >= 0 {
				if rest := a[1+at+1:]; rest == "" {
					out = append(out, next(i))
				} else {
					out = append(out, strings.TrimPrefix(rest, "="))
				}
			}
		}
	}
	return out
}

// hasFlag reports whether a boolean flag is in args, in any of its spellings.
func hasFlag(args []string, long string, short byte) bool {
	for _, a := range args {
		if a == "--"+long || strings.HasPrefix(a, "--"+long+"=") ||
			(len(a) > 1 && a[0] == '-' && a[1] != '-' && strings.IndexByte(a[1:], short) >= 0) {
			return true
		}
	}
	return false
}

// ghEnv is the environment of the gh child: the lane's own (no credential, no git
// redirection) without any GH_*, GITHUB_* or DEBUG variable, which could aim gh at another
// host or make it log the token, and then the token and the settings that keep gh quiet and
// on this one repository. config is an empty directory of hyp's own for GH_CONFIG_DIR: the
// user's gh config is the agent's to write, and a setting there (http_unix_socket, a host
// entry) could send gh's requests, and the token in them, somewhere else.
func ghEnv(environ []string, token, repo, config string) []string {
	var out []string
	for _, e := range lane.LaneEnv(environ) {
		k, _, _ := strings.Cut(e, "=")
		if strings.HasPrefix(k, "GH_") || strings.HasPrefix(k, "GITHUB_") || k == "DEBUG" {
			continue
		}
		out = append(out, e)
	}
	return append(out, "GH_TOKEN="+token, "GH_HOST=github.com", "GH_REPO="+repo,
		"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "GH_CONFIG_DIR="+config)
}

// ghCmd is `hyp gh`: the read door. It runs gh once with an installation token that is
// read-only, limited to one repository, and revoked when gh exits (also when gh fails or
// hyp is interrupted). The token reaches only gh's environment; hyp prints nothing of it.
// On a host where the agent shares the user, another process of that user could read the
// token from gh's environment while gh runs; the token being read-only is the answer to
// that, so this door never mints a write permission.
func ghCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	split := -1
	for i, a := range args {
		if a == "--" {
			split = i
			break
		}
	}
	fs := flag.NewFlagSet("gh", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "the Hyperion project directory")
	repoFlag := fs.String("R", "", "owner/repo (must match -C's origin)")
	if split < 0 || split == len(args)-1 {
		fmt.Fprintln(stderr, "usage:\n"+ghUsage)
		return 2
	}
	if err := fs.Parse(args[:split]); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+ghUsage)
		return 2
	}
	ghArgs := args[split+1:]

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var wantRepo push.Remote
	if *repoFlag != "" {
		m := ghRepoName.FindStringSubmatch(*repoFlag)
		if m == nil || m[2] == "." || m[2] == ".." {
			fmt.Fprintf(stderr, "gh: -R %q is not owner/repo\n", *repoFlag)
			return 2
		}
		wantRepo = push.Remote{Owner: m[1], Repo: m[2]}
	}
	if _, _, err := adapter.Load(*dir); err != nil {
		var nf *adapter.NotFoundError
		var bad *adapter.Errors
		switch {
		case errors.As(err, &nf):
			fmt.Fprintln(stderr, "gh:", ghRefuse("%v", err))
			return 2
		case errors.As(err, &bad):
			fmt.Fprintln(stderr, "gh:", ghRefuse("invalid adapter: %v", err))
			return 2
		default:
			fmt.Fprintln(stderr, "gh:", err)
			return 1
		}
	}
	remote, err := push.Origin(ctx, *dir)
	if err != nil {
		fmt.Fprintln(stderr, "gh:", err)
		return 1
	}
	if *repoFlag != "" && (!strings.EqualFold(wantRepo.Owner, remote.Owner) || !strings.EqualFold(wantRepo.Repo, remote.Repo)) {
		fmt.Fprintln(stderr, "gh:", ghRefuse("-R %q does not match %s's repository %s/%s; pass -C <dir> for another Hyperion project",
			*repoFlag, *dir, remote.Owner, remote.Repo))
		return 2
	}
	perms, err := ghCheck(ghArgs, remote)
	if err != nil {
		fmt.Fprintln(stderr, "gh:", err)
		return 2
	}

	// From here on an interrupt must not end hyp before the token is revoked: it stops the
	// minting, or goes on to gh, and hyp waits for gh.
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	var mu sync.Mutex
	var child *os.Process
	var got os.Signal
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case s := <-sig:
				mu.Lock()
				got = s
				if child != nil {
					child.Signal(s)
				}
				mu.Unlock()
				cancel()
			case <-done:
				return
			}
		}
	}()

	config, err := os.MkdirTemp("", "hyp-gh-")
	if err != nil {
		fmt.Fprintln(stderr, "gh:", err)
		return 1
	}
	defer os.RemoveAll(config)

	app, err := loadApp()
	if err != nil {
		fmt.Fprintln(stderr, "gh:", err)
		return 1
	}
	inst, err := app.Installation(ctx, remote.Owner, remote.Repo)
	if err != nil {
		fmt.Fprintf(stderr, "gh: %v\n%s\n", err, app.Explain(ctx))
		return 1
	}
	tok, err := app.Mint(ctx, inst, remote.Repo, perms)
	if err != nil {
		fmt.Fprintln(stderr, "gh:", err)
		return 1
	}
	defer revoke(tok, "gh", stderr)

	cmd := exec.Command(ghBin, ghArgs...)
	cmd.Dir = *dir
	cmd.Env = ghEnv(os.Environ(), tok.Token(), remote.Owner+"/"+remote.Repo, config)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	mu.Lock()
	if got != nil { // interrupted while minting
		mu.Unlock()
		return 128 + signalNumber(got)
	}
	if err := cmd.Start(); err != nil {
		mu.Unlock()
		fmt.Fprintf(stderr, "gh: %v\n", err)
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return 127
		}
		return 1
	}
	child = cmd.Process
	mu.Unlock()
	err = cmd.Wait()
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return ee.ExitCode()
	}
	fmt.Fprintf(stderr, "gh: %v\n", err)
	return 1
}

func signalNumber(s os.Signal) int {
	if n, ok := s.(syscall.Signal); ok {
		return int(n)
	}
	return 2
}
