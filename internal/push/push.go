// Package push pushes a lane's branch, and fetches the default branch, as the GitHub App (docs/adr/0003-agent-credentials.md).
//
// The lane's repository is the agent's: its config and hooks are the agent's to write, so
// the token never enters a git process that reads them. Push copies the branch into a
// throwaway bare repository with no hooks and no config (a local fetch, no network, no
// token), then pushes from there. Only that last git process gets the token, through its
// environment, as an HTTP header scoped to https://github.com/; it sees no global or system
// config and no credential helper, so it cannot fall back to another credential or be
// rewritten to SSH. Push fails rather than push as someone else.
//
// Fetch is the same in reverse: the token fetches into a fresh stage, and a local fetch
// with no token copies the branch from there into the lane.
//
// It does not defend against whoever runs hyp: that process can read the App key. Lanes run
// sandboxed for that (ADR 0003).
package push

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
)

// Remote is a GitHub repository.
type Remote struct{ Owner, Repo string }

// URL is the HTTPS URL the push goes to.
func (r Remote) URL() string { return "https://github.com/" + r.Owner + "/" + r.Repo + ".git" }

var remoteForms = []*regexp.Regexp{
	regexp.MustCompile(`^https://github\.com/([A-Za-z0-9-]+)/([A-Za-z0-9._-]+?)(?:\.git)?/?$`),
	regexp.MustCompile(`^(?:ssh://)?git@github\.com[:/]([A-Za-z0-9-]+)/([A-Za-z0-9._-]+?)(?:\.git)?/?$`),
}

// ParseRemote reads owner and repository from a github.com remote URL, HTTPS or SSH.
func ParseRemote(u string) (Remote, error) {
	for _, re := range remoteForms {
		if m := re.FindStringSubmatch(strings.TrimSpace(u)); m != nil {
			return Remote{Owner: m[1], Repo: m[2]}, nil
		}
	}
	return Remote{}, fmt.Errorf("remote %q is not a github.com repository", u)
}

// Origin reads the repository that dir's origin remote points at.
func Origin(ctx context.Context, dir string) (Remote, error) {
	out, err := git(ctx, dir, nil, "remote", "get-url", "origin")
	if err != nil {
		return Remote{}, err
	}
	return ParseRemote(out)
}

// Branch is the branch checked out in dir. A detached HEAD is an error.
func Branch(ctx context.Context, dir string) (string, error) {
	out, err := git(ctx, dir, nil, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return "", errors.New("not on a branch (detached HEAD): push only a lane's own branch")
	}
	return out, nil
}

// Subject is the subject line of the commit at HEAD.
func Subject(ctx context.Context, dir string) (string, error) {
	return git(ctx, dir, nil, "log", "-1", "--format=%s")
}

// Env is the environment for a git process that reads no global or system config: base
// minus every GIT_* variable and askpass program, plus no prompt, no credential helper, and
// the given config pairs.
func Env(base []string, config ...[2]string) []string {
	var env []string
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "GIT_") || k == "SSH_ASKPASS" {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	)
	config = append([][2]string{{"credential.helper", ""}}, config...)
	env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(config)))
	for i, kv := range config {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv[1]))
	}
	return env
}

// auth is the config that makes header the only authentication to github.com.
func auth(header string) [2]string { return [2]string{"http.https://github.com/.extraheader", header} }

// Pushed is the commit hyp last pushed from dir's branch, recorded the way git push records
// it (refs/remotes/origin/<branch>), or "" if there is no record.
func Pushed(ctx context.Context, dir, branch string) string {
	out, err := git(ctx, dir, Env(os.Environ()), "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch)
	if err != nil {
		return ""
	}
	return out
}

// RecordPushed records sha as pushed from dir's branch, with no token in the environment and
// the lane's hooks off (a ref update fires reference-transaction).
func RecordPushed(ctx context.Context, dir, branch, sha string) error {
	_, err := git(ctx, dir, Env(os.Environ(), [2]string{"core.hooksPath", "/dev/null"}),
		"update-ref", "refs/remotes/origin/"+branch, sha)
	return err
}

// Stage is a throwaway bare repository holding one branch copied from a lane's repository.
type Stage struct {
	dir    string
	branch string
}

// NewStage copies branch from the repository at src into a new bare repository, of the same
// object format, that has no hooks and no config of the lane's. Close removes it.
func NewStage(ctx context.Context, src, branch string) (*Stage, error) {
	// The fetch runs in the stage, so a relative src would name the stage itself.
	src, err := filepath.Abs(src)
	if err != nil {
		return nil, err
	}
	s, err := newStage(ctx, src, branch)
	if err != nil {
		return nil, err
	}
	ref := "refs/heads/" + branch
	if _, err := git(ctx, s.dir, Env(os.Environ()), "fetch", "--quiet", "--no-tags", src, ref+":"+ref); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// NewFetchStage makes an empty stage to fetch branch from GitHub into before it is copied
// into the repository at dst, so the token never enters a git process that reads dst's
// config: a url.insteadOf or proxy set there could send it elsewhere. Close removes it.
func NewFetchStage(ctx context.Context, dst, branch string) (*Stage, error) {
	if _, err := git(ctx, ".", Env(os.Environ()), "check-ref-format", "refs/heads/"+branch); err != nil || strings.HasPrefix(branch, "-") {
		return nil, fmt.Errorf("not a branch name: %q", branch)
	}
	return newStage(ctx, dst, branch)
}

// newStage makes an empty bare repository with the object format of the repository at like,
// and no hooks and no config of its.
func newStage(ctx context.Context, like, branch string) (*Stage, error) {
	dir, err := os.MkdirTemp("", "hyp-stage-")
	if err != nil {
		return nil, err
	}
	s := &Stage{dir: dir, branch: branch}
	clean := Env(os.Environ())
	// The stage must hash objects the way the lane does: git will not fetch between a SHA-1
	// and a SHA-256 repository.
	format, err := git(ctx, like, clean, "rev-parse", "--show-object-format")
	if err != nil {
		s.Close()
		return nil, err
	}
	if format != "sha1" && format != "sha256" {
		s.Close()
		return nil, fmt.Errorf("unknown object format %q", format)
	}
	if _, err := git(ctx, dir, clean, "init", "--quiet", "--bare", "--template=", "--object-format="+format); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Close removes the stage.
func (s *Stage) Close() error { return os.RemoveAll(s.dir) }

// Head is the commit the staged branch points at.
func (s *Stage) Head(ctx context.Context) (string, error) {
	return git(ctx, s.dir, Env(os.Environ()), "rev-parse", "refs/heads/"+s.branch)
}

// RemoteHead is the commit the branch points at on url, or "" if it does not exist there.
func (s *Stage) RemoteHead(ctx context.Context, url, header string) (string, error) {
	out, err := git(ctx, s.dir, Env(os.Environ(), auth(header)), "ls-remote", "--heads", url, "refs/heads/"+s.branch)
	if err != nil {
		return "", err
	}
	sha, _, _ := strings.Cut(out, "\t")
	return sha, nil
}

// Push pushes the staged branch to the same name at url, authenticated only by header.
// With lease set, it may replace the remote branch only if the remote is still at that
// commit; with lease empty, the branch must be new there or fast-forward.
func (s *Stage) Push(ctx context.Context, url, header, lease string) error {
	ref := "refs/heads/" + s.branch
	args := []string{"push", "--porcelain", "--no-verify"}
	if lease != "" {
		args = append(args, "--force-with-lease="+ref+":"+lease)
	}
	args = append(args, url, ref+":"+ref)
	_, err := git(ctx, s.dir, Env(os.Environ(), auth(header)), args...)
	return err
}

// Fetch fetches the branch from url into the stage, authenticated only by header.
func (s *Stage) Fetch(ctx context.Context, url, header string) error {
	ref := "refs/heads/" + s.branch
	_, err := git(ctx, s.dir, Env(os.Environ(), auth(header)), "fetch", "--quiet", "--no-tags", url, "+"+ref+":"+ref)
	return err
}

// Deliver copies the staged branch into the repository at dir as origin/<branch>: a local
// fetch with no token in the environment and dir's hooks off.
func (s *Stage) Deliver(ctx context.Context, dir string) error {
	_, err := git(ctx, dir, Env(os.Environ(), [2]string{"core.hooksPath", "/dev/null"}),
		"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", s.dir,
		"+refs/heads/"+s.branch+":refs/remotes/origin/"+s.branch)
	return err
}

// Git runs one git command in dir with env (nil inherits the environment) and returns its
// standard output. Callers that act on a lane's repository build env with Env, so the
// lane's hooks and the credentials stay out of it.
func Git(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	return git(ctx, dir, env, args...)
}

// git runs one git command in dir. With env nil it inherits the environment. Its error
// carries git's stderr and stdout, which never hold the header (git does not print config
// values); stdout matters for push --porcelain, which reports why a ref was rejected there.
func git(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, clonedir.Args(dir, args...)...)...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if out := strings.TrimSpace(stdout.String()); out != "" {
			msg += "\n" + out
		}
		return "", fmt.Errorf("git %s: %v: %s", args[0], err, msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}
