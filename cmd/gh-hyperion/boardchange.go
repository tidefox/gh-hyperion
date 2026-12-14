package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/changes"
)

// isChangeCmd says a board subcommand shapes the board through a change set.
func isChangeCmd(name string) bool {
	switch name {
	case "edit", "split", "block", "unblock", "apply":
		return true
	}
	return false
}

// boardChange runs edit, split, block, unblock and apply: each is a change set, so each is
// checked, shown and written the same way. A person typed the by-hand commands, so they write
// unless --dry-run says not to; apply writes only with --yes.
func boardChange(ctx context.Context, name string, o *boardOpts, arg string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		var bad *changes.Problems
		if errors.As(err, &bad) {
			fmt.Fprintf(stderr, "board %s: the change set is refused (%d checks); nothing was written:\n", name, len(bad.List))
			for _, p := range bad.List {
				fmt.Fprintln(stderr, "  "+p)
			}
			return 1
		}
		fmt.Fprintln(stderr, "board "+name+":", err)
		return 1
	}
	set, err := o.changeSet(name, arg)
	if err != nil {
		return fail(err)
	}
	write := o.yes
	if name != "apply" {
		write = !o.dry
	}
	a, _, err := loadProject(o.dir)
	if err != nil {
		return fail(err)
	}
	t, err := openTracker(ctx, a)
	if err != nil {
		return fail(err)
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return fail(err)
	}
	plan, err := changes.Build(changes.Env{Items: items, Gates: a.Gates.Human, HasPriority: t.HasPriority(),
		Priorities: t.Priorities(), Sizes: t.Sizes()}, set)
	if err != nil {
		return fail(err)
	}
	// The project's filter reads every title and body that would be written, before any is.
	titles, bodies := plan.Texts()
	var kinds, texts []string
	for _, s := range titles {
		kinds, texts = append(kinds, scanIssueTitle), append(texts, s)
	}
	for _, s := range bodies {
		kinds, texts = append(kinds, scanIssueBody), append(texts, s)
	}
	if err := scanTexts(ctx, o.dir, kinds, texts); err != nil {
		return fail(err)
	}
	acts := plan.Apply(ctx, t, !write)
	failed := false
	for _, a := range acts {
		failed = failed || a.Error != ""
	}
	if o.json {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]any{"diff": plan.Diff(), "warnings": nonNil(plan.Warnings), "applied": write && !failed, "acts": acts}); err != nil {
			fmt.Fprintln(stderr, "board "+name+":", err)
			return 1
		}
	} else {
		for _, l := range plan.Diff() {
			fmt.Fprintln(stdout, l)
		}
		switch {
		case !write && name == "apply":
			fmt.Fprintln(stdout, "nothing written; run it again with --yes to apply")
		case !write:
			fmt.Fprintln(stdout, "nothing written (--dry-run)")
		case !failed:
			fmt.Fprintf(stdout, "applied: %d writes\n", len(acts))
		}
	}
	for _, a := range acts {
		if a.Error != "" {
			fmt.Fprintf(stderr, "board %s: %s of %s failed: %s; the writes after it were not tried (%d done)\n", name, a.Op, a.Item, a.Error, doneCount(acts))
		}
	}
	if failed {
		return 1
	}
	return 0
}

func doneCount(acts []changes.Act) int {
	n := 0
	for _, a := range acts {
		if a.Done {
			n++
		}
	}
	return n
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// changeSet is the set of changes a subcommand asks for.
func (o *boardOpts) changeSet(name, arg string) (changes.Set, error) {
	one := func(c changes.Change) (changes.Set, error) { return changes.Set{Changes: []changes.Change{c}}, nil }
	switch name {
	case "apply":
		var r io.Reader = os.Stdin
		if arg != "-" {
			f, err := os.Open(arg)
			if err != nil {
				return changes.Set{}, err
			}
			defer f.Close()
			r = f
		}
		raw, err := io.ReadAll(io.LimitReader(r, 4<<20))
		if err != nil {
			return changes.Set{}, err
		}
		return changes.Decode(raw)
	case "edit":
		c := changes.Change{Op: changes.OpEdit, Item: arg}
		if o.given["title"] {
			c.Title = &o.title
		}
		if o.given["priority"] {
			c.Priority = &o.priority
		}
		if o.given["size"] {
			c.Size = &o.size
		}
		if o.given["body-file"] {
			if err := o.readBody(); err != nil {
				return changes.Set{}, err
			}
			c.Body = &o.body
		}
		return one(c)
	case "split":
		parts, err := readParts(o.into)
		if err != nil {
			return changes.Set{}, err
		}
		return one(changes.Change{Op: changes.OpSplit, Item: arg, Parts: parts, Close: o.closeOrig})
	case "block":
		return one(changes.Change{Op: changes.OpBlock, Item: arg, By: o.by})
	default:
		return one(changes.Change{Op: changes.OpUnblock, Item: arg, By: o.by})
	}
}

// readParts reads the new drafts of a split: a JSON list of {title, body, priority, size}, or
// one title to a line (a blank line or one starting with # is skipped).
func readParts(path string) ([]changes.Part, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var parts []changes.Part
	if text := strings.TrimSpace(string(raw)); strings.HasPrefix(text, "[") {
		if err := json.Unmarshal([]byte(text), &parts); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		return parts, nil
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			parts = append(parts, changes.Part{Title: line})
		}
	}
	return parts, nil
}

// checkFields refuses, before a draft is added, a Priority or Size the board does not offer,
// and says when its title looks like an open item's. It adds nothing.
func (o *boardOpts) checkFields(ctx context.Context, stderr io.Writer) error {
	if o.priority == "" && o.size == "" {
		return nil
	}
	a, _, err := loadProject(o.dir)
	if err != nil {
		return err
	}
	t, err := openTracker(ctx, a)
	if err != nil {
		return err
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return err
	}
	c := changes.Change{Op: changes.OpAdd, Title: &o.title}
	if o.priority != "" {
		c.Priority = &o.priority
	}
	if o.size != "" {
		c.Size = &o.size
	}
	plan, err := changes.Build(changes.Env{Items: items, Gates: a.Gates.Human, HasPriority: t.HasPriority(),
		Priorities: t.Priorities(), Sizes: t.Sizes()}, changes.Set{Changes: []changes.Change{c}})
	if err != nil {
		return err
	}
	for _, w := range plan.Warnings {
		fmt.Fprintln(stderr, "warning:", w)
	}
	return nil
}

// boardAddFields writes the Priority and Size of a draft just added.
func boardAddFields(ctx context.Context, t board.Tracker, o *boardOpts, it board.Item) (board.Item, error) {
	if o.priority != "" {
		next, err := t.SetPriority(ctx, it.ID, o.priority)
		if err != nil {
			return it, fmt.Errorf("draft %s was added but its priority was not set: %w", it.ID, err)
		}
		it = next
	}
	if o.size != "" {
		next, err := t.SetSize(ctx, it.ID, o.size)
		if err != nil {
			return it, fmt.Errorf("draft %s was added but its size was not set: %w", it.ID, err)
		}
		it = next
	}
	return it, nil
}
