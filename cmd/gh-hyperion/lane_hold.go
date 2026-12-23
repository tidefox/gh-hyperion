package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// closeLanePane closes the Rex pane of an item's lane; no pane at all is not an error. Tests
// replace it.
var closeLanePane = closeRexLanePane

func closeRexLanePane(ctx context.Context, item string) error {
	blocks, err := laneBlocks(ctx, execRex)
	if err != nil {
		return fmt.Errorf("could not look for the lane's pane in Rex: %w", err)
	}
	id, ok := blocks[item]
	if !ok {
		return nil
	}
	if _, err := execRex(ctx, "block", "close", id); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return fmt.Errorf("could not close the lane's pane %s: %w", id, err)
	}
	return nil
}

// holdTarget is the lane an operator's hold, release or stop acts on.
type holdTarget struct {
	a       *adapter.Adapter
	root    string
	t       board.Tracker
	item    board.Item
	jr      *journal.Journal
	entries []journal.Entry
	claim   journal.Entry
}

// openHoldTarget finds the running lane of ref on this host. It refuses a run from inside a
// lane's worktree (a lane does not pause or end itself or another lane) and an item with no
// running lane. verb names the command in the refusals.
func openHoldTarget(ctx context.Context, dir, ref, verb string) (*holdTarget, error) {
	jr, err := journal.New("")
	if err != nil {
		return nil, err
	}
	if _, err := lanerec.FindState(jr, dir); err == nil {
		return nil, fmt.Errorf("this is a lane's worktree; a lane does not %s itself or another lane. Run it from the project's main checkout", verb)
	} else if !errors.Is(err, lanerec.ErrNoLane) {
		return nil, err
	}
	a, root, err := governingAdapter(dir)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, fmt.Errorf("no .hyperion.toml at or above %s", dir)
	}
	t, err := openTracker(ctx, a)
	if err != nil {
		return nil, err
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return nil, err
	}
	item, err := board.Find(items, ref)
	if err != nil {
		return nil, err
	}
	entries, err := jr.Read(a.Project.Name, item.ID)
	if err != nil {
		return nil, err
	}
	claim, ok := openClaim(entries)
	if !ok {
		return nil, fmt.Errorf("%s has no running lane on this host", lane.Describe(item))
	}
	return &holdTarget{a: a, root: root, t: t, item: item, jr: jr, entries: entries, claim: claim}, nil
}

// holdResult is what a hold or release did, as `--json` prints it.
type holdResult struct {
	Item    string `json:"item"`
	Ref     string `json:"ref,omitempty"`
	Held    bool   `json:"held"`    // the lane is held now
	Changed bool   `json:"changed"` // this run journaled the change; false when it was already so
}

// laneHoldCmd and laneReleaseCmd pause a lane and end the pause (docs/lane-contract.md,
// "Operator holds"). The pause is one journal line the foreman reads on every tick.
func laneHoldCmd(args []string, stdout, stderr io.Writer) int {
	return laneHoldVerb("hold", args, stdout, stderr)
}
func laneReleaseCmd(args []string, stdout, stderr io.Writer) int {
	return laneHoldVerb("release", args, stdout, stderr)
}

func laneHoldVerb(verb string, args []string, stdout, stderr io.Writer) int {
	var dir string
	var asJSON bool
	fs := flag.NewFlagSet("lane "+verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project, outside any lane's worktree")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := doLaneHold(ctx, dir, rest[0], verb == "hold")
	if err != nil {
		fmt.Fprintf(stderr, "lane %s: %v\n", verb, err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "lane "+verb, res)
	}
	switch {
	case res.Held && res.Changed:
		fmt.Fprintf(stdout, "%s: held; the foreman leaves it alone until it is released\n", res.Item)
	case res.Held:
		fmt.Fprintf(stdout, "%s: already held\n", res.Item)
	case res.Changed:
		fmt.Fprintf(stdout, "%s: released; the foreman looks at it again on its next tick\n", res.Item)
	default:
		fmt.Fprintf(stdout, "%s: not held\n", res.Item)
	}
	return 0
}

// doLaneHold journals a hold (hold true) or a release, unless the lane is already so.
func doLaneHold(ctx context.Context, dir, ref string, hold bool) (holdResult, error) {
	verb := "release"
	if hold {
		verb = "hold"
	}
	h, err := openHoldTarget(ctx, dir, ref, verb)
	if err != nil {
		return holdResult{}, err
	}
	res := holdResult{Item: h.item.ID, Ref: h.item.Ref(), Held: foreman.Held(h.entries)}
	if hold && foreman.Operator(h.entries) {
		return res, fmt.Errorf("%s is an operator-run lane: the foreman never wakes or judges it, so there is nothing to hold. Stop working it in its session instead", lane.Describe(h.item))
	}
	if res.Held == hold {
		return res, nil
	}
	h.jr.Now = clock
	kind := foreman.KindRelease
	if hold {
		kind = foreman.KindHold
	}
	if _, err := h.jr.Append(h.a.Project.Name, h.item.ID, kind, map[string]any{}); err != nil {
		return res, err
	}
	res.Held, res.Changed = hold, true
	return res, nil
}

// stopResult is what `lane stop` did.
type stopResult struct {
	Item     string   `json:"item"`
	Ref      string   `json:"ref,omitempty"`
	To       string   `json:"to"`
	Branch   string   `json:"branch,omitempty"`
	Worktree string   `json:"worktree,omitempty"`
	Steps    []string `json:"steps"`
}

func laneStopCmd(args []string, stdout, stderr io.Writer) int {
	var dir, to string
	var asJSON bool
	fs := flag.NewFlagSet("lane stop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project, outside any lane's worktree")
	fs.StringVar(&to, "to", board.Ready, "where the item goes: Ready or Inbox")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	status, err := board.ParseStatus(to)
	if err != nil || (status != board.Ready && status != board.Inbox) {
		fmt.Fprintf(stderr, "lane stop: --to must be %s or %s, not %q\n", board.Ready, board.Inbox, to)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := doLaneStop(ctx, dir, rest[0], status, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "lane stop:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "lane stop", res)
	}
	for _, s := range res.Steps {
		fmt.Fprintln(stdout, s)
	}
	return 0
}

// doLaneStop ends a running lane without losing its work: it ends the lane's session (a
// headless lane's turn with its processes, else the lane's pane), moves the item to status,
// frees the slot and journals "stop" and "close". The worktree and the branch stay, and so do
// the commits and files in them. Nothing changes if the session cannot be ended, since a lane
// whose session still runs must not lose its slot. Each step after that is safe to repeat, so
// a run that fails part way is finished by running it again.
func doLaneStop(ctx context.Context, dir, ref, status string, stderr io.Writer) (stopResult, error) {
	h, err := openHoldTarget(ctx, dir, ref, "stop")
	if err != nil {
		return stopResult{}, err
	}
	res := stopResult{Item: h.item.ID, Ref: h.item.Ref(), To: status}
	res.Worktree, _ = h.claim.Fields["worktree"].(string)
	res.Branch, _ = h.claim.Fields["branch"].(string)
	step := func(format string, args ...any) { res.Steps = append(res.Steps, fmt.Sprintf(format, args...)) }

	if foreman.Operator(h.entries) {
		step("operator-run lane: no pane to close")
	} else {
		rec, err := lanerec.ReadState(h.jr, h.a.Project.Name, h.item.ID)
		switch {
		case err != nil && !errors.Is(err, lanerec.ErrNoState):
			// It may be a headless lane, which closing a pane would not end.
			return stopResult{}, fmt.Errorf("nothing was changed: %w", err)
		case rec.Runner == lanerec.RunnerHeadless:
			// The turn lock stays held until the slot is free, so no new turn slips in.
			release, ended, err := lane.StopTurn(h.jr, h.a.Project.Name, h.item.ID)
			if err != nil {
				return stopResult{}, fmt.Errorf("nothing was changed: %w", err)
			}
			defer release()
			if ended {
				step("turn ended with its processes")
			} else {
				step("no turn was running")
			}
			// A pane that showed the turns is only tidied away: the lane needs none.
			if err := closeLanePane(ctx, h.item.ID); err != nil && !errors.Is(err, exec.ErrNotFound) {
				fmt.Fprintln(stderr, "lane stop: warning:", err)
			}
		default:
			if err := closeLanePane(ctx, h.item.ID); err != nil {
				return stopResult{}, fmt.Errorf("nothing was changed: %w", err)
			}
			step("pane closed")
		}
	}
	if h.item.Status == status {
		step("status already %s", status)
	} else {
		if _, err := h.t.Move(ctx, h.item.ID, status); err != nil {
			return stopResult{}, fmt.Errorf("the lane's session is ended but the item did not move (run lane stop again): %w", err)
		}
		step("status %s", status)
	}
	if h.item.Lane != "" {
		if _, err := h.t.SetLane(ctx, h.item.ID, ""); err != nil {
			return stopResult{}, fmt.Errorf("the item moved but its lane is still held (run lane stop again): %w", err)
		}
		step("lane %s freed", h.item.Lane)
	} else {
		step("lane already free")
	}

	h.jr.Now = clock
	project, item := h.a.Project.Name, h.item.ID
	if _, err := h.jr.Append(project, item, foreman.KindStop, map[string]any{"to": status, "worktree": res.Worktree, "branch": res.Branch}); err != nil {
		return stopResult{}, err
	}
	closeFields := map[string]any{
		"worktree": res.Worktree, "branch": res.Branch, "branch_deleted": false, "forced": false,
		"stopped": true, "to": status,
	}
	lanerec.SummarizeRun(h.entries).ApplyFields(closeFields)
	if _, err := h.jr.Append(project, item, lane.KindClose, closeFields); err != nil {
		return stopResult{}, err
	}
	step("journal closed")
	// The record and its settings go with the lane, as at lane done: the kept worktree must
	// not name a lane that no longer exists to the hooks.
	if err := lanerec.RemoveState(h.jr, project, item); err != nil {
		return stopResult{}, fmt.Errorf("the lane is closed, but its record could not be removed: %w", err)
	}
	step("worktree and branch kept")
	// The slot is free on the board; only now is the claim lock dropped (ADR 0019). A failed
	// delete is a warning, and `lane done` run again retries it without touching the worktree.
	releaseDoneLock(ctx, h.a, lane.Repo{Dir: h.root}, h.jr, item, lockReleasePending(h.entries), step, stderr)
	return res, nil
}
