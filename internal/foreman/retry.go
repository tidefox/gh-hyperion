package foreman

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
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
	watch.KindCIFailed: true, watch.KindConflict: true, KindVerifyFailed: true, KindPrePRFailed: true, KindChoked: true, KindReviewerBlocked: true,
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
	// before is the signature of the failure the latest wake answered; after is the one that
	// came back since. Both are empty when the journal holds no log to compare.
	var before, after string
	// A failed rebase's text is the same for any later conflict in the same files, so a
	// conflict is also told apart by the base commit it was onto: beforeBase and afterBase
	// go with before and after. pushed says a push followed the latest wake, and
	// afterPushed that it came before the failure did.
	var beforeBase, afterBase string
	var pushed, afterPushed bool
	for _, e := range sinceHandback(entries) {
		if sig, ok := failureSignature(e, kind); ok {
			after, afterBase, afterPushed = sig, str(e, "onto"), pushed
			continue
		}
		if e.Kind == lanerec.KindPush || e.Kind == lanerec.KindRebase {
			pushed = true
			continue
		}
		if e.Kind != lanerec.KindWake || str(e, "failure_kind") != kind {
			continue
		}
		// A stall named in the moments after a claim was the first harness starting, not a
		// failure (see ClaimGrace): that wake was spent in error, and is not counted.
		if kind == KindChoked && !claimed.IsZero() && e.Time.Sub(claimed) < ClaimGrace {
			continue
		}
		d.Wakes++
		before, after = after, ""
		beforeBase, afterBase = afterBase, ""
		pushed, afterPushed = false, false
	}
	// The lane pushed, and the conflict that came back is with a base it had not met: the
	// earlier one was answered.
	newConflict := kind == watch.KindConflict && afterPushed &&
		beforeBase != "" && afterBase != "" && beforeBase != afterBase
	switch {
	case !wakeable[kind]:
		d.Action, d.Reason = NeedsYou, fmt.Sprintf("%s is not a failure a wake can fix", kind)
	case before != "" && before == after && !newConflict:
		// The wake changed nothing the log shows: a third try would fail the same way.
		d.Action, d.Reason = NeedsYou, "same failure twice"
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

// signatureLines is how many of the last lines of a failure's text its signature reads: the
// end of a log is where the cause is, and the start is the part that varies most.
const signatureLines = 20

// The parts of a log that differ between two runs of the same failure.
var (
	ansiPat    = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	timestamp  = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?`)
	clockTime  = regexp.MustCompile(`\b\d{1,2}:\d{2}:\d{2}(?:[.,]\d+)?\b`)
	duration   = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:ms|s)\b`)
	tempPath   = regexp.MustCompile(`(?:/private)?/(?:tmp|var/tmp|var/folders)(?:/[^\s"'` + "`" + `:)\]]*)?|/home/runner/work/_temp(?:/[^\s"'` + "`" + `:)\]]*)?`)
	hexWord    = regexp.MustCompile(`\b[0-9a-f]{7,64}\b`)
	hexAddress = regexp.MustCompile(`\b0x[0-9a-f]{6,16}\b`)
	blankRuns  = regexp.MustCompile(`[ \t]+`)
)

// normalizeLog strips what differs between two runs of one failure: colour codes, dates and
// times, durations, commit SHAs and addresses, and the paths of temp directories. A word of
// hex is a SHA only when it holds a digit and a letter, so "defaced", "decade" and a long
// number stay as written. Case
// and line numbers are kept: another test or another line is another failure.
func normalizeLog(s string) string {
	s = ansiPat.ReplaceAllString(s, "")
	s = timestamp.ReplaceAllString(s, "<time>")
	s = clockTime.ReplaceAllString(s, "<time>")
	s = tempPath.ReplaceAllString(s, "<tmp>")
	s = hexAddress.ReplaceAllString(s, "<addr>")
	s = hexWord.ReplaceAllStringFunc(s, func(w string) string {
		if strings.ContainsAny(w, "0123456789") && strings.ContainsAny(w, "abcdef") {
			return "<sha>"
		}
		return w
	})
	s = duration.ReplaceAllString(s, "<dur>")
	return s
}

// Signature says which failure this was: a hash of the kind and the end of the log, with
// what changes from run to run taken out (normalizeLog). It is empty when the log is empty,
// since two failures with nothing to read are not known to be one.
func Signature(kind, log string) string {
	var lines []string
	for _, l := range strings.Split(normalizeLog(log), "\n") {
		if l = strings.TrimSpace(blankRuns.ReplaceAllString(l, " ")); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	if len(lines) > signatureLines {
		lines = lines[len(lines)-signatureLines:]
	}
	sum := sha256.Sum256([]byte(kind + "\n" + strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// failureSignature reads a journal entry as a failure of kind and gives its signature. The
// entries that carry what failed are the foreman's "failure" and a failed rebase (both name
// their kind in failure_kind) and the entries whose own kind is the failure kind, the Stop
// hook's verify_failed and hyp push's pre_pr_failed. ok is false for any other entry, and
// the signature is empty for a failure that kept no text.
func failureSignature(e journal.Entry, kind string) (sig string, ok bool) {
	switch {
	case (e.Kind == lanerec.KindFailure || e.Kind == lanerec.KindRebaseFailed) && str(e, "failure_kind") == kind:
	case (e.Kind == lanerec.KindVerifyFailed || e.Kind == lanerec.KindPrePRFailed) && e.Kind == kind:
	default:
		return "", false
	}
	return Signature(kind, str(e, "output")+"\n"+str(e, "log")), true
}
