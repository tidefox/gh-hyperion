// Package opbrief holds the parts of the operator's brief (`hyp brief --me`) that work on
// local state and board items: when the last brief was taken, what the journals recorded
// since, host quota summaries, and stuck design work / board housekeeping that waits on the
// operator. Nothing here reads GitHub or the board; the command joins those in.
//
// Events are the facts of the journals, never an agent's account of itself. The journal has
// no "merged" entry: a lane that finished is "closed" and its pull request is named, and the
// brief reads a merge from GitHub (the lane's verdict) while the lane is still open.
package opbrief

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// stateItem names the state file beside the journals: <state>/<project>/operator-brief.json.
// It is not a .jsonl file, so no journal listing ever mistakes it for an item.
const stateItem = "operator-brief"

// State is what is kept between two briefs.
type State struct {
	// Time is when the last brief began. The next one reports what the journals gained after
	// it, so an entry written while that brief was reading GitHub shows in the next.
	Time time.Time `json:"time"`
}

// ReadState returns the last brief's state; ok is false when there has been none.
func ReadState(j *journal.Journal, project string) (st State, ok bool, err error) {
	p, err := j.File(project, stateItem, ".json")
	if err != nil {
		return State{}, false, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, fmt.Errorf("opbrief: %w", err)
	}
	if err := json.Unmarshal(b, &st); err != nil || st.Time.IsZero() {
		// A state that cannot be read is no state: the next brief is a first one and
		// writes a good file.
		return State{}, false, nil
	}
	return st, true, nil
}

// WriteState replaces the state atomically: a brief that is cut off leaves the old one.
func WriteState(j *journal.Journal, project string, st State) error {
	p, err := j.File(project, stateItem, ".json")
	if err != nil {
		return err
	}
	b, err := json.Marshal(State{Time: st.Time.UTC()})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".operator-brief-*.tmp")
	if err != nil {
		return fmt.Errorf("opbrief: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("opbrief: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("opbrief: %w", err)
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return fmt.Errorf("opbrief: %w", err)
	}
	return nil
}

// What an event is, as the brief names it.
const (
	Claimed  = "claimed"   // a lane was claimed
	InReview = "in-review" // CI went green and the item went to In review
	Closed   = "closed"    // the lane was closed (`lane done`), after a merge or forced
	Failed   = "failed"    // a try budget ran out, a claim was taken back, or a push or rebase did not finish
	NeedsYou = "needs-you" // the item went to Needs you
)

// Event is one thing the journals recorded that the operator may not have seen.
type Event struct {
	Time   time.Time `json:"time"`
	Item   string    `json:"item"`
	Kind   string    `json:"kind"`
	PR     int       `json:"pr,omitempty"`
	Detail string    `json:"detail,omitempty"`
	// Wake says which wake for its kind of failure this is, counted from 1. Only an event that a
	// caller of EventsWith names has it.
	Wake int `json:"wake,omitempty"`
}

// Events reads every journal of the project and returns the entries after since and up to
// and including until, oldest first. Journal kinds map to events as the constants above say;
// the rest (wakes, heartbeats, verify tries) are the lane's own business and are left out.
func Events(j *journal.Journal, project string, since, until time.Time) ([]Event, error) {
	return EventsWith(j, project, since, until, nil)
}

// Journals reads a project's journals, as *journal.Journal does.
type Journals interface {
	Items(project string) ([]string, error)
	Read(project, item string) ([]journal.Entry, error)
}

// EventsWith is Events for a viewer that lists more than the brief: name is asked first what an
// entry is, and an entry it does not know is the brief's to name. The item, the time and the
// pull request are filled in for both.
func EventsWith(j Journals, project string, since, until time.Time, name func(journal.Entry) (Event, bool)) ([]Event, error) {
	items, err := j.Items(project)
	if err != nil {
		return nil, err
	}
	var out []Event
	for _, item := range items {
		entries, err := j.Read(project, item)
		if err != nil {
			return nil, err
		}
		pr := 0
		for _, e := range entries {
			if n := intField(e, "pr"); n > 0 {
				pr = n // the lane's pull request, as far as this entry knows
			}
			if !e.Time.After(since) || e.Time.After(until) {
				continue
			}
			var ev Event
			ok := false
			if name != nil {
				ev, ok = name(e)
			}
			if !ok {
				if ev, ok = eventOf(e); !ok {
					continue
				}
			}
			ev.Time, ev.Item, ev.PR = e.Time, item, pr
			out = append(out, ev)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Time.Before(out[b].Time) })
	return out, nil
}

func eventOf(e journal.Entry) (Event, bool) {
	var ev Event
	switch e.Kind {
	case lanerec.KindClaim:
		ev.Kind = Claimed
		if e.Fields["mode"] == lanerec.ModeOperator {
			ev.Detail = "operator-run"
		}
	case lanerec.KindReview:
		ev.Kind = InReview
	case lanerec.KindClose:
		ev.Kind = Closed
		if forced, _ := e.Fields["forced"].(bool); forced {
			ev.Detail = "forced"
		}
	case lanerec.KindNeedsYou:
		ev.Kind = NeedsYou
		ev.Detail = firstText(e, "reason", "kind")
	case lanerec.KindFailure:
		ev.Kind = Failed
		ev.Detail = firstText(e, "reason", "kind")
	case lanerec.KindClaimAborted:
		ev.Kind = Failed
		ev.Detail = "claim taken back: " + firstText(e, "reason", "error")
	case lanerec.KindPushFailed:
		ev.Kind = Failed
		ev.Detail = "push: " + firstText(e, "error")
	case lanerec.KindPrePRFailed:
		ev.Kind = Failed
		ev.Detail = "pre_pr: " + firstText(e, "reason")
	case lanerec.KindRebaseFailed:
		ev.Kind = Failed
		ev.Detail = "rebase: " + firstText(e, "reason")
	case lanerec.KindAutoMergeFailed:
		ev.Kind = Failed
		ev.Detail = "automerge: " + firstText(e, "error", "reason")
	default:
		return Event{}, false
	}
	return ev, true
}

func firstText(e journal.Entry, keys ...string) string {
	for _, k := range keys {
		if s, _ := e.Fields[k].(string); s != "" {
			return s
		}
	}
	return ""
}

func intField(e journal.Entry, key string) int {
	switch v := e.Fields[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// Attention kinds produced from repository and board state for the operator's brief.
const (
	KindProposedADR     = "proposed-adr"
	KindSplitParent     = "split-parent"
	KindInboxIncomplete = "inbox-incomplete"
)

// Attention is one item of stuck design work or board housekeeping that waits on the
// operator in `hyp brief --me`.
type Attention struct {
	Kind    string   `json:"kind"`
	Item    string   `json:"item,omitempty"`
	Ref     string   `json:"ref,omitempty"`
	Title   string   `json:"title"`
	Why     string   `json:"why"`
	Missing []string `json:"missing,omitempty"`
	Command string   `json:"command,omitempty"`
}

const maxADRRefLabels = 4

var (
	adrFilePat     = regexp.MustCompile(`^(\d+)-.*\.md$`)
	adrProposedPat = regexp.MustCompile(`(?i)^(?:[-*]\s+)?status:\s*proposed(?:\s|$)`)
	adrMentionPat  = regexp.MustCompile(`(?i)\b(?:ADR[\s#-]+|docs/adr/)0*(\d+)\b`)
	codeFencePat   = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
)

// DesignAttention inspects repoRoot (for proposed ADRs in docs/adr) and items (for open
// board items that name or wait on them, split parents whose parts are all Done, and Inbox
// items missing a Ready contract field) and returns one entry per matching item. An empty
// case contributes nothing; a missing docs/adr directory is not an error.
func DesignAttention(repoRoot string, items []board.Item) ([]Attention, error) {
	adrs, err := proposedADRAttention(repoRoot, items)
	if err != nil {
		return nil, err
	}
	splits, splitParents := splitParentAttention(items)
	inbox := incompleteInboxAttention(items, splitParents)

	out := make([]Attention, 0, len(adrs)+len(splits)+len(inbox))
	out = append(out, adrs...)
	out = append(out, splits...)
	out = append(out, inbox...)
	return out, nil
}

type proposedADR struct {
	num  int
	file string
	path string
}

func proposedADRAttention(repoRoot string, items []board.Item) ([]Attention, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return nil, nil
	}
	adrDir := filepath.Join(repoRoot, "docs", "adr")
	entries, err := os.ReadDir(adrDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("opbrief: %w", err)
	}
	var adrs []proposedADR
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := adrFilePat.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		num, err := strconv.Atoi(m[1])
		if err != nil || num <= 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(adrDir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("opbrief: %w", err)
		}
		if !isProposedADR(string(raw)) {
			continue
		}
		adrs = append(adrs, proposedADR{
			num:  num,
			file: e.Name(),
			path: "docs/adr/" + e.Name(),
		})
	}
	if len(adrs) == 0 {
		return nil, nil
	}
	sort.Slice(adrs, func(i, j int) bool {
		if adrs[i].num != adrs[j].num {
			return adrs[i].num < adrs[j].num
		}
		return adrs[i].file < adrs[j].file
	})

	// Index every item's direct ADR matches and depends_on links so open items that wait
	// on an item referencing a proposed ADR are included alongside direct references.
	direct := make(map[string]map[string]bool, len(items))
	deps := make(map[string][]string, len(items))
	for _, it := range items {
		if it.Kind == board.KindRedacted {
			continue
		}
		if m := directADRMatches(it, adrs); len(m) > 0 {
			direct[it.ID] = m
		}
		if spec, _, err := lane.ParseSpec(it.Body); err == nil && len(spec.DependsOn) > 0 {
			deps[it.ID] = spec.DependsOn
		}
	}

	refsByADR := make(map[string][]string, len(adrs))
	for _, it := range items {
		if it.Kind == board.KindRedacted || it.Status == board.Done {
			continue
		}
		matched := map[string]bool{}
		visited := map[string]bool{it.ID: true}
		queue := []string{it.ID}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for p := range direct[cur] {
				matched[p] = true
			}
			for _, d := range deps[cur] {
				if !visited[d] {
					visited[d] = true
					queue = append(queue, d)
				}
			}
		}
		if len(matched) == 0 {
			continue
		}
		lbl := itemLabel(it)
		for p := range matched {
			refsByADR[p] = append(refsByADR[p], lbl)
		}
	}

	var out []Attention
	for _, adr := range adrs {
		refs := refsByADR[adr.path]
		if len(refs) == 0 {
			continue
		}
		summary := strings.Join(refs, ", ")
		if len(refs) > maxADRRefLabels {
			summary = fmt.Sprintf("%s (+%d more)", strings.Join(refs[:maxADRRefLabels], ", "), len(refs)-maxADRRefLabels)
		}
		out = append(out, Attention{
			Kind:  KindProposedADR,
			Title: adr.path,
			Why:   "proposed; needed by " + summary,
		})
	}
	return out, nil
}

func isProposedADR(text string) bool {
	for _, line := range nonFencedLines(text) {
		if adrProposedPat.MatchString(strings.TrimSpace(line)) {
			return true
		}
	}
	return false
}

func nonFencedLines(text string) []string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	var closeFence *regexp.Regexp
	for _, line := range lines {
		if closeFence != nil {
			if closeFence.MatchString(line) {
				closeFence = nil
			}
			continue
		}
		if m := codeFencePat.FindStringSubmatch(line); m != nil {
			fence := m[1]
			closeFence = regexp.MustCompile("^ {0,3}" + regexp.QuoteMeta(fence[:1]) + "{" + strconv.Itoa(len(fence)) + ",}[ \t]*$")
			continue
		}
		out = append(out, line)
	}
	return out
}

func directADRMatches(it board.Item, adrs []proposedADR) map[string]bool {
	text := it.Title + "\n" + it.Body
	nums := map[int]bool{}
	for _, m := range adrMentionPat.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			nums[n] = true
		}
	}
	var out map[string]bool
	for _, adr := range adrs {
		if nums[adr.num] || strings.Contains(text, adr.file) {
			if out == nil {
				out = map[string]bool{}
			}
			out[adr.path] = true
		}
	}
	return out
}

func splitParentAttention(items []board.Item) ([]Attention, map[string]bool) {
	byID := make(map[string]board.Item, len(items))
	for _, it := range items {
		if it.Kind != board.KindRedacted {
			byID[it.ID] = it
		}
	}

	partsByParent := map[string][]string{}
	seenPart := map[string]map[string]bool{}
	addPart := func(parentID, partID string) {
		if parentID == "" || partID == "" || parentID == partID {
			return
		}
		if seenPart[parentID] == nil {
			seenPart[parentID] = map[string]bool{}
		}
		if seenPart[parentID][partID] {
			return
		}
		seenPart[parentID][partID] = true
		partsByParent[parentID] = append(partsByParent[parentID], partID)
	}

	for _, it := range items {
		if it.Kind == board.KindRedacted {
			continue
		}
		for _, rawLine := range nonFencedLines(it.Body) {
			line := strings.TrimSpace(rawLine)
			if rest, ok := cutPrefixFold(line, "Split into:"); ok {
				for _, partID := range parseSplitInto(rest, byID) {
					addPart(it.ID, partID)
				}
			}
			if rest, ok := cutPrefixFold(line, "Split from:"); ok {
				if parentID := leadingToken(rest); parentID != "" {
					addPart(parentID, it.ID)
				}
			}
		}
	}

	isSplitParent := map[string]bool{}
	var out []Attention
	for _, it := range items {
		if it.Kind == board.KindRedacted || it.Status == board.Done {
			continue
		}
		parts := partsByParent[it.ID]
		if len(parts) == 0 {
			continue
		}
		isSplitParent[it.ID] = true
		allDone := true
		for _, pid := range parts {
			part, ok := byID[pid]
			if !ok || part.Status != board.Done {
				allDone = false
				break
			}
		}
		if !allDone {
			continue
		}
		why := fmt.Sprintf("all %d split parts are Done; parent can be closed", len(parts))
		if len(parts) == 1 {
			why = "its split part is Done; parent can be closed"
		}
		out = append(out, Attention{
			Kind:    KindSplitParent,
			Item:    it.ID,
			Ref:     it.Ref(),
			Title:   clipLine(it.Title, 160),
			Why:     why,
			Command: "hyp board move " + it.ID + " Done",
		})
	}
	return out, isSplitParent
}

// parseSplitInto extracts part IDs from the value of a "Split into:" line. Each entry has
// the shape "<id> (<title>)" (or "<id>" alone) separated by ", ". Titles may hold nested
// parentheses or commas; if a clipped title leaves parentheses unbalanced, known board IDs
// on the line are still recovered.
func parseSplitInto(rest string, byID map[string]board.Item) []string {
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	depth := 0
	start := 0
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				add(leadingToken(rest[start:i]))
				start = i + 1
			}
		}
	}
	add(leadingToken(rest[start:]))
	if depth != 0 {
		for _, tok := range strings.FieldsFunc(rest, func(r rune) bool {
			return r == ' ' || r == '\t' || r == ',' || r == '(' || r == ')'
		}) {
			if _, ok := byID[tok]; ok {
				add(tok)
			}
		}
	}
	return out
}

func leadingToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if i := strings.IndexAny(s, " \t(,"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return "", false
	}
	return s[len(prefix):], true
}

func incompleteInboxAttention(items []board.Item, skip map[string]bool) []Attention {
	var out []Attention
	for _, it := range items {
		if it.Status != board.Inbox || it.Kind == board.KindRedacted || skip[it.ID] {
			continue
		}
		spec, _, err := lane.ParseSpec(it.Body)
		if err != nil {
			out = append(out, Attention{
				Kind:  KindInboxIncomplete,
				Item:  it.ID,
				Ref:   it.Ref(),
				Title: clipLine(it.Title, 160),
				Why:   "Inbox, unreadable hyperion block: " + clipLine(err.Error(), 120),
			})
			continue
		}
		missing := lane.ReadyContractMissing(spec, it.Size)
		if len(missing) == 0 {
			continue
		}
		why := "Inbox, missing Ready contract fields: " + strings.Join(missing, ", ")
		if len(missing) == 1 {
			why = "Inbox, missing Ready contract field: " + missing[0]
		}
		out = append(out, Attention{
			Kind:    KindInboxIncomplete,
			Item:    it.ID,
			Ref:     it.Ref(),
			Title:   clipLine(it.Title, 160),
			Why:     why,
			Missing: missing,
		})
	}
	return out
}

func itemLabel(it board.Item) string {
	if ref := it.Ref(); ref != "" {
		return ref
	}
	return it.ID
}

func clipLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if max <= 0 || len(runes) <= max {
		return s
	}
	if max <= 3 {
		return string(runes[:max])
	}
	return string(runes[:max-3]) + "..."
}
