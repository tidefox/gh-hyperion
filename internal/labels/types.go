// Package labels parses reviewed GitHub label taxonomy files, computes sync plans
// against live repository labels, and applies changes through the GitHub REST API.
package labels

import (
	"fmt"
	"strings"
)

// Label is one repository label as GitHub represents it.
type Label struct {
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description"`
}

// Spec is one desired label entry from the reviewed YAML file.
type Spec struct {
	Name        string
	Color       string // lowercase 6-digit hex without leading '#'
	Description string
	From        string // optional rename source label name
}

// Action is what hyp labels sync plans for one label.
type Action string

const (
	ActionCreate    Action = "CREATE"
	ActionEdit      Action = "EDIT"
	ActionRename    Action = "RENAME"
	ActionOK        Action = "OK"
	ActionUnmanaged Action = "UNMANAGED"
	ActionPrune     Action = "PRUNE"
	ActionConflict  Action = "CONFLICT"
)

// Step is one planned action for a single label.
type Step struct {
	Action  Action
	Name    string // target name, or remote name for UNMANAGED/PRUNE
	From    string // remote source name for RENAME/CONFLICT, or current remote name for EDIT
	Current *Label // existing remote label, if any
	Desired *Spec  // desired label spec, if any
	Detail  string // human-readable diff or conflict explanation
}

// Line renders the single plan line for this step.
func (s Step) Line() string {
	switch s.Action {
	case ActionCreate:
		if s.Desired != nil {
			if s.Desired.Description != "" {
				return fmt.Sprintf("CREATE %s (#%s %q)", s.Name, s.Desired.Color, s.Desired.Description)
			}
			return fmt.Sprintf("CREATE %s (#%s)", s.Name, s.Desired.Color)
		}
		return "CREATE " + s.Name
	case ActionEdit:
		if s.Detail != "" {
			return fmt.Sprintf("EDIT %s (%s)", s.Name, s.Detail)
		}
		return "EDIT " + s.Name
	case ActionRename:
		if s.Detail != "" {
			return fmt.Sprintf("RENAME %s -> %s (%s)", s.From, s.Name, s.Detail)
		}
		return fmt.Sprintf("RENAME %s -> %s", s.From, s.Name)
	case ActionOK:
		return "OK " + s.Name
	case ActionUnmanaged:
		return "UNMANAGED " + s.Name
	case ActionPrune:
		return "PRUNE " + s.Name
	case ActionConflict:
		return fmt.Sprintf("CONFLICT %s -> %s: %s", s.From, s.Name, s.Detail)
	default:
		return string(s.Action) + " " + s.Name
	}
}

// Plan is the ordered list of steps comparing a label file against live GitHub labels.
type Plan struct {
	Steps []Step
}

// HasConflicts reports whether any step is a CONFLICT.
func (p Plan) HasConflicts() bool {
	for _, s := range p.Steps {
		if s.Action == ActionConflict {
			return true
		}
	}
	return false
}

// NeedsAttention reports whether --check must exit non-zero: any CREATE, EDIT, RENAME,
// PRUNE or CONFLICT. UNMANAGED and OK do not trigger a failure.
func (p Plan) NeedsAttention() bool {
	for _, s := range p.Steps {
		switch s.Action {
		case ActionCreate, ActionEdit, ActionRename, ActionPrune, ActionConflict:
			return true
		}
	}
	return false
}

// HasWrites reports whether applying the plan would mutate GitHub.
func (p Plan) HasWrites() bool {
	for _, s := range p.Steps {
		switch s.Action {
		case ActionCreate, ActionEdit, ActionRename, ActionPrune:
			return true
		}
	}
	return false
}

// Lines returns the formatted plan line for each step.
func (p Plan) Lines() []string {
	out := make([]string, len(p.Steps))
	for i, s := range p.Steps {
		out[i] = s.Line()
	}
	return out
}

// normalizeColor validates and normalizes a 6-digit hex label color (optional leading '#')
// to lowercase hex without '#'.
func normalizeColor(raw string) (string, error) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(s) != 6 {
		return "", fmt.Errorf("color %q must be 6 hex digits (with or without #)", raw)
	}
	var b strings.Builder
	b.Grow(6)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
			b.WriteByte(c)
		case c >= 'A' && c <= 'F':
			b.WriteByte(c + ('a' - 'A'))
		default:
			return "", fmt.Errorf("color %q must be 6 hex digits (with or without #)", raw)
		}
	}
	return b.String(), nil
}
