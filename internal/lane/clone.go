package lane

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
)

// A sandboxed lane's directory is not a linked worktree but a repository of its own that borrows
// the main checkout's objects (docs/adr/0038-lanes-sandboxed-with-bubblewrap.md), so that nothing
// the lane commits is written to the main checkout. Such a directory is a "lane clone".

// Keys in git config. The main checkout lists the clones that borrow from it, and whether hyp is
// the one that told it to prune nothing. A clone names its lane's branch.
const (
	keyBorrower = "hyperion.borrower"
	keyPrecious = "hyperion.precious"
	keyBranch   = "hyperion.branch"
	precious    = "extensions.preciousObjects"
)

// IsClone reports whether path is the top of a lane clone.
func IsClone(path string) bool {
	top, ok := clonedir.Top(path)
	abs, err := filepath.Abs(path)
	return ok && err == nil && top == abs
}

func (r Repo) commonDir(ctx context.Context) (string, error) {
	return Git(ctx, r.Dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

// Clones lists the directories of the lane clones that borrow this repository's objects.
func (r Repo) Clones(ctx context.Context) ([]string, error) {
	// --default is not for --get-all: a key that is not there is exit 1 and no output.
	out, err := Git(ctx, r.Dir, "config", "--local", "--null", "--list")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, kv := range strings.Split(out, "\x00") {
		if k, v, ok := strings.Cut(kv, "\n"); ok && k == keyBorrower {
			paths = append(paths, v)
		}
	}
	return paths, nil
}

// borrowLock holds the list of borrowers still while it is read and written.
func (r Repo) borrowLock(ctx context.Context) (func(), error) {
	common, err := r.commonDir(ctx)
	if err != nil {
		return nil, err
	}
	return Lock(filepath.Join(common, "hyperion-borrow.lock"))
}

// borrow records that the clone at path, which must exist, borrows this repository's objects,
// and stops git from removing any: a lane may use any object here, also one that no ref of this
// repository reaches. With extensions.preciousObjects, git gc prunes and repacks nothing, and
// git prune and git repack -d refuse.
func (r Repo) borrow(ctx context.Context, path string) error {
	release, err := r.borrowLock(ctx)
	if err != nil {
		return err
	}
	defer release()
	if v, _ := Git(ctx, r.Dir, "config", "--local", "--type=bool", "--get", precious); v != "true" {
		// The mark first: a failure between the two leaves nothing that stays set.
		if _, err := Git(ctx, r.Dir, "config", "--local", keyPrecious, "true"); err != nil {
			return err
		}
		if _, err := Git(ctx, r.Dir, "config", "--local", precious, "true"); err != nil {
			return err
		}
	}
	_, err = Git(ctx, r.Dir, "config", "--local", "--add", keyBorrower, path)
	return err
}

// ReleaseClones takes off the list of borrowers every directory that is gone. When none is left,
// git may prune here again, unless it was told not to before hyp came.
func (r Repo) ReleaseClones(ctx context.Context) error {
	release, err := r.borrowLock(ctx)
	if err != nil {
		return err
	}
	defer release()
	paths, err := r.Clones(ctx)
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(slices.Clone(paths), func(p string) bool {
		_, err := os.Lstat(p)
		return errors.Is(err, fs.ErrNotExist)
	})
	if len(kept) != len(paths) {
		if _, err := Git(ctx, r.Dir, "config", "--local", "--unset-all", keyBorrower); err != nil {
			return err
		}
		for _, p := range kept {
			if _, err := Git(ctx, r.Dir, "config", "--local", "--add", keyBorrower, p); err != nil {
				return err
			}
		}
	}
	if len(kept) > 0 {
		return nil
	}
	if v, _ := Git(ctx, r.Dir, "config", "--local", "--get", keyPrecious); v != "true" {
		return nil
	}
	if _, err := Git(ctx, r.Dir, "config", "--local", "--unset-all", precious); err != nil {
		return err
	}
	_, err = Git(ctx, r.Dir, "config", "--local", "--unset-all", keyPrecious)
	return err
}

// AddClone makes a sandboxed lane's directory: a clone at path that borrows this repository's
// objects, on a new branch from base. It has this repository's remotes and remote-tracking
// refs, so base means there what it means here, and the identity commits are made with here.
func (r Repo) AddClone(ctx context.Context, branch, path, base string) (err error) {
	sha, err := Git(ctx, r.Dir, "rev-parse", "--verify", base+"^{commit}")
	if err != nil {
		return err
	}
	common, err := r.commonDir(ctx)
	if err != nil {
		return err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(path), r.ReleaseClones(context.WithoutCancel(ctx)))
		}
	}()
	// Before the clone: from its first borrowed object on, nothing here may be pruned.
	if err := r.borrow(ctx, path); err != nil {
		return err
	}
	if _, err := Git(ctx, r.Dir, "-c", "core.hooksPath=/dev/null", "clone", "--quiet", "--shared", "--no-checkout", "--template=", "--", common, path); err != nil {
		return err
	}
	// A commondir file sends git to another repository. This one names the clone's own, and is
	// there so that a sandbox can show it read only.
	if err := os.WriteFile(filepath.Join(path, ".git", "commondir"), []byte(".\n"), 0o644); err != nil {
		return err
	}
	in := func(args ...string) error {
		_, err := Git(ctx, path, args...)
		return err
	}
	// The mark first: it turns hooks off for every git below (clonedir.Args).
	for _, kv := range [][2]string{{"hyperion.lane", "true"}, {keyBranch, branch}} {
		if err := in("config", kv[0], kv[1]); err != nil {
			return err
		}
	}
	for _, key := range []string{"user.name", "user.email"} {
		if v, err := Git(ctx, r.Dir, "config", "--get", key); err == nil && v != "" {
			if err := in("config", key, v); err != nil {
				return err
			}
		}
	}
	if err := r.cloneRemotes(ctx, common, path); err != nil {
		return err
	}
	// A clone has a local branch only for what was checked out here. A base that is a local
	// branch is made too.
	if _, err := Git(ctx, r.Dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+base); err == nil {
		if err := in("update-ref", "refs/heads/"+base, sha); err != nil {
			return err
		}
	}
	// -f: with --no-checkout the files are not there yet, also when sha is already HEAD.
	if err := in("checkout", "--quiet", "-f", "--no-track", "-b", branch, sha); err != nil {
		return err
	}
	heads, err := Git(ctx, path, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	if err != nil {
		return err
	}
	for _, h := range strings.Fields(heads) {
		if h != branch && h != base {
			if err := in("branch", "--quiet", "-D", "--", h); err != nil {
				return err
			}
		}
	}
	return nil
}

// cloneRemotes gives the clone at path the remotes of this repository, at their real URLs, and
// its remote-tracking refs in place of the ones the clone made of this repository's branches.
func (r Repo) cloneRemotes(ctx context.Context, common, path string) error {
	in := func(args ...string) error {
		_, err := Git(ctx, path, args...)
		return err
	}
	names, err := Git(ctx, r.Dir, "remote")
	if err != nil {
		return err
	}
	// Fails when the clone made none, which is fine.
	in("symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
	if err := in("fetch", "--quiet", "--no-tags", "--prune", common, "+refs/remotes/*:refs/remotes/*"); err != nil {
		return err
	}
	if !slices.Contains(strings.Fields(names), "origin") {
		// Not `remote remove`, which would take the refs of another remote's name with it.
		if err := in("config", "--remove-section", "remote.origin"); err != nil {
			return err
		}
	}
	for _, name := range strings.Fields(names) {
		url, err := Git(ctx, r.Dir, "remote", "get-url", name)
		if err != nil {
			return err
		}
		if name == "origin" {
			err = in("remote", "set-url", name, url)
		} else {
			err = in("remote", "add", name, url)
		}
		if err != nil {
			return err
		}
	}
	syms, err := Git(ctx, r.Dir, "for-each-ref", "--format=%(refname) %(symref)", "refs/remotes")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(syms, "\n") {
		if name, target, ok := strings.Cut(line, " "); ok && target != "" {
			if err := in("symbolic-ref", name, target); err != nil {
				return err
			}
		}
	}
	return nil
}

// KeepBranch fetches a lane clone's branch into this repository, so that removing the clone
// loses none of its commits. It never moves a branch here backwards or sideways. Without force
// it refuses a clone whose branch cannot be kept so, or that has commits anywhere else that this
// repository does not hold. With force, a branch that cannot be updated is saved under
// refs/hyperion/saved instead.
func (r Repo) KeepBranch(ctx context.Context, path string, force bool) error {
	branch, err := Git(ctx, path, "config", "--get", keyBranch)
	if err != nil {
		return fmt.Errorf("the clone %s names no branch: %w", path, err)
	}
	ref := "refs/heads/" + branch
	if _, err := Git(ctx, path, "rev-parse", "--verify", "--quiet", ref); err != nil {
		if force {
			return nil
		}
		return fmt.Errorf("the clone %s has no branch %s", path, branch)
	}
	fetch := func(spec string) error {
		_, err := Git(ctx, r.Dir, "-c", "core.hooksPath=/dev/null", "fetch", "--quiet", "--no-tags", "--no-write-fetch-head",
			"--no-recurse-submodules", path, spec)
		return err
	}
	if err := fetch(ref + ":" + ref); err != nil {
		if !force {
			return fmt.Errorf("the branch %s of %s cannot be fetched into %s: %w", branch, path, r.Dir, err)
		}
		if err := fetch("+" + ref + ":refs/hyperion/saved/" + branch); err != nil {
			return fmt.Errorf("the branch %s of %s cannot be saved in %s: %w", branch, path, r.Dir, err)
		}
	}
	if force {
		return nil
	}
	tips, err := Git(ctx, path, "for-each-ref", "--format=%(objectname)", "refs/heads", "refs/stash")
	if err != nil {
		return err
	}
	if head, err := Git(ctx, path, "rev-parse", "--verify", "HEAD"); err == nil {
		tips += "\n" + head
	}
	for _, tip := range strings.Fields(tips) {
		n, err := Git(ctx, path, "rev-list", "--count", tip, "--not", ref, "--remotes")
		if err != nil {
			return err
		}
		if n == "0" {
			continue
		}
		if held, err := Git(ctx, r.Dir, "for-each-ref", "--count=1", "--contains="+tip); err == nil && held != "" {
			continue
		}
		return fmt.Errorf("the clone %s holds commits at %s that are not on %s", path, shortHash(tip), branch)
	}
	return nil
}

// removeClone removes a lane clone once its branch is kept here. As git worktree remove does,
// without force it refuses one with changes or with submodules checked out.
func (r Repo) removeClone(ctx context.Context, path string, force bool) error {
	if !force {
		if _, err := os.Lstat(filepath.Join(path, ".git", "modules")); err == nil {
			return fmt.Errorf("the clone %s has submodules, whose work cannot be checked", path)
		}
		out, err := Git(ctx, path, "status", "--porcelain", "--untracked-files=normal")
		if err != nil {
			return err
		}
		if out != "" {
			return fmt.Errorf("the clone %s contains modified or untracked files", path)
		}
	}
	if err := r.KeepBranch(ctx, path, force); err != nil {
		return err
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	return r.ReleaseClones(ctx)
}
