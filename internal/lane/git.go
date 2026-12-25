package lane

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
	"github.com/tidefox/gh-hyperion/internal/push"
)

// Git runs git in dir and returns its standard output without the trailing newline. A
// failure carries git's own message. Variables that point git at another repository are
// dropped, so a hyp run from inside a hook still acts on dir.
func Git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", clonedir.Args(dir, args...)...)
	cmd.Dir = dir
	cmd.Env = cleanEnv(os.Environ())
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

func cleanEnv(env []string) []string {
	drop := map[string]bool{"GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_INDEX_FILE": true, "GIT_COMMON_DIR": true,
		"GIT_OBJECT_DIRECTORY": true, "GIT_PREFIX": true, "GIT_NAMESPACE": true}
	var out []string
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		if !drop[k] {
			out = append(out, e)
		}
	}
	return out
}

// LaneEnv is env as a process that runs a lane's own code should see it: without the
// variables that point git at another repository, and without any GitHub credential (the
// lane's own environment has none either, ADR 0003).
func LaneEnv(env []string) []string {
	drop := map[string]bool{}
	for _, v := range credentialVars {
		drop[v] = true
	}
	var out []string
	for _, e := range cleanEnv(env) {
		if k, _, _ := strings.Cut(e, "="); !drop[k] {
			out = append(out, e)
		}
	}
	return out
}

// Repo is the project's repository, as seen from the directory holding the adapter.
type Repo struct{ Dir string }

// CheckBase fails unless base names a commit.
func (r Repo) CheckBase(ctx context.Context, base string) error {
	if _, err := Git(ctx, r.Dir, "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
		return fmt.Errorf("project.base %q is not a commit here (fetch it, or change the adapter)", base)
	}
	return nil
}

// BranchExists reports whether a local branch has this name.
func (r Repo) BranchExists(ctx context.Context, branch string) bool {
	_, err := Git(ctx, r.Dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// BranchTip returns the commit SHA at the tip of local branch.
func (r Repo) BranchTip(ctx context.Context, branch string) (string, error) {
	return Git(ctx, r.Dir, "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
}

// CommitsAhead returns how many commits local branch has that base does not.
func (r Repo) CommitsAhead(ctx context.Context, base, branch string) (int, error) {
	out, err := Git(ctx, r.Dir, "rev-list", "--count", base+"..refs/heads/"+branch, "--")
	if err != nil {
		return 0, err
	}
	var n int
	if _, err := fmt.Sscanf(out, "%d", &n); err != nil {
		return 0, fmt.Errorf("git rev-list: unexpected count %q", out)
	}
	return n, nil
}

// AddWorktree makes a lane's worktree: a new branch from base, checked out at path. The
// branch does not track base, so a plain `git push` of it can never go to the base.
func (r Repo) AddWorktree(ctx context.Context, branch, path, base string) error {
	_, err := Git(ctx, r.Dir, "worktree", "add", "--no-track", "-b", branch, path, base)
	return err
}

// RemoveWorktree removes a lane's directory, a worktree or a lane clone. Without force one with
// changes in it is refused. A clone's branch is fetched here first.
func (r Repo) RemoveWorktree(ctx context.Context, path string, force bool) error {
	if IsClone(path) {
		return r.removeClone(ctx, path, force)
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	_, err := Git(ctx, r.Dir, append(args, path)...)
	return err
}

// DeleteBranch deletes a local branch. Git refuses if it is checked out in any worktree.
// Callers must verify the branch is safe to remove (undoing a fresh claim, no commits
// beyond the base, or its pull request merged at its tip); never force-delete on --force.
func (r Repo) DeleteBranch(ctx context.Context, branch string) error {
	_, err := Git(ctx, r.Dir, "branch", "-D", "--", branch)
	return err
}

// DeleteBranchAt deletes local branch only if its tip is still expectedTip (when non-empty).
func (r Repo) DeleteBranchAt(ctx context.Context, branch, expectedTip string) error {
	if expectedTip != "" {
		tip, err := r.BranchTip(ctx, branch)
		if err != nil {
			return err
		}
		if !strings.EqualFold(tip, expectedTip) {
			return fmt.Errorf("branch moved from %s to %s", shortHash(expectedTip), shortHash(tip))
		}
	}
	return r.DeleteBranch(ctx, branch)
}

// Git runs git in the project's repository.
func (r Repo) Git(ctx context.Context, args ...string) (string, error) {
	return Git(ctx, r.Dir, args...)
}

// Worktrees lists the paths of the repository's worktrees.
func (r Repo) Worktrees(ctx context.Context) ([]string, error) {
	out, err := Git(ctx, r.Dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, l := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(l, "worktree "); ok {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// Remote finds the GitHub repository an issue for this project is created in: the remote
// base names ("origin/main" is origin), else origin.
func (r Repo) Remote(ctx context.Context, base string) (push.Remote, error) {
	name := "origin"
	if i := strings.Index(base, "/"); i > 0 {
		if _, err := Git(ctx, r.Dir, "remote", "get-url", base[:i]); err == nil {
			name = base[:i]
		}
	}
	u, err := Git(ctx, r.Dir, "remote", "get-url", name)
	if err != nil {
		return push.Remote{}, fmt.Errorf("no remote %q to take the repository from (pass --repo owner/name): %w", name, err)
	}
	rem, err := push.ParseRemote(u)
	if err != nil {
		return push.Remote{}, fmt.Errorf("%w (pass --repo owner/name)", err)
	}
	return rem, nil
}
