package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/opbrief"
)

const followUpsUsage = `  gh-hyperion follow-ups [-C dir] [--json]
  gh-hyperion follow-ups add [-C dir] [--json] <id>...
  gh-hyperion follow-ups drop [-C dir] [--json] <id>...
      Work that finished lanes saw and left alone: the entries under Follow-ups in the
      pull request summary of each lane closed on this host, newest first, until answered.
      Listing writes nothing. add puts each named one on the board as a draft in Inbox, with
      the pull request it came from, after commands.scan has read it; drop only takes it off
      the list. Both journal follow_up on the item it came from. Nothing is added without
      add, and nothing here promotes: the draft still needs its Ready contract. Every id is
      checked before the first write. Refuses to add or drop from inside a lane's worktree.
      Exit 0 on success, 1 on a refusal or error, 2 on bad usage.`

// maxFollowUpTitle bounds the title of a draft made from a follow-up; its body has it all.
const maxFollowUpTitle = 100

type followUpAnswer struct {
	opbrief.FollowUp
	Act   string      `json:"act"` // "added" or "dropped"
	Draft *board.Item `json:"draft,omitempty"`
}

func followUpsCmd(args []string, stdout, stderr io.Writer) int {
	act := ""
	if len(args) > 0 && (args[0] == "add" || args[0] == "drop") {
		act, args = args[0], args[1:]
	}
	var dir string
	var asJSON bool
	fs := flag.NewFlagSet("follow-ups", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	ids, err := parseInterspersed(fs, args)
	if err != nil || (act == "") != (len(ids) == 0) {
		fmt.Fprintln(stderr, "usage:\n"+followUpsUsage)
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "follow-ups:", err)
		return 1
	}
	a, _, err := loadProject(dir)
	if err != nil {
		return fail(err)
	}
	jr, err := journal.New("")
	if err != nil {
		return fail(err)
	}
	open, err := opbrief.FollowUps(jr, a.Project.Name)
	if err != nil {
		return fail(err)
	}
	if act == "" {
		if asJSON {
			return printJSON(stdout, stderr, "follow-ups", open)
		}
		for _, f := range open {
			fmt.Fprintln(stdout, followUpLine(f))
		}
		if len(open) == 0 {
			fmt.Fprintln(stdout, "No follow-ups wait for an answer.")
		}
		return 0
	}

	if _, err := lanerec.FindState(jr, dir); err == nil {
		return fail(errors.New("this is a lane's worktree; only the operator answers a follow-up. Run it from the project's main checkout"))
	} else if !errors.Is(err, lanerec.ErrNoLane) {
		return fail(err)
	}
	var picked []opbrief.FollowUp
	for _, id := range ids {
		i := slices.IndexFunc(open, func(f opbrief.FollowUp) bool { return f.ID == id })
		if i < 0 {
			return fail(fmt.Errorf("no open follow-up %.64q; nothing was changed", id))
		}
		if !slices.ContainsFunc(picked, func(f opbrief.FollowUp) bool { return f.ID == id }) {
			picked = append(picked, open[i])
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var t board.Tracker
	if act == "add" {
		var kinds, texts []string
		for _, f := range picked {
			title, body := followUpDraft(f)
			kinds, texts = append(kinds, scanIssueTitle, scanIssueBody), append(texts, title, body)
		}
		if err := scanTexts(ctx, dir, kinds, texts); err != nil {
			return fail(err)
		}
		if t, err = openTracker(ctx, a); err != nil {
			return fail(err)
		}
	}
	done := []followUpAnswer{}
	for _, f := range picked {
		ans := followUpAnswer{FollowUp: f, Act: "dropped"}
		fields := map[string]any{"id": f.ID, "act": ans.Act}
		if act == "add" {
			title, body := followUpDraft(f)
			it, err := t.Add(ctx, title, body)
			if err != nil {
				return fail(fmt.Errorf("%s was not added (%d before it were): %w", f.ID, len(done), err))
			}
			ans.Act, ans.Draft = "added", &it
			fields["act"], fields["draft"] = ans.Act, it.ID
		}
		if _, err := jr.Append(a.Project.Name, f.Item, lanerec.KindFollowUp, fields); err != nil {
			if ans.Draft != nil {
				err = fmt.Errorf("%s is on the board as %s, but the journal was not written, so it is still listed: %w", f.ID, ans.Draft.ID, err)
			}
			return fail(err)
		}
		done = append(done, ans)
		if !asJSON {
			line := f.ID + " dropped"
			if ans.Draft != nil {
				line = f.ID + " added to Inbox as " + ans.Draft.ID
			}
			fmt.Fprintln(stdout, line)
		}
	}
	if asJSON {
		return printJSON(stdout, stderr, "follow-ups", done)
	}
	return 0
}

func followUpLine(f opbrief.FollowUp) string {
	from := f.Item
	if f.PR > 0 {
		from = fmt.Sprintf("PR #%d", f.PR)
	}
	return fmt.Sprintf("%s  %s  %s", f.ID, from, f.Text)
}

// followUpDraft is the title and body of the draft a follow-up becomes: its first sentence
// without markup, and all of it with where it came from.
func followUpDraft(f opbrief.FollowUp) (title, body string) {
	title = strings.NewReplacer("**", "", "__", "", "`", "").Replace(f.Text)
	if i := strings.Index(title, ". "); i > 0 {
		title = title[:i]
	}
	if r := []rune(title); len(r) > maxFollowUpTitle {
		title = string(r[:maxFollowUpTitle-3])
		if i := strings.LastIndexByte(title, ' '); i > 0 {
			title = title[:i]
		}
		title += "..."
	}
	from := f.URL
	if from == "" {
		from = f.Item
	}
	return strings.TrimRight(title, "."), f.Text + "\n\nA lane saw this and left it alone: " + from + "\n"
}
