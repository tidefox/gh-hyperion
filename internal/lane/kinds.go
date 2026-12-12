package lane

// The journal entry kinds lanes write (docs/plan.md, "Memory"). The brief reads them back.
const (
	KindClaim        = "claim"         // a lane was claimed: worktree, branch, session, harness
	KindClaimAborted = "claim_aborted" // a claim failed after it began, and its worktree was taken back
	KindVerifyFailed = "verify_failed" // the Stop hook ran the verify command and it failed: try, output
	KindVerifyPassed = "verify_passed" // ...and it passed
	KindFailure      = "failure"       // a try budget ran out: reason, output
	KindWake         = "wake"          // the foreman woke the lane: reason
	KindClose        = "close"         // `lane done` finished: the lane is free
)

// isFailure says whether an entry of this kind records something that went wrong, for the
// brief's "last failure". The foreman adds its own kinds, which end in "_failed" or are one
// of the words below.
func isFailure(kind string) bool {
	switch kind {
	case KindFailure, "timeout", "choked", "killed":
		return true
	}
	return len(kind) > 7 && kind[len(kind)-7:] == "_failed"
}

// MaxVerifyTries is how many times the Stop hook runs the verify command before a turn
// ends as failed.
const MaxVerifyTries = 2
