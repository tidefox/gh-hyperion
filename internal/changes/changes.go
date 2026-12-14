// Package changes is how a conversation changes the board: a change set is a list of acts
// (add, edit, split, block, unblock, promote) in JSON that code checks, shows as a diff, and
// applies only when the operator said yes (docs/plan.md, "The LLM as planner").
//
// A planner agent may propose a change set; it cannot apply one. Build checks the whole set
// against the board as it is now and refuses all of it for any one problem (an unknown item,
// a cycle of blocks, a blocker that is Done, a promotion of a human-gated item), Plan.Diff
// says what would change, and Plan.Apply, deterministic code, makes the writes. The same path
// serves the hand-typed `hyp board edit`, `split`, `block` and `unblock`: each is a set of
// one.
//
// A block is an entry of depends_on in the item's hyperion block (internal/lane), which a
// claim already honours: an item with a blocker that is not Done is skipped.
package changes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	_ "embed"
)

// Schema is the JSON Schema of a Set. A copy lives in schema/board-changes.json, and a test
// keeps the two identical.
//
//go:embed schema.json
var Schema []byte

// The acts of a change set.
const (
	OpAdd     = "add"     // a new draft in Inbox
	OpEdit    = "edit"    // title, body, Priority or Size of an Inbox or Ready item
	OpSplit   = "split"   // new drafts from one item, linked both ways
	OpBlock   = "block"   // item waits on another
	OpUnblock = "unblock" // item stops waiting on another
	OpPromote = "promote" // Inbox to Ready, on the operator's word
)

// Limits on a change set, so one cannot be made to do an unbounded amount of work.
const (
	MaxChanges = 50
	MaxParts   = 8
	MaxSaid    = 500
	maxSet     = 1 << 20
)

// Set is a change set.
type Set struct {
	Changes []Change `json:"changes"`
}

// Part is one new item: of an add, a piece of a split.
type Part struct {
	Key      string `json:"key,omitempty"`
	Title    string `json:"title"`
	Body     string `json:"body,omitempty"`
	Priority string `json:"priority,omitempty"`
	Size     string `json:"size,omitempty"`
}

// Change is one act. Which fields an act takes depends on Op; a field the act does not take
// is an error, not ignored. A pointer is a field the act says: edit leaves the others alone.
type Change struct {
	Op string `json:"op"`
	// Item is the item acted on: an ID, "#12" or "owner/name#12" as `hyp board` reads them,
	// or the key of an item this set adds.
	Item string `json:"item,omitempty"`
	// Key names an item the set adds, so a later act of the set can refer to it.
	Key      string  `json:"key,omitempty"`
	Title    *string `json:"title,omitempty"`
	Body     *string `json:"body,omitempty"`
	Priority *string `json:"priority,omitempty"`
	Size     *string `json:"size,omitempty"`
	// By is the blocker, for block and unblock: named as Item is.
	By string `json:"by,omitempty"`
	// Said is, for promote, the operator's own words that moved the item to Ready.
	Said string `json:"said,omitempty"`
	// Parts are the new items of a split; Close moves the original to Done.
	Parts []Part `json:"parts,omitempty"`
	Close bool   `json:"close,omitempty"`
}

var keyPat = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// fields each act takes, besides op.
var takes = map[string][]string{
	OpAdd:     {"key", "title", "body", "priority", "size"},
	OpEdit:    {"item", "title", "body", "priority", "size"},
	OpSplit:   {"item", "parts", "close"},
	OpBlock:   {"item", "by"},
	OpUnblock: {"item", "by"},
	OpPromote: {"item", "said"},
}

// set lists the fields of c that are present.
func (c Change) set() []string {
	var s []string
	for name, on := range map[string]bool{
		"item": c.Item != "", "key": c.Key != "", "title": c.Title != nil, "body": c.Body != nil,
		"priority": c.Priority != nil, "size": c.Size != nil, "by": c.By != "", "said": c.Said != "",
		"parts": c.Parts != nil, "close": c.Close,
	} {
		if on {
			s = append(s, name)
		}
	}
	return s
}

// Decode reads a change set strictly: one JSON value, no unknown field (a model that adds a
// "status" or "labels" key is told so, not ignored), no trailing text, and each act with the
// fields its kind takes and no others.
func Decode(raw []byte) (Set, error) {
	var s Set
	if len(raw) > maxSet {
		return s, fmt.Errorf("the change set is %d bytes, at most %d", len(raw), maxSet)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Set{}, fmt.Errorf("the change set is not valid: %w (an act has no field the schema lacks, such as labels or status)", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Set{}, errors.New("the change set has text after its JSON value")
	}
	if n := len(s.Changes); n == 0 || n > MaxChanges {
		return Set{}, fmt.Errorf("a change set has 1 to %d changes, this one has %d", MaxChanges, n)
	}
	var bad []string
	for i, c := range s.Changes {
		allowed, ok := takes[c.Op]
		if !ok {
			bad = append(bad, fmt.Sprintf("changes[%d]: unknown op %q (one of add, edit, split, block, unblock, promote)", i, c.Op))
			continue
		}
		for _, f := range c.set() {
			if !contains(allowed, f) {
				bad = append(bad, fmt.Sprintf("changes[%d]: %s takes no %q", i, c.Op, f))
			}
		}
	}
	if len(bad) > 0 {
		return Set{}, &Problems{bad}
	}
	return s, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Problems is every reason a change set was refused.
type Problems struct{ List []string }

func (e *Problems) Error() string {
	shown := e.List
	if len(shown) > 10 {
		shown = shown[:10]
	}
	s := fmt.Sprintf("the change set fails %d checks: %s", len(e.List), strings.Join(shown, "; "))
	if len(e.List) > 10 {
		s += fmt.Sprintf("; and %d more", len(e.List)-10)
	}
	return s
}
