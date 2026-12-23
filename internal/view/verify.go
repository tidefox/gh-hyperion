package view

import (
	"regexp"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// verifyRun is what a stream says of the full verify: a Bash call of the project's verify
// command, or the lane's Stop hook, which runs that command when a turn ends.
type verifyRun struct {
	running map[string]time.Time // the start of each run with no end yet, by call or hook ID
	took    time.Duration        // of the latest run that passed
	ended   time.Time            // when that one ended
}

func (r *verifyRun) start(id string, at time.Time) {
	if r.running == nil {
		r.running = map[string]time.Time{}
	}
	r.running[id] = at
}

// end ends a run. Only the latest that passed is measured: a failed or refused one may have
// stopped anywhere, so its time says nothing of a whole run's.
func (r *verifyRun) end(id string, at time.Time, passed bool) {
	start, ok := r.running[id]
	if !ok {
		return
	}
	delete(r.running, id)
	if passed && at.After(start) && at.After(r.ended) {
		r.took, r.ended = at.Sub(start), at
	}
}

// since is when the latest run still going started; zero when none is.
func (r verifyRun) since() time.Time {
	var out time.Time
	for _, at := range r.running {
		if at.After(out) {
			out = at
		}
	}
	return out
}

// Verifying says whether the stream shows a full verify that has started and not ended: a call
// of the verify command, or the lane's Stop hook.
func (f StreamFacts) Verifying() bool { return !f.verify.since().IsZero() }

// RunsVerify says whether a command line runs the whole verify command: as written, alone or
// between other commands, its output piped or redirected. One with more arguments is another
// command.
func RunsVerify(command, verify string) bool {
	verify = strings.TrimSpace(verify)
	if verify == "" {
		return false
	}
	for rest := command; ; {
		before, after, ok := strings.Cut(rest, verify)
		if !ok {
			return false
		}
		before, after = strings.TrimSpace(before), strings.TrimSpace(after)
		starts := before == "" || strings.HasSuffix(before, "&&") || strings.HasSuffix(before, ";") || strings.HasSuffix(before, "(")
		ends := after == "" || strings.ContainsAny(after[:1], "&|;)>") || strings.HasPrefix(after, "2>")
		if starts && ends {
			return true
		}
		rest = after
	}
}

// verifyCheck is a check that says the full verify passes and nothing else. One that only
// mentions verify, or asks for more besides, is not proved by a pass.
var verifyCheck = regexp.MustCompile(`(?i)^(the )?(full )?(hyp )?verify( command)? (passes|is green)$`)

// aboutVerify says whether a check is met by a passing verify: verifyCheck, or the verify
// command itself followed by "passes".
func aboutVerify(text, verify string) bool {
	text = strings.TrimSuffix(strings.TrimSpace(strings.ReplaceAll(text, "`", "")), ".")
	verify = strings.TrimSpace(strings.ReplaceAll(verify, "`", ""))
	return verifyCheck.MatchString(text) || verify != "" && text == verify+" passes"
}

// checks are the item's checks. A Done item has met them all. Before that the state directory
// proves only the verify command's result, so every other check is open.
func (b builder) checks(it Item) []Check {
	if it.Contract == nil {
		return nil
	}
	texts := it.Contract.Acceptance
	if len(texts) == 0 && it.Contract.DoneWhen != "" {
		texts = []string{it.Contract.DoneWhen}
	}
	var out []Check
	for _, text := range texts {
		c := Check{Text: text, State: CheckOpen}
		switch {
		case it.Status == board.Done:
			c.State = CheckMet
		case aboutVerify(text, b.o.Verify):
			c.State = b.verifyState(it)
		}
		out = append(out, c)
	}
	return out
}

// verifyState is the state of a check that the full verify passes, in the item's open run.
func (b builder) verifyState(it Item) string {
	entries, err := b.journals().Read(b.o.Project, it.ID)
	if err != nil || foreman.LastClaim(entries) < 0 {
		return CheckOpen // proof or the lane reports a journal that cannot be read
	}
	state := CheckOpen
	var ended time.Time // the last entry that no verify outlives
	for _, e := range foreman.Run(entries) {
		switch e.Kind {
		case lanerec.KindClose, lanerec.KindClaimAborted:
			return CheckOpen // the run is over, and the next one starts from nothing
		case lanerec.KindVerifyPassed:
			state = CheckMet
		case lanerec.KindVerifyFailed:
			state = CheckOpen
		case lanerec.KindFailure, lanerec.KindNeedsYou, lanerec.KindParked:
		default:
			continue
		}
		ended = e.Time
	}
	// A turn that was killed leaves its call without an end in the stream; the journal then
	// says how the turn ended.
	if t := it.Telemetry; t != nil && t.verify.since().After(ended) {
		return CheckNow
	}
	return state
}
