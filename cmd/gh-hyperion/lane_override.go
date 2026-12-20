package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// The gates `hyp lane override` may lift. The list is closed (docs/adr/0024-operator-intercepts.md,
// point 3): a Needs you that is not one of these is the owner's or a check's, and no
// operator command lifts it.
const (
	gateSameFailure = "same_failure" // the same failure kind and signature twice in a row (ADR 0023, point 6)
	gateReport      = "report"       // the lane's own `hyp lane report`
)

// sameFailureNote is the text the foreman puts in the reason of a same-failure Needs you
// (foreman.Decide); the reason is cut at 300 bytes, so a very long one may have lost it, and
// such a Needs you is not lifted.
const sameFailureNote = "same failure twice"

// overridePrefix starts the note an override leaves in the lane's brief.
const overridePrefix = "Operator override: "

// overrideResult is what an override did, as `--json` prints it.
type overrideResult struct {
	Item   string `json:"item"`
	Ref    string `json:"ref,omitempty"`
	Gate   string `json:"gate"`
	Reason string `json:"reason"`
	Head   string `json:"head"`
	From   string `json:"from"`
	To     string `json:"to"`
}

// overridableGate names the gate a Needs you journal entry is, or "" when it is not one the
// operator may lift. A same-failure stop is one for a kind a wake can fix (the only kinds the
// foreman counts twice), so a human gate, a ruling or a kind nobody listed is never lifted,
// whatever its reason says.
func overridableGate(ny journal.Entry) string {
	kind := strField(ny, "failure_kind")
	switch {
	case kind == reportKind:
		return gateReport
	case foreman.IsWakeable(kind) && strings.Contains(strField(ny, "reason"), sameFailureNote):
		return gateSameFailure
	}
	return ""
}

// laneOverrideCmd lifts one gate the owner's record lets an operator lift, and gives the lane
// its item back (docs/adr/0024-operator-intercepts.md).
func laneOverrideCmd(args []string, stdout, stderr io.Writer) int {
	var dir, reason string
	var asJSON bool
	fs := flag.NewFlagSet("lane override", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project, outside any lane's worktree")
	fs.StringVar(&reason, "reason", "", "why the gate is lifted (required)")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	reason = strings.Join(strings.Fields(reason), " ")
	if reason == "" {
		fmt.Fprintln(stderr, "lane override: --reason is required: say why the gate is lifted; it is kept in the journal")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := doLaneOverride(ctx, dir, rest[0], reason)
	if err != nil {
		fmt.Fprintln(stderr, "lane override:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "lane override", res)
	}
	fmt.Fprintf(stdout, "%s: %s gate lifted; the item is back in %s and the lane's next brief carries the reason\n", res.Item, res.Gate, res.To)
	return 0
}

// doLaneOverride checks everything first and changes nothing until it has: the item must be
// in Needs you for a gate on the closed list, with a lane on this host, and the reason must
// pass the project's scan. Then it moves the item back to the status it left, journals the
// override and leaves the reason as an operator note. A failure after the move is named.
func doLaneOverride(ctx context.Context, dir, ref, reason string) (overrideResult, error) {
	if max := sayMax - len(overridePrefix); len(reason) > max {
		return overrideResult{}, fmt.Errorf("the reason is %d bytes; the most is %d. Shorten it", len(reason), max)
	}
	h, err := openHoldTarget(ctx, dir, ref, "override")
	if err != nil {
		return overrideResult{}, err
	}
	if h.item.Status != board.NeedsYou {
		return overrideResult{}, fmt.Errorf("%s is in %s, not Needs you: there is no gate to lift", lane.Describe(h.item), h.item.Status)
	}
	ny, ok := pendingNeedsYou(h.entries)
	if !ok {
		return overrideResult{}, fmt.Errorf("%s is in Needs you, but this host's journal has no Needs you for its lane: nothing says which gate it is, so none is lifted", lane.Describe(h.item))
	}
	gate := overridableGate(ny)
	if gate == "" {
		return overrideResult{}, fmt.Errorf("%s is in Needs you for %q, which an override does not lift: it lifts only a same-failure stop (%s) and a lane's own report (%s), never the owner's approval, a human gate, CI or the verdict at the head (ADR 0024)",
			lane.Describe(h.item), strField(ny, "failure_kind"), gateSameFailure, gateReport)
	}
	head, err := laneHead(ctx, h)
	if err != nil {
		return overrideResult{}, err
	}
	note := overridePrefix + reason
	if err := scanText(ctx, h.root, h.a, scanComment, note); err != nil {
		return overrideResult{}, err
	}
	to := board.InProgress
	if prev := strField(ny, "previous_status"); prev == board.InProgress || prev == board.InReview {
		to = prev
	}
	res := overrideResult{Item: h.item.ID, Ref: h.item.Ref(), Gate: gate, Reason: reason, Head: head, From: board.NeedsYou, To: to}
	if _, err := h.t.Move(ctx, h.item.ID, to); err != nil {
		return overrideResult{}, err
	}
	h.jr.Now = clock
	project := h.a.Project.Name
	fields := map[string]any{"reason": reason, "gate": gate, "head": head, "from": res.From, "to": to}
	if _, err := h.jr.Append(project, h.item.ID, lanerec.KindOverride, fields); err != nil {
		return res, fmt.Errorf("the item moved to %s, but the override was not journaled: %w", to, err)
	}
	if _, err := h.jr.Append(project, h.item.ID, lane.KindSay, map[string]any{"msg": note}); err != nil {
		return res, fmt.Errorf("the item moved to %s and the override is journaled, but its note for the lane was not: %w", to, err)
	}
	return res, nil
}

// laneHead is the commit the lane's branch is at: the worktree's HEAD, or the branch in the
// main checkout when the worktree is gone. A lane with neither has nothing to name, and an
// override that cannot name the head is refused.
func laneHead(ctx context.Context, h *holdTarget) (string, error) {
	worktree, _ := h.claim.Fields["worktree"].(string)
	branch, _ := h.claim.Fields["branch"].(string)
	var errs []error
	if worktree != "" {
		head, err := lane.Git(ctx, worktree, "rev-parse", "HEAD")
		if err == nil && head != "" {
			return strings.TrimSpace(head), nil
		}
		errs = append(errs, err)
	}
	if branch != "" {
		head, err := lane.Git(ctx, h.root, "rev-parse", "refs/heads/"+branch)
		if err == nil && head != "" {
			return strings.TrimSpace(head), nil
		}
		errs = append(errs, err)
	}
	return "", fmt.Errorf("cannot read the head of %s's branch, so the override has no SHA to journal: %w", lane.Describe(h.item), errors.Join(errs...))
}
