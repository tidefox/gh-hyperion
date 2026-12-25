package lane

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/lane/clonedir"
	"github.com/tidefox/gh-hyperion/internal/push"
)

// RunningChanges returns, by item ID, the files each running lane's worktree has changed
// against its base, for PickInput.Changed. A lane whose changes cannot be read (no record on
// this host, a missing worktree, a git failure) has no entry, so its predicted paths stand
// alone, and a warning says so. base is used for a record that names none. With no Ready item
// there is nothing to compare, and nothing is read.
func RunningChanges(ctx context.Context, items []board.Item, local []Info, base string) (map[string][]string, []string) {
	if !slices.ContainsFunc(items, func(it board.Item) bool { return it.Status == board.Ready }) {
		return nil, nil
	}
	records := map[string]Info{}
	for _, rec := range local {
		records[strings.TrimSpace(rec.Item)] = rec
	}
	changed := map[string][]string{}
	var warnings []string
	for _, it := range Running(mergeLocal(items, local)) {
		var files []string
		err := errors.New("no record of it on this host")
		if rec, ok := records[it.ID]; ok {
			if rec.Base == "" {
				rec.Base = base
			}
			files, err = changedFiles(ctx, rec.Worktree, rec.Base)
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("the files lane %s (%s) changed cannot be read, so only its predicted paths are compared: %s",
				it.Lane, Describe(it), strings.Join(strings.Fields(err.Error()), " ")))
			continue
		}
		changed[it.ID] = files
	}
	return changed, warnings
}

// changedFiles returns the files the worktree changed since it left base, sorted: committed,
// staged, unstaged and untracked (but not ignored). It writes nothing, not even the index,
// since the lane is at work there.
func changedFiles(ctx context.Context, worktree, base string) ([]string, error) {
	if worktree == "" {
		return nil, errors.New("its record names no worktree")
	}
	want, err := os.Stat(worktree)
	if err != nil {
		return nil, err
	}
	// The lane can edit the repository's config, so git runs with its hooks and fsmonitor off
	// and without any GitHub credential.
	env := append(push.Env(LaneEnv(os.Environ()), [2]string{"core.hooksPath", "/dev/null"}, [2]string{"core.fsmonitor", "false"}),
		"GIT_OPTIONAL_LOCKS=0")
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", worktree}, clonedir.Args(worktree, args...)...)...)
		cmd.Env = env
		out, err := cmd.Output()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(exit.Stderr)))
		}
		return string(out), err
	}
	// A directory that is no longer a worktree would answer for a repository above it.
	top, err := git("rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	if got, err := os.Stat(strings.TrimRight(top, "\n")); err != nil || !os.SameFile(want, got) {
		return nil, fmt.Errorf("%s is not a git worktree", worktree)
	}
	mb, err := git("merge-base", base, "HEAD")
	if err != nil {
		return nil, err
	}
	mb = strings.TrimSpace(mb)
	diff := []string{"diff", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=dirty", "-z"}
	var files []string
	for _, args := range [][]string{
		append(diff, mb, "HEAD", "--"), // committed, even if since undone in the worktree
		append(diff, mb, "--"),         // the worktree as it is, staged or not
		{"ls-files", "--others", "--exclude-standard", "-z"},
	} {
		out, err := git(args...)
		if err != nil {
			return nil, err
		}
		for _, f := range strings.Split(out, "\x00") {
			if f != "" && !strings.HasPrefix(f, Dir+"/") {
				files = append(files, f)
			}
		}
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}
