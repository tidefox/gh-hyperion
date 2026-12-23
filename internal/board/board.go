// Package board is the work board: a Tracker that holds the backlog as draft items, and its
// GitHub Projects (v2) implementation (docs/plan.md, "The board").
//
// The tracker is the only thing here that knows where work is kept. Everything above it
// speaks Item and the six statuses.
package board

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The statuses an item moves through, in board order. A project's Status field must offer
// exactly these options (the order there is the project's own).
const (
	Inbox      = "Inbox"
	Ready      = "Ready"
	InProgress = "In progress"
	InReview   = "In review"
	NeedsYou   = "Needs you"
	Done       = "Done"
)

// Statuses lists every status, in board order.
var Statuses = []string{Inbox, Ready, InProgress, InReview, NeedsYou, Done}

// ParseStatus returns the status s names, ignoring case and treating '-' and '_' as spaces,
// so "in-progress" and "NEEDS YOU" work from a shell.
func ParseStatus(s string) (string, error) {
	norm := strings.Join(strings.Fields(strings.NewReplacer("-", " ", "_", " ").Replace(strings.ToLower(s))), " ")
	for _, st := range Statuses {
		if strings.ToLower(st) == norm {
			return st, nil
		}
	}
	return "", fmt.Errorf("unknown status %q (one of: %s)", s, strings.Join(Statuses, ", "))
}

// Item kinds.
const (
	KindDraft       = "draft"
	KindIssue       = "issue"
	KindPullRequest = "pull_request"
	KindRedacted    = "redacted" // an item the token may not see
)

// Item is one entry on the board. Fields the board does not have, or the item has not set,
// are empty.
type Item struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Body     string `json:"body,omitempty"`
	Status   string `json:"status"`
	Priority string `json:"priority"`
	Size     string `json:"size"`
	Lane     string `json:"lane"`
	Tier     string `json:"tier,omitempty"`
	Repo     string `json:"repo,omitempty"`   // "owner/name", for an issue or pull request
	Number   int    `json:"number,omitempty"` // its number there
	URL      string `json:"url,omitempty"`
	// Author is the login of the actor who created the draft, issue or pull request, as
	// GraphQL gives it (a bot login has no "[bot]" suffix; AuthorIsBot marks a Bot).
	Author      string `json:"author,omitempty"`
	AuthorIsBot bool   `json:"author_is_bot,omitempty"`
	// Created is when the item was added to the board, RFC 3339 in UTC. Claim order uses it
	// as the item's age.
	Created string `json:"created,omitempty"`
	// Updated is when the board item last changed (a field write does that), RFC 3339.
	Updated string `json:"updated,omitempty"`
	// Labels are an issue's or pull request's labels. A draft has none: GitHub holds labels
	// on issues only.
	Labels []string `json:"labels,omitempty"`
	// ContentID is the node ID of the draft or issue behind the item, which is what
	// editing its body takes; the item's own ID is the board's.
	ContentID string `json:"content_id,omitempty"`
}

// Ref is how an issue or pull request is named in text: "owner/name#12", or "" for a draft.
func (i Item) Ref() string {
	if i.Number == 0 {
		return ""
	}
	return i.Repo + "#" + strconv.Itoa(i.Number)
}

// Tracker is a board of work. Every method that takes an item takes a reference as Find reads
// it. Implementations return the item as it is after the act; callers should trust that
// returned value (or local authoritative state) rather than assuming an immediate List
// reflects a write from moments ago, as GitHub Projects reads can lag a few seconds behind a
// write.
type Tracker interface {
	// List returns the items, in board order, with the given status, or all of them if
	// status is empty. Results may lag recent writes by a few seconds.
	List(ctx context.Context, status string) ([]Item, error)
	// Add puts a new draft item on the board, with status Inbox.
	Add(ctx context.Context, title, body string) (Item, error)
	// Move sets an item's status.
	Move(ctx context.Context, item, status string) (Item, error)
	// Convert turns a draft into an issue in repo ("owner/name"), as a lane claims it. The
	// item keeps its place and fields on the board.
	Convert(ctx context.Context, item, repo string) (Item, error)
	// SetLane writes the item's Lane field, or clears it when lane is empty. A set Lane
	// is what marks an item as running in a lane. The project must have a Lane field.
	SetLane(ctx context.Context, item, lane string) (Item, error)
	// HasLane reports whether the board has a Lane field SetLane can write, so a claim can
	// refuse before it changes anything.
	HasLane() bool
	// SetSize writes the item's Size field, as the project holds it: a single-select option
	// (matched without regard to case) or text. The project must have such a field.
	SetSize(ctx context.Context, item, size string) (Item, error)
	// Sizes lists the values SetSize takes: a single select's options, DefaultSizes for a
	// text field, nil when the project has no Size field to write.
	Sizes() []string
	// SetPriority writes the item's Priority field, as the project holds it: a single-select
	// option (matched without regard to case), text or a number. The project must have one.
	SetPriority(ctx context.Context, item, priority string) (Item, error)
	// Priorities lists the values SetPriority takes: a single select's options, nil for a
	// text or number field (any value goes) and when the project has no Priority field.
	Priorities() []string
	// HasPriority reports whether the board has a Priority field SetPriority can write.
	HasPriority() bool
	// SetTier writes the item's Tier single-select field (matched without regard to case),
	// or clears it when tier is empty. The project must have a single-select Tier field.
	SetTier(ctx context.Context, item, tier string) (Item, error)
	// HasTier reports whether the board has a single-select Tier field SetTier can write.
	HasTier() bool
	// SetTitle replaces the title of a draft or an issue and returns the item with it.
	SetTitle(ctx context.Context, item, title string) (Item, error)
	// SetBody replaces the body of a draft or an issue and returns the item with it. The
	// whole body is written: a caller edits the text it read and sends it back.
	SetBody(ctx context.Context, item, body string) (Item, error)
	// Reorder moves the items, by board item ID, to follow one another in this order, the
	// first to the top of the project. Items not named keep their relative places.
	Reorder(ctx context.Context, ids []string) error
}

// DefaultSizes are the sizes a text Size field is offered, smallest first.
var DefaultSizes = []string{"XS", "S", "M", "L", "XL"}

// Review tiers recorded on an item's Tier field, lightest first. They are derived in code from
// class, size and CODEOWNERS (lane.Tier, docs/adr/0023-prove-a-lane-by-tier.md).
const (
	TierS = "S"
	TierM = "M"
	TierL = "L"
)

// Tiers lists the options Setup creates for the Tier single-select field.
var Tiers = []string{TierS, TierM, TierL}

// MaxBody is GitHub's limit on the body of an issue, and so of a draft.
const MaxBody = 65536

// MaxTitle is GitHub's limit on the title of an issue, and so of a draft.
const MaxTitle = 256

// minPrefix is the shortest abbreviation of an item ID Find accepts; node IDs share their
// first characters, so a shorter one would be a coincidence.
const minPrefix = 8

var refPat = regexp.MustCompile(`^(?:([A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+))?#([1-9][0-9]*)$`)

// Find returns the one item that ref names among items. A reference is an item ID, a unique
// prefix of one (at least 8 characters), "#12" or "owner/name#12" for an issue or pull
// request on the board. Anything that names no item or several is an error that says so.
func Find(items []Item, ref string) (Item, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Item{}, fmt.Errorf("no item given")
	}
	var found []Item
	for _, it := range items {
		if it.ID == ref {
			return it, nil
		}
	}
	if m := refPat.FindStringSubmatch(ref); m != nil {
		n, _ := strconv.Atoi(m[2])
		for _, it := range items {
			if it.Number == n && (m[1] == "" || strings.EqualFold(it.Repo, m[1])) {
				found = append(found, it)
			}
		}
	} else if len(ref) >= minPrefix {
		for _, it := range items {
			if strings.HasPrefix(it.ID, ref) {
				found = append(found, it)
			}
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return Item{}, fmt.Errorf("no item %q on the board (use an ID from `board list`, or owner/name#N)", ref)
	}
	var names []string
	for _, it := range found {
		names = append(names, fmt.Sprintf("%s (%s)", it.ID, oneLine(it.Title)))
	}
	return Item{}, fmt.Errorf("item %q is ambiguous: %s", ref, strings.Join(names, ", "))
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Spec is a board named as the adapter's project.board does: owner and project number.
type Spec struct {
	Owner  string
	Number int
}

func (s Spec) String() string { return s.Owner + "/" + strconv.Itoa(s.Number) }

// ParseSpec reads "owner/3".
func ParseSpec(s string) (Spec, error) {
	owner, num, ok := strings.Cut(s, "/")
	n, err := strconv.Atoi(num)
	if !ok || owner == "" || err != nil || n < 1 || strings.Contains(num, "/") {
		return Spec{}, fmt.Errorf("board %q must look like owner/3 (owner, '/', project number)", s)
	}
	return Spec{Owner: owner, Number: n}, nil
}
