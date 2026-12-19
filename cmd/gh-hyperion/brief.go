package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

func briefCmd(args []string, stdout, stderr io.Writer) int {
	if wantsMe(args) {
		return briefMeCmd(args, stdout, stderr)
	}
	var dir string
	var toStdout bool
	fs := flag.NewFlagSet("brief", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project, or in the lane")
	fs.BoolVar(&toStdout, "stdout", false, "print the brief instead of writing it")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) > 1 {
		fmt.Fprintln(stderr, "usage:\n"+claimUsage)
		return 2
	}
	ref := ""
	if len(rest) == 1 {
		ref = rest[0]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	text, path, err := doBrief(ctx, dir, ref)
	if err != nil {
		fmt.Fprintln(stderr, "brief:", err)
		return 1
	}
	if toStdout {
		io.WriteString(stdout, text)
		return 0
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		fmt.Fprintln(stderr, "brief:", err)
		return 1
	}
	fmt.Fprintln(stdout, path)
	return 0
}

// doBrief builds an item's brief from the board and the journal, and says where it goes.
func doBrief(ctx context.Context, dir, ref string) (text, path string, err error) {
	a, _, err := loadProject(dir)
	if err != nil {
		return "", "", err
	}
	jr, err := journal.New("")
	if err != nil {
		return "", "", err
	}
	if ref == "" {
		rec, err := lane.FindState(jr, dir)
		if err != nil {
			return "", "", fmt.Errorf("%w; name an item", err)
		}
		ref = rec.Item
	}
	t, err := openTracker(ctx, a)
	if err != nil {
		return "", "", err
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return "", "", err
	}
	item, err := board.Find(items, ref)
	if err != nil {
		return "", "", err
	}
	entries, err := jr.Read(a.Project.Name, item.ID)
	if err != nil {
		return "", "", err
	}
	_, ok := openClaim(entries)
	if !ok {
		return "", "", fmt.Errorf("%s has no open claim on this host; claim it first", lane.Describe(item))
	}
	// The record comes from the state directory: the brief's path is written to, and the
	// agent can edit the worktree's copy of the record.
	info, err := lane.ReadState(jr, a.Project.Name, item.ID)
	if err != nil {
		return "", "", err
	}
	spec, _, err := lane.ParseSpec(item.Body)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", lane.Describe(item), err)
	}
	info.Ref, info.URL = item.Ref(), item.URL
	verifyCmd, err := adapter.ExpandRoot(a.Commands.Verify, info.Root)
	if err != nil {
		return "", "", fmt.Errorf("commands.verify: %w", err)
	}
	text = lane.Brief(lane.BriefInput{Item: item, Spec: spec, Lane: info, Verify: verifyCmd, Journal: entries, Limits: briefLimits(a)})
	return text, info.Brief, nil
}

// openClaim returns the latest claim entry that no close or abort has followed.
func openClaim(entries []journal.Entry) (journal.Entry, bool) {
	for i := len(entries) - 1; i >= 0; i-- {
		switch entries[i].Kind {
		case lane.KindClaim:
			return entries[i], true
		case lane.KindClose, lane.KindClaimAborted:
			return journal.Entry{}, false
		}
	}
	return journal.Entry{}, false
}
