package foreman

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// The agent-context check (ADR 0017) reads the project, not the item, so a refusal holds for
// every claim. It is kept once, in the state directory, until a check passes (ADR 0040).

const contextExt = ".context" // foreman.context

// ContextRecheck is how long a refusal holds claims before the check runs again with the
// default branch unmoved: an approval given after the merge moves nothing.
const ContextRecheck = 10 * time.Minute

// The refusals ContextRefusal.Kind names.
const (
	ContextProvenance = "provenance"
	ContextMismatch   = "base_mismatch"
)

// ContextRefusal is the last agent-context check's refusal.
type ContextRefusal struct {
	Kind      string    `json:"kind"`
	Reason    string    `json:"reason"`         // names the file and the commit
	Head      string    `json:"head,omitempty"` // the default branch's head the check read
	CheckedAt time.Time `json:"checked_at"`
}

// String is the refusal and what makes the file trusted.
func (r ContextRefusal) String() string { return r.Reason + "; " + r.Fix() }

// Fix is what makes the refused file trusted.
func (r ContextRefusal) Fix() string {
	const approved = "a pull request that a code owner other than its author approved"
	if r.Kind == ContextMismatch {
		return "claims pass once project.base holds these files as the default branch does; a change to them reaches the default branch through " + approved
	}
	return "it is trusted through " + approved + ", merged into the default branch (or a commit of it signed by an owner)"
}

// SaveContextRefusal records r for the project.
func SaveContextRefusal(jr *journal.Journal, project string, r ContextRefusal) error {
	p, err := jr.File(project, ForemanItem, contextExt)
	if err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return lanerec.WriteFilePrivate(p, append(data, '\n'))
}

// ReadContextRefusal is the project's recorded refusal, or nil when there is none.
func ReadContextRefusal(jr *journal.Journal, project string) (*ContextRefusal, error) {
	p, err := pausePathReadOnly(jr, project, contextExt)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r ContextRefusal
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return &r, nil
}

// ClearContextRefusal forgets the project's refusal, if there is one.
func ClearContextRefusal(jr *journal.Journal, project string) error {
	_, err := clearStateFile(jr, project, contextExt)
	return err
}
