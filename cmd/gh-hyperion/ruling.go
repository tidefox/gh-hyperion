package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const rulingUsage = `  gh-hyperion ruling [-C dir] (--answer text | --answer-file file|-) [--json] <item>
      Records the operator's answer to an item awaiting a ruling in Needs you (ADR 0020):
      appends a dated entry under "## Rulings" in the item's body, clears ruling from its
      hyperion block, moves the item back to its previous status (or In progress when a lane
      is set, else Inbox; returning to Ready still checks the Ready contract and falls back
      to Inbox if unmet), and journals "ruling". The answer and updated body go through
      commands.scan before any write. Refuses an item that is not in Needs you awaiting a
      ruling. Exit 0 on success, 1 on a refusal or error, 2 on bad usage.`

// maxRulingAnswer is the byte limit on an operator's ruling answer (ADR 0020).
const maxRulingAnswer = 4000

// rulingNow returns the current time for dating "## Rulings" entries; a test may override it.
var rulingNow = time.Now

// rulingResult says what `hyp ruling` did.
type rulingResult struct {
	Item       string `json:"item"`
	Ref        string `json:"ref,omitempty"`
	Question   string `json:"question"`
	Answer     string `json:"answer"`
	FromStatus string `json:"from_status"`
	ToStatus   string `json:"to_status"`
}

func rulingCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var dir, answer, answerFile string
	var asJSON bool
	fs := flag.NewFlagSet("ruling", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&dir, "C", ".", "a directory in the project")
	fs.StringVar(&answer, "answer", "", "the operator's ruling")
	fs.StringVar(&answerFile, "answer-file", "", "file holding the ruling, or - for standard input")
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	rest, err := parseInterspersed(fs, args)
	hasAnswer, hasFile := false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "answer":
			hasAnswer = true
		case "answer-file":
			hasFile = true
		}
	})
	if err != nil || len(rest) != 1 || hasAnswer == hasFile {
		fmt.Fprintln(stderr, "usage:\n"+rulingUsage)
		return 2
	}
	if hasFile {
		src := stdin
		if answerFile != "-" {
			f, err := os.Open(answerFile)
			if err != nil {
				fmt.Fprintln(stderr, "ruling:", err)
				return 1
			}
			defer f.Close()
			src = f
		}
		b, err := io.ReadAll(io.LimitReader(src, maxRulingAnswer+1024))
		if err != nil {
			fmt.Fprintln(stderr, "ruling:", err)
			return 1
		}
		answer = string(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := doRuling(ctx, dir, rest[0], answer, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "ruling:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, "ruling", res)
	}
	fmt.Fprintf(stdout, "%s ruling recorded; moved to %s\n", res.Item, res.ToStatus)
	return 0
}

// doNeedsYouRuling handles `hyp needs-you --kind ruling --reason <question> <item>`: it
// validates and scans the question, writes `ruling = <question>` into the item's hyperion
// block, moves the item to Needs you, posts the one-line comment on an issue, and journals
// `needs_you` with `failure_kind = "ruling"`, `reason = <question>` and `previous_status`.
func doNeedsYouRuling(ctx context.Context, dir, ref, reason, pane string, stderr io.Writer) (needsYouResult, error) {
	question := strings.TrimSpace(reason)
	if err := validateRulingQuestion(question); err != nil {
		return needsYouResult{}, err
	}
	if err := scanTexts(ctx, dir, []string{scanIssueBody}, []string{question}); err != nil {
		return needsYouResult{}, err
	}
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
	if item.Kind != board.KindDraft && item.Kind != board.KindIssue {
		return needsYouResult{}, fmt.Errorf("%s is a %s; only a draft or an issue can hold a ruling", item.ID, item.Kind)
	}
	spec, _, err := lane.ParseSpec(item.Body)
	if err != nil {
		return needsYouResult{}, fmt.Errorf("%s: %w", item.ID, err)
	}
	jr, err := journal.New("")
	if err != nil {
		return needsYouResult{}, err
	}
	entries, err := jr.Read(a.Project.Name, item.ID)
	if err != nil {
		return needsYouResult{}, err
	}

	line := needsYouLine(foreman.KindRuling, question, item.Lane)
	res := needsYouResult{Item: item.ID, Ref: item.Ref(), Line: line}

	// Already in Needs you for this exact ruling with its line posted: leave it alone.
	if item.Status == board.NeedsYou && strings.TrimSpace(spec.Ruling) == question {
		if last, ok := pendingNeedsYou(entries); ok &&
			strField(last, "failure_kind") == foreman.KindRuling &&
			last.Fields["commented"] == true &&
			last.Time.After(claimTime(entries)) {
			res.Commented = true
			return res, nil
		}
	}

	if spec.Ruling != question {
		spec.Ruling = question
		newBody, err := lane.SetSpec(item.Body, spec)
		if err != nil {
			return res, fmt.Errorf("%s: %w", item.ID, err)
		}
		if len(newBody) > board.MaxBody {
			return res, fmt.Errorf("%s: updated body is %d bytes, at most %d", item.ID, len(newBody), board.MaxBody)
		}
		if err := scanTexts(ctx, dir, []string{scanIssueBody}, []string{newBody}); err != nil {
			return res, err
		}
		if _, err := t.SetBody(ctx, item.ID, newBody); err != nil {
			return res, err
		}
	}

	if item.Status != board.NeedsYou {
		if _, err := t.Move(ctx, item.ID, board.NeedsYou); err != nil {
			return res, err
		}
		res.Moved = true
	}

	fields := map[string]any{
		"failure_kind": foreman.KindRuling,
		"reason":       question,
	}
	if prev := previousStatusForNeedsYou(item.Status, entries); prev != "" {
		fields["previous_status"] = prev
	}
	if pane != "" {
		p, err := jr.File(a.Project.Name, item.ID, ".screen.txt")
		if err == nil {
			err = os.WriteFile(p, []byte(lastLines(pane, screenLines)), 0o600)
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
		if postErr = scanTexts(ctx, dir, []string{scanComment}, []string{line}); postErr != nil {
			break
		}
		var gh *gitHub
		if gh, postErr = openGitHub(ctx, owner, name, commentPerms, stderr); postErr == nil {
			defer gh.Close()
			if postErr = gh.Comment(ctx, owner, name, item.Number, line); postErr == nil {
				res.Commented = true
			}
		}
	}
	fields["commented"] = res.Commented
	if _, err := jr.Append(a.Project.Name, item.ID, lanerec.KindNeedsYou, fields); err != nil {
		return res, err
	}
	if postErr != nil {
		return res, fmt.Errorf("%s is in %s, but its line was not posted (run again to post it): %w", item.ID, board.NeedsYou, postErr)
	}
	return res, nil
}

func doRuling(ctx context.Context, dir, ref, rawAnswer string, _ io.Writer) (rulingResult, error) {
	answer := strings.TrimSpace(rawAnswer)
	if err := validateRulingAnswer(answer); err != nil {
		return rulingResult{}, err
	}
	if err := scanTexts(ctx, dir, []string{scanIssueBody}, []string{answer}); err != nil {
		return rulingResult{}, err
	}
	a, _, err := loadProject(dir)
	if err != nil {
		return rulingResult{}, err
	}
	t, err := openTracker(ctx, a)
	if err != nil {
		return rulingResult{}, err
	}
	items, err := t.List(ctx, "")
	if err != nil {
		return rulingResult{}, err
	}
	item, err := board.Find(items, ref)
	if err != nil {
		return rulingResult{}, err
	}
	if item.Kind != board.KindDraft && item.Kind != board.KindIssue {
		return rulingResult{}, fmt.Errorf("%s is a %s; only a draft or an issue can hold a ruling", item.ID, item.Kind)
	}
	if item.Status != board.NeedsYou {
		return rulingResult{}, fmt.Errorf("%s is %s, not %s", item.ID, orDash(item.Status), board.NeedsYou)
	}
	spec, hadBlock, err := lane.ParseSpec(item.Body)
	if err != nil {
		return rulingResult{}, fmt.Errorf("%s: %w", item.ID, err)
	}
	jr, err := journal.New("")
	if err != nil {
		return rulingResult{}, err
	}
	entries, err := jr.Read(a.Project.Name, item.ID)
	if err != nil {
		return rulingResult{}, err
	}

	blockQuestion := strings.TrimSpace(spec.Ruling)
	nyEntry, hasPendingNY := pendingNeedsYou(entries)
	hasJournalRuling := hasPendingNY && strField(nyEntry, "failure_kind") == foreman.KindRuling
	if blockQuestion == "" && !hasJournalRuling {
		if hasPendingNY {
			if k := strField(nyEntry, "failure_kind"); k != "" {
				return rulingResult{}, fmt.Errorf("%s is in %s with kind %q, not %s", item.ID, board.NeedsYou, k, foreman.KindRuling)
			}
		}
		return rulingResult{}, fmt.Errorf("%s is in %s, but is not awaiting a ruling", item.ID, board.NeedsYou)
	}
	question := blockQuestion
	if question == "" {
		question = strings.TrimSpace(strField(nyEntry, "reason"))
	}

	cleared := spec
	cleared.Ruling = ""
	body := item.Body
	if hadBlock && spec.Ruling != "" {
		body, err = lane.SetSpec(body, cleared)
		if err != nil {
			return rulingResult{}, fmt.Errorf("%s: %w", item.ID, err)
		}
	}
	newBody := appendRulingSection(body, rulingNow().UTC().Format("2006-01-02"), question, answer)
	if len(newBody) > board.MaxBody {
		return rulingResult{}, fmt.Errorf("%s: updated body is %d bytes, at most %d", item.ID, len(newBody), board.MaxBody)
	}
	back, backFound, err := lane.ParseSpec(newBody)
	if err != nil || backFound != hadBlock || (hadBlock && !reflect.DeepEqual(normalizeSpec(back), normalizeSpec(cleared))) {
		return rulingResult{}, fmt.Errorf("%s: ruling text would alter the item's hyperion block", item.ID)
	}
	if err := scanTexts(ctx, dir, []string{scanIssueBody}, []string{newBody}); err != nil {
		return rulingResult{}, err
	}

	toStatus := rulingReturnStatus(item, cleared, nyEntry, hasPendingNY)

	if _, err := t.SetBody(ctx, item.ID, newBody); err != nil {
		return rulingResult{}, err
	}
	if _, err := t.Move(ctx, item.ID, toStatus); err != nil {
		return rulingResult{}, err
	}
	if _, err := jr.Append(a.Project.Name, item.ID, lanerec.KindRuling, map[string]any{
		"question":    question,
		"answer":      answer,
		"from_status": item.Status,
		"to_status":   toStatus,
	}); err != nil {
		return rulingResult{}, err
	}
	return rulingResult{
		Item:       item.ID,
		Ref:        item.Ref(),
		Question:   question,
		Answer:     answer,
		FromStatus: item.Status,
		ToStatus:   toStatus,
	}, nil
}

func validateRulingQuestion(q string) error {
	if q == "" {
		return errors.New("ruling question must not be empty")
	}
	if strings.ContainsRune(q, '\x00') {
		return errors.New("ruling question must not contain NUL bytes")
	}
	if len(q) > lane.MaxRuling {
		return fmt.Errorf("ruling question is %d bytes, at most %d", len(q), lane.MaxRuling)
	}
	return nil
}

func validateRulingAnswer(a string) error {
	if a == "" {
		return errors.New("ruling answer must not be empty")
	}
	if strings.ContainsRune(a, '\x00') {
		return errors.New("ruling answer must not contain NUL bytes")
	}
	if len(a) > maxRulingAnswer {
		return fmt.Errorf("ruling answer is %d bytes, at most %d", len(a), maxRulingAnswer)
	}
	return nil
}

// previousStatusForNeedsYou returns the status to record as previous_status on a needs_you
// journal entry: the item's current status when it is not already Needs you, else the
// previous_status carried on the latest pending needs_you entry (so a comment retry or a
// ruling asked on an item already in Needs you does not lose where it came from).
func previousStatusForNeedsYou(currentStatus string, entries []journal.Entry) string {
	if currentStatus != "" && currentStatus != board.NeedsYou {
		return currentStatus
	}
	if last, ok := pendingNeedsYou(entries); ok {
		if ps := strings.TrimSpace(strField(last, "previous_status")); ps != "" && ps != board.NeedsYou {
			return ps
		}
	}
	return ""
}

// pendingNeedsYou returns the latest needs_you journal entry if no ruling or claim entry
// has occurred after it.
func pendingNeedsYou(entries []journal.Entry) (journal.Entry, bool) {
	for i := len(entries) - 1; i >= 0; i-- {
		switch entries[i].Kind {
		case lanerec.KindNeedsYou:
			return entries[i], true
		case lanerec.KindRuling, lanerec.KindClaim:
			return journal.Entry{}, false
		}
	}
	return journal.Entry{}, false
}

// rulingReturnStatus picks the board status an item moves to after its ruling is answered
// (ADR 0020): the previous_status on the latest pending needs_you entry (checking the Ready
// contract if returning to Ready, falling back to Inbox if unmet); with no previous_status
// in the local journal, In progress when Lane is set, else Inbox.
func rulingReturnStatus(item board.Item, spec lane.Spec, ny journal.Entry, hasNY bool) string {
	if hasNY {
		switch strings.TrimSpace(strField(ny, "previous_status")) {
		case board.Ready:
			if lane.CheckReadyContract(spec, item.Size) == nil {
				return board.Ready
			}
			return board.Inbox
		case board.Inbox:
			return board.Inbox
		case board.InProgress:
			return board.InProgress
		case board.InReview:
			return board.InReview
		}
	}
	if strings.TrimSpace(item.Lane) != "" {
		return board.InProgress
	}
	return board.Inbox
}

var mdOpenFence = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})[^`]*$")

// appendRulingSection appends a dated question/answer entry under "## Rulings" in body,
// creating the section at the end of body if it does not exist. Fenced code blocks are
// skipped so headings inside code examples are not matched.
func appendRulingSection(body, date, question, answer string) string {
	var entry strings.Builder
	entry.WriteString("### ")
	entry.WriteString(date)
	entry.WriteString("\n\n")
	if question != "" {
		entry.WriteString("**Question:** ")
		entry.WriteString(question)
		entry.WriteString("\n\n")
	}
	entry.WriteString("**Answer:** ")
	entry.WriteString(answer)
	entryLines := strings.Split(entry.String(), "\n")

	norm := strings.ReplaceAll(body, "\r\n", "\n")
	if strings.TrimSpace(norm) == "" {
		return "## Rulings\n\n" + entry.String() + "\n"
	}
	lines := strings.Split(strings.TrimRight(norm, "\n"), "\n")

	secIdx := -1
	endIdx := len(lines)
	var closeFence *regexp.Regexp
	for i, line := range lines {
		if closeFence != nil {
			if closeFence.MatchString(line) {
				closeFence = nil
			}
			continue
		}
		if m := mdOpenFence.FindStringSubmatch(line); m != nil {
			f := m[1]
			closeFence = regexp.MustCompile("^ {0,3}" + regexp.QuoteMeta(f[:1]) + "{" + fmt.Sprint(len(f)) + ",}[ \t]*$")
			continue
		}
		trimmed := strings.TrimSpace(line)
		if secIdx < 0 {
			if trimmed == "## Rulings" {
				secIdx = i
			}
			continue
		}
		if strings.HasPrefix(trimmed, "## ") || strings.HasPrefix(trimmed, "# ") {
			endIdx = i
			break
		}
	}

	if secIdx < 0 {
		out := append(append(lines, "", "## Rulings", ""), entryLines...)
		return strings.Join(out, "\n") + "\n"
	}

	// Trim trailing blank lines inside the existing "## Rulings" section before appending.
	insertAt := endIdx
	for insertAt > secIdx+1 && strings.TrimSpace(lines[insertAt-1]) == "" {
		insertAt--
	}
	var out []string
	out = append(out, lines[:insertAt]...)
	out = append(out, "")
	out = append(out, entryLines...)
	if endIdx < len(lines) {
		out = append(out, "")
		out = append(out, lines[endIdx:]...)
	}
	return strings.Join(out, "\n") + "\n"
}

func normalizeSpec(s lane.Spec) lane.Spec {
	for _, l := range []*[]string{&s.Acceptance, &s.Paths, &s.Labels, &s.DependsOn, &s.ConflictsWith} {
		if len(*l) == 0 {
			*l = nil
		}
	}
	return s
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
