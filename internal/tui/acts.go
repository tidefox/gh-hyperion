package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

// The operator's acts. Each is one `hyp` command, run as a subprocess (ADR 0027, rule 3): the
// command's own checks, journal entry and refusal are the whole of the act. The UI checks
// nothing on their behalf and has no second way to do any of them.

// actTimeout is longer than the longest deadline an act's command sets itself (5 minutes).
const actTimeout = 6 * time.Minute

// Exec runs hyp with args and returns what it printed; err is non-nil when the command
// refused or failed.
type Exec func(args []string) (output string, err error)

// act is one entry of the palette.
type act struct {
	name   string
	item   bool   // acts on the selected item
	ask    string // what to ask the operator for; empty asks nothing
	needed bool   // an empty answer is not accepted
	// args is the command for the project directory, the item's ID and the answer.
	args func(dir, item, text string) []string
	// change, in place of args, makes the act a `hyp board apply` of that change set: its diff
	// is read first (which writes nothing) and shown, and a yes applies it.
	change func(item, text string) any
	// view, in place of args, makes the act open a view of the UI: nothing is run.
	view func(*Model) tea.Cmd
}

// laneArgs is a `hyp lane` command on an item alone.
func laneArgs(verb string) func(dir, item, text string) []string {
	return func(dir, item, _ string) []string { return []string{"lane", verb, "-C", dir, item} }
}

var acts = []act{
	{name: "halt", ask: "reason (may be empty)", args: func(dir, _, text string) []string {
		a := []string{"foreman", "halt", "-C", dir}
		if text != "" {
			a = append(a, "--reason", text)
		}
		return a
	}},
	{name: "resume", args: func(dir, _, _ string) []string { return []string{"foreman", "resume", "-C", dir} }},
	// "foreman stop" comes after the lane's stop below, which its filter would else take.
	{name: foremanStartAct, args: func(dir, _, _ string) []string { return []string{"foreman", "start", "-C", dir} }},
	{name: "hold", item: true, args: laneArgs("hold")},
	{name: "release", item: true, args: laneArgs("release")},
	{name: "stop", item: true, args: laneArgs("stop")},
	{name: "say", item: true, ask: "note for the lane", needed: true, args: func(dir, item, text string) []string {
		// "--" so that a note starting with a dash is not read as a flag.
		return []string{"lane", "say", "-C", dir, "--", item, text}
	}},
	{name: "override", item: true, ask: "why the gate is lifted", needed: true, args: func(dir, item, text string) []string {
		return []string{"lane", "override", "-C", dir, "--reason", text, item}
	}},
	// The answer is the `said` of the promotion: the operator's own words.
	{name: "promote", item: true, ask: "why it is ready, in your words", needed: true, change: func(item, text string) any {
		return map[string]any{"changes": []map[string]string{{"op": "promote", "item": item, "said": text}}}
	}},
	// The answer is a priority, a size or both, as on the card.
	{name: "edit", item: true, ask: "its priority, its size or both, as P1 M", needed: true, change: func(item, text string) any {
		c := map[string]string{"op": "edit", "item": item}
		for _, w := range strings.Fields(strings.ToUpper(text)) {
			if strings.HasPrefix(w, "P") {
				c["priority"] = w
			} else {
				c["size"] = w
			}
		}
		return map[string]any{"changes": []map[string]string{c}}
	}},
	{name: foremanStopAct, args: func(dir, _, _ string) []string { return []string{"foreman", "stop", "-C", dir} }},
	// pace is the host's, not the project's: it takes no -C and no item. Its answer is the
	// command's own arguments.
	{name: "pace", ask: "POOL MODE [--to PCT] [--window W] [--for D], or POOL --clear", needed: true, args: func(_, _, text string) []string {
		return append([]string{"pace"}, strings.Fields(text)...)
	}},
	{name: "settings", view: (*Model).showSettings},
}

// execHyp runs this same binary, so the acts are those of the hyp the operator started.
func execHyp(args []string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("cannot find the hyp binary: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), actTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, self, args...).CombinedOutput()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("no answer after %s", actTimeout)
	}
	return string(out), err
}

// commandLine is the command as the operator would type it in a shell.
func commandLine(args []string) string {
	words := []string{"hyp"}
	for _, a := range args {
		plain := a != "" && strings.IndexFunc(a, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=%+@,", r))
		}) < 0
		if !plain {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		words = append(words, a)
	}
	return strings.Join(words, " ")
}
