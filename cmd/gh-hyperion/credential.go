package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/push"
	"github.com/tidefox/gh-hyperion/internal/tokencache"
)

const credentialUsage = `  gh-hyperion credential get|store|erase
      A git credential helper for github.com that answers as the GitHub App, for plain
      "git push" and "git fetch" on a host with no gh login and no stored credential. Set it
      up once per user (docs/host-identity.md):
        git config --global --replace-all credential.https://github.com.helper ''
        git config --global --add credential.https://github.com.helper '!hyp credential'
        git config --global credential.https://github.com.useHttpPath true
      (the empty entry drops any other helper: git hands every helper the token to store.)
      "get" mints (or serves from the private cache) an installation token narrowed to the
      one repository git names, with contents write and metadata read and nothing else, and
      prints it as the password of "x-access-token". It acts only for https://github.com, and
      refuses when git sends no repository path (useHttpPath). "erase", which git calls when
      GitHub refused the credential, drops that repository's cached token, so the next
      "get" mints a new one. "store" does nothing: nothing is kept but the cache.`

// What each door asks of GitHub. gitPerms is what a push needs: contents write, and nothing
// else. Contents write is also what GitHub's merge endpoint asks (docs/adapter.md, "automerge"),
// so a helper token could merge a pull request that already meets the ruleset; it holds no
// pull requests write, so it cannot approve one. tokenPerms is what the gh wrapper needs to
// read everything and write issues: pull requests stay read, so GitHub refuses an approval
// (a review needs pull requests write), and contents stay read, so it refuses a merge and a
// push. No token holds contents write and pull requests write together. Both are within what
// ADR 0003 gives the App, and neither holds workflows or administration.
var (
	gitPerms   = map[string]string{"contents": "write", "metadata": "read"}
	tokenPerms = map[string]string{
		"pull_requests": "read", "issues": "write", "contents": "read", "metadata": "read",
		"checks": "read", "statuses": "read", "actions": "read",
	}
)

// hostToken returns an installation token for owner/repo with perms, from the private cache
// when it holds one that still has time, else newly minted (and kept). It does not revoke
// the token: others may be using it, and it expires on its own. A cache that cannot be used
// is a warning, not an error: the token is minted each time. The key and ID of the App come
// from loadApp, wherever they are configured.
func hostToken(ctx context.Context, remote push.Remote, perms map[string]string, stderr io.Writer) (string, error) {
	app, err := loadApp()
	if err != nil {
		return "", err
	}
	cache, err := tokencache.Default()
	if err != nil {
		fmt.Fprintln(stderr, "warning:", err)
		cache = nil
	}
	key := tokencache.Key(app.ID, apiBase, remote.Owner+"/"+remote.Repo, perms)
	if cache != nil {
		if tok, ok := cache.Get(key); ok {
			return tok, nil
		}
	}
	inst, err := app.Installation(ctx, remote.Owner, remote.Repo)
	if err != nil {
		return "", fmt.Errorf("%w\n%s", err, app.Explain(ctx))
	}
	c, expires, err := app.MintExpiring(ctx, inst, remote.Repo, perms)
	if err != nil {
		return "", err
	}
	if cache != nil {
		if err := cache.Put(key, c.Token(), expires); err != nil {
			fmt.Fprintln(stderr, "warning:", err)
		}
	}
	return c.Token(), nil
}

// dropHostToken forgets the cached token for owner/repo with perms. A host with no App
// configured has nothing cached to forget.
func dropHostToken(remote push.Remote, perms map[string]string) error {
	app, err := loadApp()
	if err != nil {
		return nil
	}
	cache, err := tokencache.Default()
	if err != nil {
		return err
	}
	return cache.Delete(tokencache.Key(app.ID, apiBase, remote.Owner+"/"+remote.Repo, perms))
}

// readCredential reads git's credential protocol: key=value lines up to a blank line or the
// end of the input.
func readCredential(r io.Reader) map[string]string {
	in := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			in[k] = v
		}
	}
	return in
}

// credentialCmd is `hyp credential`, git's credential helper (gitcredentials(7)). Only the
// token goes to standard output, and only for "get"; every message goes to standard error,
// which git shows to the person who ran it.
func credentialCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 1 || (args[0] != "get" && args[0] != "store" && args[0] != "erase") {
		fmt.Fprintln(stderr, "usage:\n"+credentialUsage)
		return 2
	}
	op := args[0]
	in := readCredential(stdin)
	// Not ours: another host, or a protocol that carries no token. Say nothing and let git
	// ask the next helper.
	if op == "store" || in["protocol"] != "https" || in["host"] != "github.com" {
		return 0
	}
	path := strings.Trim(in["path"], "/")
	if path == "" {
		if op == "erase" {
			return 0
		}
		fmt.Fprintln(stderr, "credential: git sent no repository path, so there is no repository to narrow the token to.\n"+
			"Set it once: git config --global credential.https://github.com.useHttpPath true")
		return 1
	}
	remote, err := push.ParseRemote("https://github.com/" + path)
	if err != nil {
		fmt.Fprintln(stderr, "credential:", err)
		return 1
	}
	if op == "erase" {
		if err := dropHostToken(remote, gitPerms); err != nil {
			fmt.Fprintln(stderr, "credential:", err)
			return 1
		}
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tok, err := hostToken(ctx, remote, gitPerms, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "credential:", err)
		return 1
	}
	fmt.Fprintf(stdout, "username=x-access-token\npassword=%s\n", tok)
	return 0
}
