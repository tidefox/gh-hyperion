package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const wakeUsage = `  gh-hyperion wake-decision [-C dir] [--record] [--reason text] [--json] <item> <kind>
      Whether the foreman may wake this lane again for this kind of failure: "wake" or
      "needs-you". At most 2 wakes per kind per item, counted in the journal since the lane's
      latest claim; kinds a wake cannot fix (permission_prompt, action_required, ci_no_start,
      ci_deadline, ci_cancelled, ci_infra, pr_closed, gate, ruling) and unknown kinds are needs-you
      at once. Only ci_failed, conflict, verify_failed and choked can be woken. It only
      reads, so asking twice gives one answer; --record also appends the "wake" entry when
      the answer is wake, and refuses (exit 1) when it is not. <item> is a board item ID
      (from board list). Exit 0 with the answer, 1 on --record refused, 2 on bad usage.`

const needsYouUsage = `  gh-hyperion needs-you [-C dir] --kind k --reason text [--screen file|-] [--json] <item>
      Moves the item to Needs you and posts one line on its issue, as the GitHub App
      (HYPERION_APP_ID, else the app-id file beside app.pem) or else with the board token, then journals "needs_you" (recording previous_status). With --kind ruling it scans the
      question with commands.scan and writes ruling = <reason> into the item's hyperion block
      (for drafts and issues alike) before moving the item. With
      --screen (a file, or - for standard input) it keeps the last 100 lines of the lane's
      pane beside the journal as <item>.screen.txt. An item already in Needs you whose line
      was posted is left alone, so the foreman may call it on every tick. If the line cannot
      be posted the item still moves, the journal says so, and the exit code is 1; run again
      to post it. The line first goes through commands.scan, if the project sets one; a
      line it stops is not posted, and is treated like one that could not be. In a lane
      the scan is the project root's; outside one it is the adapter at -C, or none, so
      there it is the caller's choice, not a boundary. Exit 0 on success, 1 on a refusal
      or error, 2 on bad usage.`

func wakeDecisionCmd(args []string, stdout, stderr io.Writer) int {
	var dir, reason string
	var record, asJSON bool
	fs := flag.NewFlagSet("wake-decision", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&reason, "reason", "", "what the wake is for, for the journal")
	fs.BoolVar(&record, "record", false, "append the wake entry when the answer is wake")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 2 {
		fmt.Fprintln(stderr, "usage:\n"+wakeUsage)
		return 2
	}
	if err := foreman.ValidKind(rest[1]); err != nil {
		fmt.Fprintln(stderr, "wake-decision:", err)
		return 2
	}
	a, _, err := loadProject(dir)
	if err != nil {
		fmt.Fprintln(stderr, "wake-decision:", err)
		return 1
	}
	jr, err := journal.New("")
	if err != nil {
		fmt.Fprintln(stderr, "wake-decision:", err)
		return 1
	}
	var d foreman.Decision
	if record {
		d, err = foreman.RecordWake(jr, a.Project.Name, rest[0], rest[1], oneLine(reason, 200))
	} else {
		var entries []journal.Entry
		if entries, err = jr.Read(a.Project.Name, rest[0]); err == nil {
			d, err = foreman.Decide(entries, rest[1])
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "wake-decision:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "wake-decision", d)
	}
	fmt.Fprintln(stdout, d.Action)
	return 0
}

// needsYouResult says what needs-you did.
type needsYouResult struct {
	Item      string `json:"item"`
	Ref       string `json:"ref,omitempty"`
	Moved     bool   `json:"moved"`     // the item changed status now
	Commented bool   `json:"commented"` // the line is on the issue (now or before)
	Screen    string `json:"screen,omitempty"`
	Line      string `json:"line"`
}

func needsYouCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var dir, kind, reason, screen string
	var asJSON bool
	fs := flag.NewFlagSet("needs-you", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&kind, "kind", "", "the failure kind")
	fs.StringVar(&reason, "reason", "", "why a human is needed, one line")
	fs.StringVar(&screen, "screen", "", "the lane's pane: a file, or - for standard input")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 || strings.TrimSpace(reason) == "" {
		fmt.Fprintln(stderr, "usage:\n"+needsYouUsage)
		return 2
	}
	if err := foreman.ValidKind(kind); err != nil {
		fmt.Fprintln(stderr, "needs-you:", err)
		return 2
	}
	var pane string
	if screen != "" {
		src := stdin
		if screen != "-" {
			f, err := os.Open(screen)
			if err != nil {
				fmt.Fprintln(stderr, "needs-you:", err)
				return 1
			}
			defer f.Close()
			src = f
		}
		b, err := io.ReadAll(io.LimitReader(src, maxScreen))
		if err != nil {
			fmt.Fprintln(stderr, "needs-you:", err)
			return 1
		}
		pane = string(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := doNeedsYou(ctx, dir, rest[0], kind, reason, pane, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "needs-you:", err)
		if res.Item != "" && asJSON {
			printJSON(stdout, stderr, "needs-you", res)
		}
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "needs-you", res)
	}
	switch {
	case !res.Moved && res.Commented:
		fmt.Fprintf(stdout, "%s is already in Needs you\n", res.Item)
	default:
		fmt.Fprintf(stdout, "%s moved to Needs you: %s\n", res.Item, res.Line)
	}
	return 0
}

// maxScreen bounds the pane text read: a screen and its scrollback is far less.
const maxScreen = 4 << 20

// screenLines is how much of the pane is kept as evidence.
const screenLines = 100

// handoff is a move of an item to a status a person watches, with one line on its issue and
// one journal entry.
type handoff struct {
	status string         // the board status to move to
	entry  string         // the journal kind written after
	line   string         // the one line posted on the issue
	fields map[string]any // the entry's fields
	pane   string         // the lane's screen to keep, if any
}

func doNeedsYou(ctx context.Context, dir, ref, kind, reason, pane string, stderr io.Writer) (needsYouResult, error) {
	if kind == foreman.KindRuling {
		return doNeedsYouRuling(ctx, dir, ref, reason, pane, stderr)
	}
	return doHandoff(ctx, dir, ref, func(it board.Item) handoff {
		return handoff{
			status: board.NeedsYou, entry: lanerec.KindNeedsYou, line: needsYouLine(kind, reason, it.Lane), pane: pane,
			fields: map[string]any{"failure_kind": kind, "reason": oneLine(reason, 300)},
		}
	}, stderr)
}

// doHandoff finds the item, moves it, posts the line and journals it. The three are each
// skipped when already done, so a tick that repeats it changes nothing, and a line that
// failed to post is posted by the next call without moving the item again.
func doHandoff(ctx context.Context, dir, ref string, plan func(board.Item) handoff, stderr io.Writer) (needsYouResult, error) {
	a, _, err := loadProject(dir)
	if err != nil {
		return needsYouResult{}, err
	}
	t, err := openTracker(ctx, a)
	if err != nil {
		return needsYouResult{}, err
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return needsYouResult{}, err
	}
	item, err := board.Find(items, ref)
	if err != nil {
		return needsYouResult{}, err
	}
	jr, err := journal.New("")
	if err != nil {
		return needsYouResult{}, err
	}
	entries, err := jr.Read(a.Project.Name, item.ID)
	if err != nil {
		return needsYouResult{}, err
	}
	h := plan(item)
	res := needsYouResult{Item: item.ID, Ref: item.Ref(), Line: h.line}

	// A line already posted for this stay in the status is not posted again.
	if item.Status == h.status {
		if last, ok := lastEntry(entries, h.entry); ok && last.Fields["commented"] == true && last.Time.After(claimTime(entries)) {
			res.Commented = true
			return res, nil
		}
	}
	if item.Status != h.status {
		if _, err := t.Move(ctx, item.ID, h.status); err != nil {
			return res, err
		}
		res.Moved = true
	}
	fields := h.fields
	if h.entry == lanerec.KindNeedsYou {
		if prev := previousStatusForNeedsYou(item.Status, entries); prev != "" {
			fields["previous_status"] = prev
		}
	}
	if h.pane != "" {
		p, err := jr.File(a.Project.Name, item.ID, ".screen.txt")
		if err == nil {
			err = os.WriteFile(p, []byte(lastLines(h.pane, screenLines)), 0o600)
		}
		if err != nil {
			fmt.Fprintln(stderr, "needs-you: the screen was not saved:", err)
		} else {
			res.Screen, fields["screen"] = p, filepath.Base(p)
		}
	}
	var postErr error
	switch {
	case item.Repo == "" || item.Number == 0:
		res.Commented = true // a draft has no issue to write on
		fields["no_issue"] = true
	default:
		owner, name, _ := strings.Cut(item.Repo, "/")
		var gh *gitHub
		// The project's filter sees the line before a token exists; a line it stops is
		// handled as one that could not be posted: the item has moved, and a later call
		// tries the line again.
		if postErr = scanTexts(ctx, dir, []string{scanComment}, []string{h.line}); postErr != nil {
			break
		}
		if gh, postErr = openGitHub(ctx, owner, name, commentPerms, stderr); postErr == nil {
			defer gh.Close()
			if postErr = gh.Comment(ctx, owner, name, item.Number, h.line); postErr == nil {
				res.Commented = true
			}
		}
	}
	fields["commented"] = res.Commented
	if _, err := jr.Append(a.Project.Name, item.ID, h.entry, fields); err != nil {
		return res, err
	}
	if postErr != nil {
		return res, fmt.Errorf("%s is in %s, but its line was not posted (run again to post it): %w", item.ID, h.status, postErr)
	}
	return res, nil
}

// needsYouLine is the one line left on the issue. It is made of the kind and a short reason
// that Hyperion wrote or took from a check; an @ is dropped so no one is pinged by text a
// check's author chose.
func needsYouLine(kind, reason, lane string) string {
	where := ""
	if lane != "" {
		where = fmt.Sprintf(" (lane %s)", lane)
	}
	r := strings.NewReplacer("@", "", "<", "", ">", "", "`", "'", "[", "(", "]", ")").Replace(oneLine(reason, 160))
	return fmt.Sprintf("hyperion: needs you%s: %s: %s", where, kind, r)
}

// oneLine joins s's lines and cuts it to n bytes at a rune boundary.
func oneLine(s string, n int) string { return clipText(strings.Join(strings.Fields(s), " "), n) }

func lastEntry(es []journal.Entry, kind string) (journal.Entry, bool) {
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Kind == kind {
			return es[i], true
		}
	}
	return journal.Entry{}, false
}

// claimTime is when the lane was last claimed: what happened before it is another run.
func claimTime(es []journal.Entry) time.Time {
	if i := foreman.LastClaim(es); i >= 0 {
		return es[i].Time
	}
	return time.Time{}
}

// lastLines keeps the last n lines of s, without trailing blank lines.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n \t"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n") + "\n"
}
