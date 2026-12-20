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
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// sayMax bounds the note an operator leaves for a lane: one line, in bytes. A longer note
// is refused, not cut, because the operator wrote it to be read whole.
const sayMax = 500

// sayResult is what a say did, as `--json` prints it.
type sayResult struct {
	Item    string `json:"item"`
	Ref     string `json:"ref,omitempty"`
	Message string `json:"message"`
	Pending int    `json:"pending"` // notes waiting for the lane's next brief, this one included
}

// laneSayCmd leaves the lane of an item a note: it is journaled, and the lane's next brief
// carries it once under "Operator note" (docs/adr/0024-operator-intercepts.md).
func laneSayCmd(args []string, stdout, stderr io.Writer) int {
	var dir string
	var asJSON bool
	fs := flag.NewFlagSet("lane say", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project, outside any lane's worktree")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 2 {
		fmt.Fprintln(stderr, "usage:\n"+laneUsage)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := doLaneSay(ctx, dir, rest[0], rest[1])
	if err != nil {
		fmt.Fprintln(stderr, "lane say:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "lane say", res)
	}
	fmt.Fprintf(stdout, "%s: noted for its next brief\n", res.Item)
	return 0
}

// doLaneSay checks the note and the lane, then journals one say entry. It writes nothing
// else: the brief is written by `hyp brief`, as the foreman does before a wake.
func doLaneSay(ctx context.Context, dir, ref, msg string) (sayResult, error) {
	note := strings.Join(strings.Fields(msg), " ")
	if note == "" {
		return sayResult{}, errors.New("the note is empty; say what the lane should know")
	}
	if len(note) > sayMax {
		return sayResult{}, fmt.Errorf("the note is %d bytes; the most is %d. Shorten it, or put the detail in the issue", len(note), sayMax)
	}
	jr, err := journal.New("")
	if err != nil {
		return sayResult{}, err
	}
	if _, err := lanerec.FindState(jr, dir); err == nil {
		return sayResult{}, errors.New("this is a lane's worktree; a lane does not steer itself or another lane. Run it from the project's main checkout")
	} else if !errors.Is(err, lanerec.ErrNoLane) {
		return sayResult{}, err
	}
	a, root, err := governingAdapter(dir)
	if err != nil {
		return sayResult{}, err
	}
	if a == nil {
		return sayResult{}, fmt.Errorf("no .hyperion.toml at or above %s", dir)
	}
	t, err := openTracker(ctx, a)
	if err != nil {
		return sayResult{}, err
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return sayResult{}, err
	}
	item, err := board.Find(items, ref)
	if err != nil {
		return sayResult{}, err
	}
	entries, err := jr.Read(a.Project.Name, item.ID)
	if err != nil {
		return sayResult{}, err
	}
	if _, ok := openClaim(entries); !ok {
		return sayResult{}, fmt.Errorf("%s has no running lane on this host, so there is no brief to leave a note in", lane.Describe(item))
	}
	if err := scanText(ctx, root, a, scanComment, note); err != nil {
		return sayResult{}, err
	}
	jr.Now = clock
	if _, err := jr.Append(a.Project.Name, item.ID, lane.KindSay, map[string]any{"msg": note}); err != nil {
		return sayResult{}, err
	}
	return sayResult{Item: item.ID, Ref: item.Ref(), Message: note, Pending: len(lane.PendingSays(entries)) + 1}, nil
}

// markSaysShown journals that a brief just written carried every note up to the count it
// saw, so a later brief leaves them out. It does nothing when the brief held no note.
func markSaysShown(jr *journal.Journal, project, item string, entries []journal.Entry) error {
	if len(lane.PendingSays(entries)) == 0 {
		return nil
	}
	jr.Now = clock
	_, err := jr.Append(project, item, lane.KindSayShown, map[string]any{"count": lane.SaysCount(entries)})
	return err
}
