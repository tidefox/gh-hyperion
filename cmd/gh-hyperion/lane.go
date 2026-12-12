package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const laneUsage = `  gh-hyperion lane done [-C dir] [--force] [--json] <item>
      Finishes a lane. Runs the adapter's commands.cleanup in the lane's worktree, removes
      the worktree (git refuses one with uncommitted work; --force removes it anyway, and
      goes on past a failed cleanup or a lane this host has no record of), appends a
      "close" line to the journal, and clears the item's Lane on the board, which frees
      the slot. The branch is kept. It can be run again: a step already done is skipped.
      It does not move the item: after a merge, run "board move <item> done" too (the
      foreman's close step does both).
      Exit 0 on success, 1 on a refusal or error, 2 on bad usage.
  gh-hyperion lane record [-C dir] <item>
      Prints a claimed lane's record as JSON, from the state directory: what rex/lane.lua
      reopens a lane from (the command, the variables to remove, the settings). <item> is
      the board item's ID. Never reads the worktree, which the agent controls.`

// cleanupWait bounds the adapter's cleanup command.
const cleanupWait = 10 * time.Minute

func laneCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "record" {
		return laneRecordCmd(args[1:], stdout, stderr)
	}
	if len(args) == 0 || args[0] != "done" {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	var dir string
	var force, asJSON bool
	fs := flag.NewFlagSet("lane done", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.BoolVar(&force, "force", false, "remove a worktree with changes, and go on past a failed cleanup")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args[1:])
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupWait+3*time.Minute)
	defer cancel()
	res, err := doLaneDone(ctx, dir, rest[0], force, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "lane done:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "lane done", res)
	}
	for _, s := range res.Steps {
		fmt.Fprintln(stdout, s)
	}
	return 0
}

// laneRecordCmd prints a lane's record from the state directory.
func laneRecordCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	fs := flag.NewFlagSet("lane record", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "lane record:", err)
		return 1
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "lane record:", err)
		return 1
	}
	rec, err := lane.ReadState(jr, a.Project.Name, rest[0])
	if err != nil {
		fmt.Fprintln(stderr, "lane record:", err)
		return 1
	}
	return printJSON(stdout, stderr, "lane record", rec)
}

// doneResult says what `lane done` did.
type doneResult struct {
	Item     string   `json:"item"`
	Branch   string   `json:"branch,omitempty"`
	Worktree string   `json:"worktree,omitempty"`
	Steps    []string `json:"steps"` // one line per step, done or skipped
}

func doLaneDone(ctx context.Context, dir, ref string, force bool, stderr io.Writer) (doneResult, error) {
	a, adapterPath, err := loadProject(dir)
	if err != nil {
		return doneResult{}, err
	}
	repo := lane.Repo{Dir: filepath.Dir(adapterPath)}
	t, err := openTracker(ctx, a)
	if err != nil {
		return doneResult{}, err
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return doneResult{}, err
	}
	item, err := board.Find(items, ref)
	if err != nil {
		return doneResult{}, err
	}
	jr, err := journal.New("")
	if err != nil {
		return doneResult{}, err
	}
	entries, err := jr.Read(a.Project.Name, item.ID)
	if err != nil {
		return doneResult{}, err
	}
	res := doneResult{Item: item.ID}
	step := func(format string, args ...any) { res.Steps = append(res.Steps, fmt.Sprintf(format, args...)) }

	claim, open := openClaim(entries)
	switch {
	case open:
		res.Worktree, _ = claim.Fields["worktree"].(string)
		res.Branch, _ = claim.Fields["branch"].(string)
	case item.Lane == "":
		return doneResult{}, fmt.Errorf("%s is in no lane", lane.Describe(item))
	case !hasClaim(entries) && !force:
		return doneResult{}, fmt.Errorf("%s holds lane %s, but this host has no record of claiming it; the lane may run on another host. --force frees the lane without touching any worktree", lane.Describe(item), item.Lane)
	}

	if res.Worktree != "" {
		if err := finishWorktree(ctx, a.Commands.Cleanup, a.Project.Name, item.ID, repo, &res, force, step, stderr); err != nil {
			return doneResult{}, err
		}
	}
	if open {
		if _, err := jr.Append(a.Project.Name, item.ID, lane.KindClose, map[string]any{"worktree": res.Worktree, "branch": res.Branch, "forced": force}); err != nil {
			return doneResult{}, err
		}
		step("journal closed")
		// The record and settings go with the lane; a record left behind would still name its
		// worktree to the hooks, and a later lane of the same item starts from its own.
		if err := lanerec.RemoveState(jr, a.Project.Name, item.ID); err != nil {
			return doneResult{}, fmt.Errorf("the journal is closed, but the lane's record could not be removed (run lane done again): %w", err)
		}
	}
	if item.Lane != "" {
		if _, err := t.SetLane(ctx, item.ID, ""); err != nil {
			return doneResult{}, fmt.Errorf("the worktree is gone and the journal closed, but the lane is still held (run lane done again): %w", err)
		}
		step("lane %s freed", item.Lane)
	} else {
		step("lane already free")
	}
	return res, nil
}

// finishWorktree runs the project's cleanup in a lane's worktree and removes it. A worktree
// that is already gone is skipped, so the command can be run again.
func finishWorktree(ctx context.Context, cleanup, project, item string, repo lane.Repo, res *doneResult, force bool, step func(string, ...any), stderr io.Writer) error {
	wt := res.Worktree
	if _, err := os.Stat(wt); err != nil {
		step("worktree %s already gone", wt)
		repo.Git(ctx, "worktree", "prune")
		return nil
	}
	if cleanup != "" {
		out, code, timedOut := hook.Shell(ctx, wt, cleanup, []string{
			"HYPERION_PROJECT=" + project, "HYPERION_ITEM=" + item, "HYPERION_BRANCH=" + res.Branch, "HYPERION_WORKTREE=" + wt,
		}, cleanupWait)
		if code != 0 || timedOut {
			why := fmt.Sprintf("exit code %d", code)
			if timedOut {
				why = "it did not finish in " + cleanupWait.String()
			}
			if !force {
				return fmt.Errorf("cleanup `%s` failed (%s); fix it and run again, or use --force:\n%s", cleanup, why, out)
			}
			fmt.Fprintf(stderr, "lane done: cleanup `%s` failed (%s); going on, --force:\n%s\n", cleanup, why, out)
			step("cleanup failed (%s), forced past", why)
		} else {
			step("cleanup ran: %s", cleanup)
		}
	}
	if _, err := os.Stat(wt); err != nil { // a cleanup such as `make clean-worktrees` may remove it itself
		repo.Git(ctx, "worktree", "prune")
		step("worktree %s removed by the cleanup; branch %s kept", wt, res.Branch)
		return nil
	}
	if err := repo.RemoveWorktree(ctx, wt, force); err != nil {
		return fmt.Errorf("%w (--force removes a worktree with uncommitted work)", err)
	}
	step("worktree %s removed; branch %s kept", wt, res.Branch)
	return nil
}

// hasClaim reports whether the journal holds any claim.
func hasClaim(entries []journal.Entry) bool {
	for _, e := range entries {
		if e.Kind == lane.KindClaim {
			return true
		}
	}
	return false
}
