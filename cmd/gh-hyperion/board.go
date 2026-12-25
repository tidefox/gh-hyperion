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
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

const boardUsage = `  gh-hyperion board list [-C dir] [--status s] [--json]
  gh-hyperion board add [-C dir] --title t [--body-file f] [--priority p] [--size s] [--json]
  gh-hyperion board move [-C dir] [--json] <item> <status>
  gh-hyperion board convert [-C dir] --repo owner/name [--json] <item>
  gh-hyperion board edit [-C dir] [--title t] [--body-file f] [--priority p] [--size s] [--dry-run] [--json] <item>
  gh-hyperion board split [-C dir] --into file [--close] [--dry-run] [--json] <item>
  gh-hyperion board block [-C dir] --by <item> [--dry-run] [--json] <item>
  gh-hyperion board unblock [-C dir] --by <item> [--dry-run] [--json] <item>
  gh-hyperion board apply [-C dir] [--yes] [--json] <changes.json|->
  gh-hyperion board apply [-C dir] [--yes] [--json] --resume <resume-file>
  gh-hyperion board archive [-C dir] [--keep N] [--dry-run] [--json]
  gh-hyperion board setup [-C dir] [--dry-run] [--keep-unused]
  gh-hyperion board migrate [-C dir] --to owner/N [--dry-run] [--remove] [--json]
      The project's board (adapter project.board, a GitHub Project of a user or an
      organization). Statuses: Inbox, Ready, In progress, In review, Needs you, Done;
      the project's Status field must offer all six. list prints one item per line,
      tab-separated, in board order: id, status, kind (draft, issue, pull_request),
      issue reference, priority, size, lane, title; "-" stands for an empty field. A board
      with no Lane field lists, but list warns on standard error that lanes cannot run.
      add puts a draft in Inbox; move sets the status; convert turns a draft into an
      issue in the repository, as a lane claims it. add, move and convert print the
      item as list would. An <item> is an id from list (or a unique prefix of at least
      8 characters), or an issue as owner/name#12 or #12. --json prints items as JSON.
      The token is $HYPERION_BOARD_TOKEN, else the output of "gh auth token"; it needs
      the project scope. setup makes a new project fit: it gives the Status field the six
      options (an option that differs only in case is renamed; any other is removed unless an
      item holds it, and then it is kept and named) and creates the Lane, Priority, Size
      and Tier fields when missing. It says what it changed and changes nothing on a second run.
      --dry-run prints the lines a real run would print and writes nothing; --keep-unused
      keeps, and names, the Status options no item holds.
      add and convert (and claim, which converts a draft) send a draft's title and body
      through the adapter's commands.scan first; a text it stops is not sent.
      edit, split, block, unblock and apply shape the board (docs/plan.md, "The LLM as
      planner"). edit changes an Inbox or Ready item's title, body, Priority or Size; split
      makes new drafts, in Inbox, from a file (a JSON list of {title, body, priority, size}, or
      one title to a line) and keeps the original as the parent, which waits for them and names
      them, each part naming it back; --close moves it to Done instead. block makes <item>
      wait on --by (an entry of depends_on in its hyperion block, which a claim honours), and
      unblock stops it. Each runs at once, as a person typed it, after the checks below, and
      --dry-run only shows what it would do. apply reads a change set (schema/board-changes.json:
      add, edit, split, block, unblock and promote acts, new items named by a key so a later act
      can refer to them), prints the diff, and writes only with --yes. A write that fails on a
      timeout, a dropped connection or a 5xx is tried again, after a wait that doubles, before the
      apply stops. When it stops anyway it says which writes landed and writes a resume file
      (beside the change set, or in the temporary directory for "-"); apply --resume FILE reads
      the board again and writes only what is not yet in effect: a block that exists, a status
      that is already Ready, a new item the board already made. A change set is refused
      whole, with every reason, for: an item that is not an Inbox or Ready draft or issue, or is
      in a lane; a cycle of blocks; a blocker that is Done or not on the board; a promotion to
      Ready without the operator's words (said) or of a human-gated item; a Priority or Size the
      board does not offer. A title like an open item's is a warning on the diff. The scan
      (commands.scan) reads every title and body that would be written before anything is.
      archive takes Done items beyond the newest --keep (default 30) off the board's
      listing, oldest first, and prints them; --dry-run prints them and writes nothing. It
      keeps an item an open item depends on, a part of an open split parent and an item in a
      lane. Nothing is deleted and no issue is touched.
      migrate copies every item and its used fields from the project's board to --to owner/N,
      recreates drafts as new drafts, keeps archived items archived, verifies item by item
      (re-reading after a short wait on a mismatch), and removes source cards only with
      --remove after verify passes (never deleting a project, issue or pull request). Views
      and built-in workflows cannot be copied by the API. --dry-run plans without writing.
      Exit 0 on success, 1 on a refusal or API error, 2 on bad usage.`

// boardAPI is the GraphQL endpoint and ghToken what runs "gh auth token"; tests point them at
// fakes. The endpoint does not come from the environment: it receives the board token.
var (
	boardAPI          = board.DefaultAPI
	ghToken           = board.GhAuthToken
	migrateVerifyWait time.Duration
)

// boardTokenPath is the board token file in the config directory, or "" when there is no
// config directory to look in (no home): the file is then skipped, as a missing one is.
func boardTokenPath() string {
	p, err := home.ConfigFile(board.TokenFile)
	if err != nil {
		return ""
	}
	return p
}

func boardCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage:\n"+boardUsage)
		return 2
	}
	var (
		name string
		pos  int // positional arguments
		run  func(ctx context.Context, t board.Tracker, o *boardOpts, args []string) (any, error)
	)
	o := &boardOpts{}
	fs := flag.NewFlagSet("board "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.dir, "C", ".", "a directory in the project")
	fs.BoolVar(&o.json, "json", false, "print JSON")
	switch args[0] {
	case "list":
		name, pos, run = "list", 0, boardList
		fs.StringVar(&o.status, "status", "", "only items with this status")
	case "add":
		name, pos, run = "add", 0, boardAdd
		fs.StringVar(&o.title, "title", "", "the draft's title")
		fs.StringVar(&o.bodyFile, "body-file", "", "file holding the draft's body")
		fs.StringVar(&o.priority, "priority", "", "the draft's Priority")
		fs.StringVar(&o.size, "size", "", "the draft's Size")
	case "move":
		name, pos, run = "move", 2, boardMove
	case "convert":
		name, pos, run = "convert", 1, boardConvert
		fs.StringVar(&o.repo, "repo", "", "the repository the issue is created in, owner/name")
	case "setup":
		name = "setup"
		fs.BoolVar(&o.dry, "dry-run", false, "show what would change and write nothing")
		fs.BoolVar(&o.keepUnused, "keep-unused", false, "keep the Status options no item holds")
	case "archive":
		name, pos, run = "archive", 0, boardArchive
		fs.IntVar(&o.keep, "keep", archiveKeep, "how many of the newest Done items to keep")
		fs.BoolVar(&o.dry, "dry-run", false, "list what would be archived and write nothing")
	case "migrate":
		name = "migrate"
		fs.StringVar(&o.to, "to", "", "target board, owner/N")
		fs.BoolVar(&o.dry, "dry-run", false, "show what would be copied and write nothing")
		fs.BoolVar(&o.remove, "remove", false, "remove source cards after verify passes")
	case "edit", "split", "block", "unblock", "apply":
		name, pos = args[0], 1
		fs.BoolVar(&o.yes, "yes", false, "apply the change set")
		fs.BoolVar(&o.dry, "dry-run", false, "show the diff and write nothing")
		fs.StringVar(&o.title, "title", "", "the item's new title")
		fs.StringVar(&o.bodyFile, "body-file", "", "file holding the item's new body")
		fs.StringVar(&o.priority, "priority", "", "the item's Priority")
		fs.StringVar(&o.size, "size", "", "the item's Size")
		fs.StringVar(&o.into, "into", "", "file listing the new drafts of a split")
		fs.StringVar(&o.by, "by", "", "the item it waits on")
		fs.BoolVar(&o.closeOrig, "close", false, "move the original of a split to Done")
		if name == "apply" {
			fs.StringVar(&o.resume, "resume", "", "resume file of an apply that stopped: write only what is not yet done")
		}
	default:
		fmt.Fprintln(stderr, "usage:\n"+boardUsage)
		return 2
	}
	rest, err := parseInterspersed(fs, args[1:])
	if name == "apply" && o.resume != "" {
		pos = 0 // the change set is in the resume file
	}
	if err != nil || len(rest) != pos {
		fmt.Fprintln(stderr, "usage:\n"+boardUsage)
		return 2
	}
	if code := o.check(name, stderr); code != 0 {
		return code
	}
	timeout := 2 * time.Minute
	if name == "migrate" || name == "apply" || name == "archive" {
		// Each write reads the board again, and a retry waits: a long change set needs the time.
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if isChangeCmd(name) {
		o.given = map[string]bool{}
		fs.Visit(func(f *flag.Flag) { o.given[f.Name] = true })
		arg := ""
		if len(rest) > 0 {
			arg = rest[0]
		}
		return boardChange(ctx, name, o, arg, stdout, stderr)
	}
	if name == "setup" {
		return boardSetup(ctx, o, stdout, stderr)
	}
	if name == "migrate" {
		return boardMigrate(ctx, o, stdout, stderr)
	}
	if name == "add" {
		if err := o.checkFields(ctx, stderr); err != nil {
			fmt.Fprintln(stderr, "board add:", err)
			return 1
		}
		// A draft's title and body are text someone wrote, on its way to GitHub: the project's
		// filter sees them before the board is opened.
		if err := o.readBody(); err != nil {
			fmt.Fprintln(stderr, "board add:", err)
			return 1
		}
		if err := scanTexts(ctx, o.dir, []string{scanIssueTitle, scanIssueBody}, []string{o.title, o.body}); err != nil {
			fmt.Fprintln(stderr, "board add:", err)
			return 1
		}
	}
	t, err := openBoard(ctx, o.dir)
	if err != nil {
		fmt.Fprintln(stderr, "board "+name+":", err)
		return 1
	}
	if name == "list" {
		warnNoLane(stderr, "board list", t)
	}
	res, err := run(ctx, t, o, rest)
	if err != nil {
		fmt.Fprintln(stderr, "board "+name+":", err)
		return 1
	}
	if err := printItems(stdout, res, o.json); err != nil {
		fmt.Fprintln(stderr, "board "+name+":", err)
		return 1
	}
	return 0
}

type boardOpts struct {
	dir, status, title, bodyFile, repo string
	priority, size, into, by, to       string
	resume                             string // a resume file, for apply
	body                               string // the text of bodyFile, read by readBody
	json, yes, dry, closeOrig, remove  bool
	keepUnused                         bool
	given                              map[string]bool // the flags the command line named
	keep                               int             // Done items archive keeps
}

// readBody reads the draft's body from --body-file, if there is one.
func (o *boardOpts) readBody() error {
	if o.bodyFile == "" {
		return nil
	}
	b, err := os.ReadFile(o.bodyFile)
	if err != nil {
		return err
	}
	if len(b) > board.MaxBody {
		return fmt.Errorf("%s is %d bytes; a body is at most %d", o.bodyFile, len(b), board.MaxBody)
	}
	o.body = string(b)
	return nil
}

// check reports a missing or bad flag before anything is sent.
func (o *boardOpts) check(cmd string, stderr io.Writer) int {
	var err error
	switch cmd {
	case "list":
		if o.status != "" {
			_, err = board.ParseStatus(o.status)
		}
	case "add":
		if strings.TrimSpace(o.title) == "" {
			err = errors.New("--title is required")
		}
	case "convert":
		if o.repo == "" {
			err = errors.New("--repo is required")
		}
	case "apply":
		if o.yes && o.dry {
			err = errors.New("--yes and --dry-run contradict each other")
		}
	case "split":
		if o.into == "" {
			err = errors.New("--into is required")
		}
	case "block", "unblock":
		if o.by == "" {
			err = errors.New("--by is required")
		}
	case "archive":
		if o.keep < 0 {
			err = errors.New("--keep cannot be negative")
		}
	case "migrate":
		if o.to == "" {
			err = errors.New("--to is required")
		} else {
			_, err = board.ParseSpec(o.to)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "board "+cmd+":", err)
		return 2
	}
	return 0
}

func boardList(ctx context.Context, t board.Tracker, o *boardOpts, _ []string) (any, error) {
	items, err := t.List(ctx, o.status)
	if items == nil {
		items = []board.Item{}
	}
	return items, err
}

func boardAdd(ctx context.Context, t board.Tracker, o *boardOpts, _ []string) (any, error) {
	it, err := t.Add(ctx, o.title, o.body)
	if err != nil {
		return it, err
	}
	return boardAddFields(ctx, t, o, it)
}

func boardMove(ctx context.Context, t board.Tracker, _ *boardOpts, args []string) (any, error) {
	return t.Move(ctx, args[0], args[1])
}

func boardConvert(ctx context.Context, t board.Tracker, o *boardOpts, args []string) (any, error) {
	// A draft becomes an issue: its title and body, which a person may have written on the
	// board, go to a repository, so the project's filter sees them first.
	items, err := t.List(ctx, "")
	if err != nil {
		return nil, err
	}
	if item, err := board.Find(items, args[0]); err == nil && item.Kind == board.KindDraft {
		if err := scanTexts(ctx, o.dir, []string{scanIssueTitle, scanIssueBody}, []string{item.Title, item.Body}); err != nil {
			return nil, err
		}
	}
	return t.Convert(ctx, args[0], o.repo)
}

// archiveKeep is how many of the newest Done items stay on the board by default.
const archiveKeep = 30

func boardArchive(ctx context.Context, t board.Tracker, o *boardOpts, _ []string) (any, error) {
	items, err := archiveDone(ctx, t, o.keep, 0, o.dry, "")
	if err != nil && len(items) > 0 {
		var ids []string
		for _, it := range items {
			ids = append(ids, it.ID)
		}
		err = fmt.Errorf("archived %s, then stopped: %w", strings.Join(ids, ", "), err)
	}
	if items == nil {
		items = []board.Item{}
	}
	return items, err
}

// archiveDone archives the Done items beyond the newest keep, oldest first, and returns those
// it archived, or with dry those it would. limit, when above zero, is the most it takes in one
// run; the item skip is left alone. It stops at the first write that fails.
func archiveDone(ctx context.Context, t board.Tracker, keep, limit int, dry bool, skip string) ([]board.Item, error) {
	ar, ok := t.(board.Archiver)
	if !ok {
		return nil, errors.New("this board cannot archive items")
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return nil, err
	}
	needed := lane.NeededItems(items)
	if skip != "" {
		needed[skip] = true
	}
	found := board.ArchiveCandidates(items, keep, needed)
	if limit > 0 && len(found) > limit {
		found = found[:limit]
	}
	if dry {
		return found, nil
	}
	for i, it := range found {
		if err := ar.Archive(ctx, it.ID); err != nil {
			return found[:i], err
		}
	}
	return found, nil
}

// boardSetup makes the adapter's board fit Hyperion and says what it changed, or with o.dry
// what it would change. It cannot go through openTracker: a board that needs setup is one Open
// refuses.
func boardSetup(ctx context.Context, o *boardOpts, stdout, stderr io.Writer) int {
	a, _, err := loadProject(o.dir)
	var spec board.Spec
	if err == nil {
		spec, err = board.ParseSpec(a.Project.Board)
	}
	var tok string
	if err == nil {
		tok, err = board.Token(ctx, os.Getenv, boardTokenPath(), ghToken)
	}
	var rep *board.Report
	if err == nil {
		rep, err = board.SetupWith(ctx, board.Config{Board: spec, Token: tok, API: boardAPI},
			board.SetupOptions{DryRun: o.dry, KeepUnused: o.keepUnused})
	}
	if rep != nil {
		if o.dry {
			// On standard error: standard output holds the lines a real run would print.
			fmt.Fprintln(stderr, "board setup: dry run, nothing was written")
		}
		for _, c := range rep.Changes {
			fmt.Fprintln(stdout, c)
		}
		if err == nil && len(rep.Changes) == 0 {
			fmt.Fprintf(stdout, "board %s: nothing to change\n", spec)
		}
		for _, n := range rep.Notes {
			fmt.Fprintln(stdout, n)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "board setup:", err)
		return 1
	}
	return 0
}

// boardMigrate copies the adapter's board into o.to, verifies item by item, and removes
// source cards only when o.remove is set and verify passes.
func boardMigrate(ctx context.Context, o *boardOpts, stdout, stderr io.Writer) int {
	a, _, err := loadProject(o.dir)
	var from, to board.Spec
	if err == nil {
		from, err = board.ParseSpec(a.Project.Board)
	}
	if err == nil {
		to, err = board.ParseSpec(o.to)
	}
	var tok string
	if err == nil {
		tok, err = board.Token(ctx, os.Getenv, boardTokenPath(), ghToken)
	}
	var rep *board.MigrateReport
	if err == nil {
		rep, err = board.Migrate(ctx, board.MigrateOptions{
			From:       from,
			To:         to,
			Token:      tok,
			API:        boardAPI,
			DryRun:     o.dry,
			Remove:     o.remove,
			VerifyWait: migrateVerifyWait,
		})
	}
	if rep != nil {
		if perr := printMigrateReport(stdout, rep, o.json); perr != nil {
			fmt.Fprintln(stderr, "board migrate:", perr)
			return 1
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "board migrate:", err)
		return 1
	}
	return 0
}

func printMigrateReport(w io.Writer, rep *board.MigrateReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if rep.DryRun {
		fmt.Fprintf(w, "migrate %s -> %s (dry run)\n", rep.From, rep.To)
	} else {
		fmt.Fprintf(w, "migrate %s -> %s\n", rep.From, rep.To)
	}
	for _, f := range rep.Fields {
		fmt.Fprintf(w, "  field: %s\n", f)
	}
	fmt.Fprintf(w, "  items: %d added, %d drafts recreated, %d updated, %d unchanged\n",
		rep.Added, len(rep.Drafts), rep.Updated, rep.Unchanged)
	if len(rep.Drafts) > 0 {
		if rep.DryRun {
			fmt.Fprintln(w, "  drafts cannot move between projects (would recreate as new drafts):")
			for _, d := range rep.Drafts {
				fmt.Fprintf(w, "    %s: %s\n", d.SourceID, d.Title)
			}
		} else {
			fmt.Fprintln(w, "  drafts cannot move between projects (recreated as new drafts):")
			for _, d := range rep.Drafts {
				fmt.Fprintf(w, "    %s -> %s: %s\n", d.SourceID, d.TargetID, d.Title)
			}
		}
	}
	if !rep.DryRun {
		if rep.Verified {
			fmt.Fprintln(w, "  verify: ok")
		} else if len(rep.Mismatches) > 0 {
			fmt.Fprintf(w, "  verify: failed (%d mismatch(es))\n", len(rep.Mismatches))
			for _, m := range rep.Mismatches {
				fmt.Fprintf(w, "    %s\n", m)
			}
		}
	}
	if rep.Removed > 0 {
		fmt.Fprintf(w, "  removed: %d card(s) from %s\n", rep.Removed, rep.From)
	}
	for _, n := range rep.Notes {
		fmt.Fprintf(w, "  note: %s\n", n)
	}
	if len(rep.NotCopied) > 0 {
		fmt.Fprintf(w, "  not copied by API: %s\n", strings.Join(rep.NotCopied, "; "))
	}
	return nil
}

// warnNoLane says on w, as a warning that changes no exit code, when the board has no Lane
// field: it lists and checks fine, but only a claim refuses it, so a setup that missed the
// field would be found late.
func warnNoLane(w io.Writer, cmd string, t board.Tracker) {
	if !t.HasLane() {
		fmt.Fprintf(w, "%s: warning: the board has no Lane field, so lanes cannot run (hyp claim refuses); add a text, number or single-select field named Lane, or run hyp board setup\n", cmd)
	}
}

// loadProject loads the adapter at or above dir, naming every bad key if it is not valid.
func loadProject(dir string) (*adapter.Adapter, string, error) {
	a, path, err := adapter.Load(dir)
	var bad *adapter.Errors
	switch {
	case errors.As(err, &bad):
		return nil, path, fmt.Errorf("the adapter is not valid (hyp adapter check):\n%v", bad)
	case err != nil:
		return nil, path, err
	}
	return a, path, nil
}

// openBoard opens the board the adapter at dir names.
func openBoard(ctx context.Context, dir string) (board.Tracker, error) {
	a, _, err := loadProject(dir)
	if err != nil {
		return nil, err
	}
	return openTracker(ctx, a)
}

// openTracker opens the board an adapter names.
func openTracker(ctx context.Context, a *adapter.Adapter) (board.Tracker, error) {
	spec, err := board.ParseSpec(a.Project.Board)
	if err != nil {
		return nil, err
	}
	tok, err := board.Token(ctx, os.Getenv, boardTokenPath(), ghToken)
	if err != nil {
		return nil, err
	}
	return board.Open(ctx, board.Config{Board: spec, Token: tok, API: boardAPI})
}

// printItems writes res, an item or a list of them, as JSON or as one tab-separated line
// each.
func printItems(w io.Writer, res any, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	var items []board.Item
	switch v := res.(type) {
	case board.Item:
		items = []board.Item{v}
	case []board.Item:
		items = v
	}
	for _, it := range items {
		fmt.Fprintln(w, row(it))
	}
	return nil
}

// row is an item as one line: id, status, kind, issue reference, priority, size, lane and
// title, separated by tabs, "-" for what is empty. A tab or newline in a value becomes a
// space, so a line is always eight fields.
func row(it board.Item) string {
	cols := []string{it.ID, it.Status, it.Kind, it.Ref(), it.Priority, it.Size, it.Lane, it.Title}
	for i, c := range cols {
		if c = strings.Join(strings.Fields(c), " "); c == "" {
			c = "-"
		}
		cols[i] = c
	}
	return strings.Join(cols, "\t")
}

// parseInterspersed parses flags that may come before, between and after the positional
// arguments, which flag.Parse alone stops at: "move <item> <status> --json". A "--" ends the
// flags.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if used := len(args) - len(rest); used > 0 && args[used-1] == "--" {
			return append(pos, rest...), nil
		}
		if len(rest) == 0 {
			return pos, nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}
