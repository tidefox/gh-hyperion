// Package planner is the LLM's one job in Hyperion: it proposes how to shape and order the
// work queue, in JSON that code checks (docs/plan.md, "The LLM as planner").
//
// A proposal cannot act. Its schema has no status and no label, so a model has no way to
// ask for a move or a gate change; Validate rejects what the schema cannot (an unknown item,
// a path outside the repository, a dependency cycle, a human-gated item made Ready) and
// rejects the whole proposal, not the part that is wrong; Apply, deterministic code, makes
// the writes. When the planner is down, over budget, too slow or wrong, Fallback orders the
// queue by priority and age and the reason is journaled.
package planner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	_ "embed"
)

// Schema is the JSON Schema of a Proposal, as handed to `claude -p --json-schema`. A copy
// lives in schema/planner.json, and a test keeps the two identical.
//
//go:embed schema.json
var Schema []byte

// Proposal is what the planner returns. Item IDs are the board's.
type Proposal struct {
	Order     []string      `json:"order"`
	Items     []ItemShape   `json:"items"`
	Splits    []SplitIdea   `json:"splits"`
	Questions []QuestionFor `json:"questions"`
}

// ItemShape is the planner's reading of one item.
type ItemShape struct {
	ID            string   `json:"id"`
	Size          string   `json:"size"`
	Type          string   `json:"type"`
	Paths         []string `json:"paths"`
	DoneWhen      string   `json:"done_when"`
	DependsOn     []string `json:"depends_on"`
	ConflictsWith []string `json:"conflicts_with"`
	ModelClass    string   `json:"model_class,omitempty"`
}

// SplitIdea says an item is too big, and how it could be cut.
type SplitIdea struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
	Parts  []Part `json:"parts"`
}

// Part is one piece of a proposed split.
type Part struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

// QuestionFor says an item is too unclear to shape until a person answers.
type QuestionFor struct {
	ID       string `json:"id"`
	Question string `json:"question"`
}

// maxProposal bounds what is read from a model: far more than any queue needs.
const maxProposal = 1 << 20

// Decode reads a proposal strictly: one JSON value, no unknown field (a model that adds a
// "labels" or a "status" key is told so, not ignored), no trailing text.
func Decode(raw []byte) (Proposal, error) {
	var p Proposal
	if len(raw) > maxProposal {
		return p, fmt.Errorf("the proposal is %d bytes, at most %d", len(raw), maxProposal)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return Proposal{}, fmt.Errorf("the proposal is not valid: %w (a plan may not carry fields the schema lacks, such as labels or status)", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Proposal{}, errors.New("the proposal has text after its JSON value")
	}
	return p, nil
}
