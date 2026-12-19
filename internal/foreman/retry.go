package foreman

import (
	"fmt"
	"regexp"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// MaxWakes is how many times the foreman wakes a lane for one kind of failure before it asks
// the human (docs/plan.md, "Agents never wait", rule 4).
const MaxWakes = 2

// The failure kinds the foreman names beside watch's. A kind is a short word that says what
// went wrong, so the budget can count one kind apart from another.
const (
	KindVerifyFailed     = "verify_failed"         // the Stop hook gave up: the lane's own checks never passed
	KindChoked           = "choked"                // heartbeat and screen both frozen
	KindPermissionPrompt = "permission_prompt"     // the harness waits for a human's yes
	KindGate             = "gate"                  // CI is green and a human gate holds the item
	KindPushFailed       = "push_failed"           // hyp push failed twice
	KindPrePRFailed      = lanerec.KindPrePRFailed // commands.pre_pr failed in hyp push: the lane can fix it
	KindRuling           = "ruling"                // an open question waiting on the operator's decision (ADR 0020)
)

// Wakeable lists the kinds for which a wake can help: the agent can fix a failing check, a
// conflict, its own verify, a failing pre_pr, or a stall. Any other kind goes straight to the human, and so
// does one nobody has listed: the budget is a list of what to try, not of what to skip.
var wakeable = map[string]bool{
	watch.KindCIFailed: true, watch.KindConflict: true, KindVerifyFailed: true, KindPrePRFailed: true, KindChoked: true,
}

// IsWakeable says whether a wake is ever worth sending for this kind.
func IsWakeable(kind string) bool { return wakeable[kind] }

var kindPat = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// ValidKind checks a failure kind's form. A usage-limit park is a lane state, never a
// failure kind (ADR 0013).
func ValidKind(kind string) error {
	if kind == lanerec.KindParked {
		return fmt.Errorf("failure kind %q is a lane state, not a failure kind", kind)
	}
	if !kindPat.MatchString(kind) {
		return fmt.Errorf("failure kind %q must be a lowercase word (letters, digits, '_')", kind)
	}
	return nil
}

// The two answers.
const (
	Wake     = "wake"
	NeedsYou = "needs-you"
)

// Decision is the answer to "may the foreman wake this lane again for this failure?".
type Decision struct {
	Action string `json:"decision"` // wake or needs-you
	Kind   string `json:"kind"`
	Wakes  int    `json:"wakes"`  // sent so far for this kind, since the lane was claimed
	Budget int    `json:"budget"` // MaxWakes
	Reason string `json:"reason"`
}

// sinceHandback is the entries since the latest of the lane's latest claim, its latest
// move to Needs you, and its latest model-class escalation: a human who hands an item back,
// or an escalation to a higher model class, starts with a fresh wake budget.
func sinceHandback(entries []journal.Entry) []journal.Entry {
	start := LastClaim(entries)
	for i := len(entries) - 1; i > start; i-- {
		if entries[i].Kind == lanerec.KindNeedsYou || entries[i].Kind == lanerec.KindEscalate {
			start = i
			break
		}
	}
	return entries[start+1:]
}

// Decide counts the wakes already sent for kind in this run of the lane (the entries since
// its latest claim or latest Needs you, so a lane claimed again, or handed back by a human,
// starts with a full budget) and answers: wake while
// fewer than MaxWakes were sent and the kind is one a wake can help, needs-you otherwise. It
// reads the journal and nothing else, so asking twice gives the same answer.
func Decide(entries []journal.Entry, kind string) (Decision, error) {
	if err := ValidKind(kind); err != nil {
		return Decision{}, err
	}
	d := Decision{Kind: kind, Budget: MaxWakes}
	var claimed time.Time
	if i := LastClaim(entries); i >= 0 {
		claimed = entries[i].Time
	}
	for _, e := range sinceHandback(entries) {
		if e.Kind != lanerec.KindWake || str(e, "failure_kind") != kind {
			continue
		}
		// A stall named in the moments after a claim was the first harness starting, not a
		// failure (see ClaimGrace): that wake was spent in error, and is not counted.
		if kind == KindChoked && !claimed.IsZero() && e.Time.Sub(claimed) < ClaimGrace {
			continue
		}
		d.Wakes++
	}
	switch {
	case !wakeable[kind]:
		d.Action, d.Reason = NeedsYou, fmt.Sprintf("%s is not a failure a wake can fix", kind)
	case d.Wakes >= MaxWakes:
		d.Action, d.Reason = NeedsYou, fmt.Sprintf("%d of %d wakes for %s are used", d.Wakes, MaxWakes, kind)
	default:
		d.Action, d.Reason = Wake, fmt.Sprintf("wake %d of %d for %s", d.Wakes+1, MaxWakes, kind)
	}
	return d, nil
}

// RecordWake appends the wake Decide allowed, and refuses one it did not: a wake is never
// sent without its line in the journal, nor over the budget.
func RecordWake(jr *journal.Journal, project, item, kind, reason string) (Decision, error) {
	entries, err := jr.Read(project, item)
	if err != nil {
		return Decision{}, err
	}
	d, err := Decide(entries, kind)
	if err != nil {
		return Decision{}, err
	}
	if d.Action != Wake {
		return d, fmt.Errorf("no wake for %s: %s", kind, d.Reason)
	}
	if _, err := jr.Append(project, item, lanerec.KindWake, map[string]any{"failure_kind": kind, "n": d.Wakes + 1, "reason": reason}); err != nil {
		return Decision{}, err
	}
	d.Wakes++
	return d, nil
}
