package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
)

const adapterUsage = `  gh-hyperion adapter check [-C dir] [--json]
      Finds .hyperion.toml from dir up to the repository root and checks it
      (docs/adapter.md). Prints every bad key, one per line, and exits 1; --json
      prints the file with its defaults filled in instead of the summary line. The host
      overlay (<project>.toml in ~/.hyperion, else ~/.config/hyperion) is read after the adapter and may set
      host keys only (host.name, host.lanes, host.worktree, host.verify_slots, host.sandbox,
      host.sandbox_read_only, host.lane_processes, host.lane_memory_mb, harness.order, models);
      a policy or unknown key in it is an error naming the key. With an overlay, the summary is followed
      by the keys it set and each host key's value and source file. A "reviewer:" line follows
      the summary: the tier M reviewer's setting (review.reviewer: "none", the default, or
      "<harness>:<model>") and where it came from, the adapter file or the default. When a board
      token is at hand ($HYPERION_BOARD_TOKEN or the board-token file; gh is not asked) it
      also opens the board and warns on standard error if it has no Lane field, so lanes
      cannot run; a board it cannot read is a note. Neither changes the exit code.`

// adapterCheck exits 0 for a good adapter, 1 for one with bad keys, and 2 when there is no
// adapter to check or the arguments are wrong.
func adapterCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("adapter check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("C", ".", "a directory in the project")
	asJSON := fs.Bool("json", false, "print the adapter with defaults filled in")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+adapterUsage)
		return 2
	}
	a, path, err := adapter.Load(*dir)
	var bad *adapter.Errors
	switch {
	case errors.As(err, &bad):
		fmt.Fprintln(stdout, bad)
		return 1
	case err != nil:
		fmt.Fprintln(stderr, "adapter check:", err)
		return 2
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(a); err != nil {
			fmt.Fprintln(stderr, "adapter check:", err)
			return 2
		}
	} else {
		fmt.Fprintf(stdout, "adapter: %s ok (project %s, board %s, %d lane%s)\n",
			path, a.Project.Name, a.Project.Board, a.Project.MaxLanes, plural(a.Project.MaxLanes))
		fmt.Fprintf(stdout, "reviewer: %s\n", reviewerSetting(a))
		printOverlay(stdout, a)
	}
	checkBoardLane(stderr, a)
	return 0
}

// checkBoardLane reads the adapter's board when a board token is at hand and warns of a
// missing Lane field. It asks only the environment and the token file, never gh, and never
// fails the check: no token means no look, and a board it cannot read is a note.
func checkBoardLane(stderr io.Writer, a *adapter.Adapter) {
	noGh := func(context.Context) (string, error) { return "", errors.New("gh is not asked") }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tok, err := board.Token(ctx, os.Getenv, boardTokenPath(), noGh)
	if err != nil {
		return
	}
	spec, err := board.ParseSpec(a.Project.Board)
	if err != nil {
		return
	}
	t, err := board.Open(ctx, board.Config{Board: spec, Token: tok, API: boardAPI})
	if err != nil {
		fmt.Fprintln(stderr, "adapter check: board not checked:", err)
		return
	}
	warnNoLane(stderr, "adapter check", t)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// reviewerSetting says how the tier M reviewer is set and where the setting came from:
// "none (default)" or "claude:acme-reviewer-model (/repo/.hyperion.toml)". "none" is the
// default, so a project that never names the key has the reviewer off.
func reviewerSetting(a *adapter.Adapter) string {
	from := a.ReviewerFrom
	if from == "" {
		from = "default"
	}
	v := a.Review.Reviewer
	if v == "" {
		v = adapter.ReviewerNone
	}
	if from == "default" {
		return v + " (default)"
	}
	return v + " (" + from + ")"
}

// printOverlay says, after the summary line, which overlay file this host read and the host
// keys it set, then every host key with its value and the file it came from. It prints
// nothing when no overlay is in force and no host key is set outside the defaults.
func printOverlay(w io.Writer, a *adapter.Adapter) {
	if a.Overlay == "" {
		return
	}
	fmt.Fprintf(w, "overlay: %s sets %s\n", a.Overlay, strings.Join(a.OverlayKeys(), ", "))
	for _, k := range a.HostKeys() {
		fmt.Fprintf(w, "  %s = %s (%s)\n", k.Key, k.Value, k.Source)
	}
}
