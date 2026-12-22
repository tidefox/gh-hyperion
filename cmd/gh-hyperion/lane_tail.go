package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/tui"
)

// laneTailCmd prints what a lane is doing, in plain text: what `hyp ui` draws for it. It reads
// the state directory only, so it makes no GitHub call and changes nothing.
func laneTailCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	var follow bool
	fs := flag.NewFlagSet("lane tail", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.BoolVar(&follow, "follow", false, "keep printing as the lane goes on, until interrupted")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := doLaneTail(ctx, dir, rest[0], follow, tui.DefaultInterval, stdout); err != nil {
		fmt.Fprintln(stderr, "lane tail:", err)
		return 1
	}
	return 0
}

// doLaneTail prints the lane's output, and with follow what it gains every interval until ctx
// is done. Following, a tool call is printed once its result is known, since a printed line
// cannot be changed.
func doLaneTail(ctx context.Context, dir, ref string, follow bool, interval time.Duration, out io.Writer) error {
	a, _, err := loadProject(dir)
	if err != nil {
		return err
	}
	jr, err := journal.New("")
	if err != nil {
		return err
	}
	item, err := tailItemID(jr, a.Project.Name, ref)
	if err != nil {
		return err
	}
	log, err := tui.NewLaneLog(jr.Root, a.Project.Name, item)
	if err != nil {
		return err
	}
	var printed int
	var beat time.Time
	for first := true; ; first = false {
		o, err := log.Poll()
		if err != nil {
			return err
		}
		if first && !o.Headless {
			fmt.Fprintln(out, tui.NoStream)
		}
		if first && o.Headless && len(o.Blocks) == 0 {
			fmt.Fprintln(out, "no output yet")
		}
		end := len(o.Blocks)
		if follow {
			end = o.Settled
		}
		if printed > len(o.Blocks) { // the stream was replaced
			printed = 0
		}
		for ; printed < end; printed++ {
			for _, l := range o.Blocks[printed].Plain() {
				fmt.Fprintln(out, l)
			}
		}
		if !o.Headless && (first || o.Beat != nil && !o.Beat.Time.Equal(beat)) {
			fmt.Fprintln(out, tui.BeatLine(o.Beat, time.Now()))
			if o.Beat != nil {
				beat = o.Beat.Time
			}
		}
		if !follow {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}

// tailItemID finds the item a reference names among those this host has a journal for: its
// board ID, or the issue as owner/name#N, #N or N, taken from the lane's record or, for a
// closed lane, from the foreman's snapshot.
func tailItemID(jr *journal.Journal, project, ref string) (string, error) {
	items, err := jr.Items(project)
	if err != nil {
		return "", err
	}
	if slices.Contains(items, ref) {
		return ref, nil
	}
	num := "#" + strings.TrimPrefix(ref, "#")
	names := func(r string) bool { return r != "" && (r == ref || strings.HasSuffix(r, num)) }
	var found []string
	add := func(id, r string) {
		if names(r) && slices.Contains(items, id) && !slices.Contains(found, id) {
			found = append(found, id)
		}
	}
	for _, id := range items {
		rec, err := lanerec.ReadState(jr, project, id)
		if err != nil {
			if errors.Is(err, lanerec.ErrNoState) {
				continue
			}
			return "", err
		}
		add(id, rec.Ref)
	}
	snap, err := foreman.ReadSnapshot(jr, project)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	for _, it := range snap.Items {
		add(it.ID, it.Ref)
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no lane of %s on this host (give the board item's ID or its issue number)", ref)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("%s names more than one item (%s); give one of these IDs", ref, strings.Join(found, ", "))
}
