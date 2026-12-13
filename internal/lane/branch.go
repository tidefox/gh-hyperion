package lane

import (
	"fmt"
	"strings"
)

// BranchPR is what branch cleanup needs from the lane's pull request.
type BranchPR struct {
	Number int
	State  string // "open", "closed", "merged" (case-insensitive)
	Head   string // head commit SHA
}

// BranchCheck holds the facts used to decide whether a lane's local branch may be deleted
// when the lane finishes.
type BranchCheck struct {
	Base     string
	Exists   bool
	Tip      string
	TipErr   error
	Ahead    int
	AheadErr error
	PRNumber int
	PR       *BranchPR
	PRErr    error
}

// BranchDecision says whether to delete a lane's local branch, and why.
type BranchDecision struct {
	Delete bool
	Gone   bool   // the local branch did not exist
	Reason string // why it is deleted, kept, or gone
}

// DecideBranch decides whether a lane's local branch may be deleted: only when it has no
// commits beyond Base, or when the lane's pull request merged with its head at Tip.
// Anything else is kept with a reason. Never force-deletes.
func DecideBranch(c BranchCheck) BranchDecision {
	if !c.Exists {
		return BranchDecision{Gone: true, Reason: "already gone"}
	}
	if c.AheadErr == nil && c.Ahead == 0 {
		return BranchDecision{Delete: true, Reason: fmt.Sprintf("no commits beyond %s", c.Base)}
	}
	if c.PRNumber == 0 {
		if c.AheadErr != nil {
			return BranchDecision{Reason: fmt.Sprintf("cannot compare to %s (%v) and no pull request recorded", c.Base, c.AheadErr)}
		}
		return BranchDecision{Reason: fmt.Sprintf("%d unmerged %s beyond %s, no pull request recorded", c.Ahead, commitWord(c.Ahead), c.Base)}
	}
	if c.TipErr != nil {
		return BranchDecision{Reason: fmt.Sprintf("cannot read branch tip: %v", c.TipErr)}
	}
	if c.PRErr != nil {
		return BranchDecision{Reason: fmt.Sprintf("pull request #%d could not be read: %v", c.PRNumber, c.PRErr)}
	}
	if c.PR == nil {
		return BranchDecision{Reason: fmt.Sprintf("pull request #%d not found", c.PRNumber)}
	}
	if !strings.EqualFold(c.PR.State, "merged") {
		state := strings.ToLower(strings.TrimSpace(c.PR.State))
		if state == "" {
			state = "in unknown state"
		}
		return BranchDecision{Reason: fmt.Sprintf("pull request #%d is %s, not merged", c.PRNumber, state)}
	}
	if c.Tip == "" || c.PR.Head == "" || !strings.EqualFold(c.PR.Head, c.Tip) {
		return BranchDecision{Reason: fmt.Sprintf("pull request #%d merged at %s, not branch tip %s", c.PRNumber, shortHash(c.PR.Head), shortHash(c.Tip))}
	}
	return BranchDecision{Delete: true, Reason: fmt.Sprintf("pull request #%d merged at tip %s", c.PRNumber, shortHash(c.Tip))}
}

func commitWord(n int) string {
	if n == 1 {
		return "commit"
	}
	return "commits"
}

func shortHash(sha string) string {
	if sha == "" {
		return "unknown"
	}
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
