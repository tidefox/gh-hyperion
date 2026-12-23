package foreman

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// What a lane is doing, seen from outside (docs/plan.md, "Agents never wait", rule 3).
const (
	StateWorking          = "working"           // a recent heartbeat, or a screen that is still changing
	StateTurnEnded        = "turn-ended"        // the Stop hook ran, or a hookless harness sits still at its idle prompt with a clean worktree
	StateChoked           = "choked"            // heartbeat silent and screen frozen for the whole window
	StatePermissionPrompt = "permission-prompt" // the harness waits for a human's yes
	StateParked           = "parked"            // the lane hit a harness usage limit and waits for the reset
	StateHeld             = "held"              // the operator paused the lane (hyp lane hold): nothing here wakes or judges it
	StateOperator         = "operator"          // an operator-run lane: the operator's own session works it, with no pane or hooks to judge
	StateStale            = "stale"             // pane is gone, or no sign of life (heartbeat or screen sample) within the frozen window
)

// The states of a lane's terminal, as ChokeInput.Pane and `hyp choke --pane` take them.
const (
	PaneAlive   = "alive"   // the pane exists and its program runs
	PaneExited  = "exited"  // the pane exists but the harness has ended
	PaneMissing = "missing" // there is no pane for the lane
)

// DefaultFrozen is how long a lane's heartbeat and screen may both stay still before it counts
// as choked. A long tool call keeps a spinner moving, and a hook beats on every tool, so a
// quarter of an hour of nothing at all is a stall, not thought.
const DefaultFrozen = 10 * time.Minute

// promptStill is how long a screen that looks like a permission prompt must stay unchanged
// before it counts, for harnesses that send no Notification: the words alone could be
// something the agent printed.
const promptStill = 20 * time.Second

// idleStill is how long a hookless harness's idle input prompt must stay unchanged before
// the turn counts as ended: brief idle frames during startup or right after a wake do not.
const idleStill = 30 * time.Second

// Screen is the hash of the lane's pane, and since when it has not changed.
type Screen struct {
	Hash  string    `json:"hash"`
	Since time.Time `json:"since"`
	Seen  time.Time `json:"seen"` // the last time it was looked at
}

// HashScreen is the hash of a pane's text, ignoring trailing spaces and blank lines, which
// a terminal may redraw without anything having happened.
func HashScreen(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t\r")
	}
	sum := sha256.Sum256([]byte(strings.TrimRight(strings.Join(lines, "\n"), "\n")))
	return hex.EncodeToString(sum[:])
}

// ReadScreen reads the latest screen observation from path without modifying it.
// Returns a zero Screen and nil error when the file does not exist or cannot be parsed.
func ReadScreen(path string) (Screen, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Screen{}, nil
	}
	if err != nil {
		return Screen{}, err
	}
	var s Screen
	if json.Unmarshal(b, &s) != nil || s.Hash == "" {
		return Screen{}, nil
	}
	return s, nil
}

// ObserveScreen records that the pane has hash now, in the file at path, and returns what is
// known: the same hash as last time keeps its Since, a new one starts it again. The file is
// replaced whole (a rename), and holds the latest observation only.
func ObserveScreen(path, hash string, now time.Time) (Screen, error) {
	if hash == "" {
		return Screen{}, errors.New("no screen hash")
	}
	cur := Screen{Hash: hash, Since: now.UTC(), Seen: now.UTC()}
	if b, err := os.ReadFile(path); err == nil {
		var old Screen
		if json.Unmarshal(b, &old) == nil && old.Hash == hash && !old.Since.IsZero() && !old.Since.After(now) {
			cur.Since = old.Since
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Screen{}, err
	}
	data, err := json.Marshal(cur)
	if err != nil {
		return Screen{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".choke-*")
	if err != nil {
		return Screen{}, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return Screen{}, err
	}
	if err := tmp.Close(); err != nil {
		return Screen{}, err
	}
	return cur, os.Rename(tmp.Name(), path)
}

// ChokeInput is what is known about one lane.
type ChokeInput struct {
	Beat          *hook.Beat // the lane's last heartbeat; nil if it has not beaten
	Entries       []journal.Entry
	Screen        Screen // zero if the pane was not read (or loaded from <item>.choke)
	Text          string // the pane's text, if read: used for prompts on hookless harnesses
	IdleMarker    string // bottom-line idle prompt marker for a hookless harness; "" if the harness has a Stop hook
	CleanWorktree bool   // true when the lane's worktree has no uncommitted or untracked changes
	Pane          string // optional: PaneAlive, PaneExited, PaneMissing; "" if pane was not checked
	Now           time.Time
	Frozen        time.Duration // how long heartbeat and screen may both be still; DefaultFrozen if zero
	TurnLimit     time.Duration // how long a verify may run; past it a silent lane is choked
	// Headless is a lane with no terminal: Pane is PaneAlive while its turn lock is held and
	// PaneExited otherwise, and that decides, never the age of a heartbeat or a screen.
	Headless bool
}

// Choke is the answer.
type Choke struct {
	State           string `json:"state"`
	Reason          string `json:"reason"`
	BeatEvent       string `json:"beat_event,omitempty"`
	BeatAgeSecs     int    `json:"beat_age_seconds"`                // since the last heartbeat, or the claim or wake after it
	LastSignAgeSecs int    `json:"last_sign_age_seconds,omitempty"` // since the latest sign of life (beat, screen seen, or claim/wake)
	HasLastSign     bool   `json:"-"`                               // true when LastSignAgeSecs was computed from a sign of life
	ScreenStillS    int    `json:"screen_unchanged_seconds"`
	TurnFailed      bool   `json:"turn_failed,omitempty"` // for turn-ended: verify gave up
	ScreenChecked   bool   `json:"screen_checked"`
	// RecheckSecs is when to look at the lane again, when waiting for the interval would
	// be too long: a hookless harness's pane is at its idle prompt but has not yet stayed
	// still for idleStill, so the turn end shows after this many seconds (rounded up).
	// Zero when there is nothing to look at again.
	RecheckSecs int `json:"recheck_seconds,omitempty"`
}

// Detect classifies a lane. The foreman learns what a lane does from hooks and the screen,
// never from the agent's own word.
//
// A heartbeat older than the lane's latest claim or wake is a sign of the run before: a
// Stop beat the foreman has already answered must not read as a turn that just ended.
// For a harness with no Stop hook (IdleMarker set), a screen that changed since the latest
// claim or wake, stayed at the harness's idle prompt for idleStill, and has a clean worktree
// reads as turn-ended. Once a push is recorded after the latest claim, wake, resume or
// escalation (with no newer non-Stop heartbeat), a missing/exited pane or a frozen/stale
// screen reads as turn-ended rather than choked or stale while the lane waits on CI or review.
// Order: operator, held, parked, permission prompt, Stop beat, silent verify past its limit,
// hookless idle prompt, already-pushed turn that would otherwise read as stale/choked,
// missing/exited pane (stale), both signs frozen on a fresh screen sample (choked), no sign
// of life (beat or screen sample) within the frozen window (stale), else working.
func Detect(in ChokeInput) Choke {
	if Operator(in.Entries) {
		return Choke{State: StateOperator, Reason: "an operator-run lane: the operator's session works it, and nothing here judges it"}
	}
	if Held(in.Entries) {
		return Choke{State: StateHeld, Reason: "held by the operator: hyp lane release resumes it"}
	}
	if p, ok := ActivePark(in.Entries); ok {
		return Choke{
			State:  StateParked,
			Reason: fmt.Sprintf("parked until %s (pool %s)", p.ResetAt.UTC().Format(time.RFC3339), p.Pool),
		}
	}
	frozen := in.Frozen
	if frozen <= 0 {
		frozen = DefaultFrozen
	}
	baseline := baseline(in.Entries)
	var beat hook.Beat
	fresh := false // the beat belongs to this run of the lane, after the latest claim or wake
	// An idle_prompt notification is the harness waiting, not working: a file one left (the
	// hook no longer writes it) says nothing about the lane.
	if in.Beat != nil && !in.Beat.IsIdlePrompt() {
		beat = *in.Beat
		fresh = baseline.IsZero() || !beat.Time.Before(baseline)
	}
	last := baseline
	if fresh && beat.Time.After(last) {
		last = beat.Time
	}
	hasScreen := in.Screen.Hash != ""
	screenSeen := in.Screen.Seen
	if hasScreen && screenSeen.IsZero() {
		// Callers that pass a live Screen without Seen observed the pane at Now.
		screenSeen = in.Now
	}
	screenFromRun := hasScreen && (baseline.IsZero() || !screenSeen.Before(baseline))
	screenSampledFresh := screenFromRun && in.Now.Sub(screenSeen) < frozen

	lastSign := last
	if screenFromRun && !in.Screen.Seen.IsZero() && in.Screen.Seen.After(lastSign) {
		lastSign = in.Screen.Seen
	}
	c := Choke{ScreenChecked: hasScreen}
	if !last.IsZero() {
		c.BeatAgeSecs = secs(in.Now.Sub(last))
	}
	if !lastSign.IsZero() {
		c.LastSignAgeSecs = secs(in.Now.Sub(lastSign))
		c.HasLastSign = true
	}
	if fresh {
		c.BeatEvent = beat.Event
	}
	if hasScreen {
		c.ScreenStillS = secs(in.Now.Sub(in.Screen.Since))
	}

	paneGone := in.Pane == PaneMissing || in.Pane == PaneExited
	beatStale := !last.IsZero() && in.Now.Sub(last) >= frozen
	signStale := !lastSign.IsZero() && in.Now.Sub(lastSign) >= frozen
	screenFrozen := screenSampledFresh && in.Now.Sub(in.Screen.Since) >= frozen
	pushedAt := pushedSinceBaseline(in.Entries)
	activeAfterPush := fresh && !pushedAt.IsZero() && beat.Time.After(pushedAt)
	pushedTurnEnded := !pushedAt.IsZero() && !activeAfterPush
	wouldStall := paneGone || (beatStale && screenFrozen) || (signStale && !screenSampledFresh)

	if in.Headless {
		// A young heartbeat is no sign that a harness runs here: the lock says whether one
		// does.
		c.BeatEvent = ""
		switch {
		case in.Pane == PaneAlive:
			c.State, c.Reason = StateWorking, "its turn is running"
		case fresh && beat.Event == "Stop":
			c.State, c.TurnFailed = StateTurnEnded, beat.Failed
			c.Reason = "the Stop hook ran"
			if beat.Failed {
				c.Reason = "the Stop hook ran and the verify budget ran out"
			}
		case pushedTurnEnded:
			c.State, c.Reason = StateTurnEnded, "the turn's commits are already pushed"
		case !turnBegun(in.Entries) && in.Now.Sub(baseline) < ClaimGrace:
			c.State, c.Reason = StateWorking, "waiting for its turn to start"
		default:
			c.State, c.Reason = StateStale, "no turn is running, and the last one ran no Stop hook"
		}
		return c
	}

	switch {
	case fresh && beat.Event == "Notification" && beat.NotificationType == "permission_prompt":
		c.State, c.Reason = StatePermissionPrompt, "the harness is waiting for a permission"
	case screenSampledFresh && in.Now.Sub(in.Screen.Since) >= promptStill && LooksLikePrompt(in.Text) && !(fresh && beat.Event == "Stop") && !pushedTurnEnded:
		c.State, c.Reason = StatePermissionPrompt, "the screen shows a prompt that has not changed"
	case fresh && beat.Event == "Stop":
		c.State, c.TurnFailed = StateTurnEnded, beat.Failed
		c.Reason = "the Stop hook ran"
		if beat.Failed {
			c.Reason = "the Stop hook ran and the verify budget ran out"
		}
	case fresh && beat.Event == "verify_start" && !paneGone:
		// The pane is idle while the Stop hook runs the verify command, so a still screen
		// says nothing; the command has its own limit, and only past it is the lane stuck.
		c.State, c.Reason = StateWorking, "the verify command is running"
		if in.TurnLimit > 0 && in.Now.Sub(beat.Time) > in.TurnLimit {
			c.State, c.Reason = StateChoked, fmt.Sprintf("the verify command has run for more than %s", in.TurnLimit.Round(time.Minute))
		}
	case in.IdleMarker != "" && in.CleanWorktree && !baseline.IsZero() && screenSampledFresh && !in.Screen.Since.Before(baseline) && in.Now.Sub(in.Screen.Since) >= idleStill && AtIdlePrompt(in.Text, in.IdleMarker):
		c.State = StateTurnEnded
		c.Reason = fmt.Sprintf("the pane has been at the idle prompt for %s and the worktree is clean", in.Now.Sub(in.Screen.Since).Round(time.Second))
	case pushedTurnEnded && wouldStall:
		c.State = StateTurnEnded
		c.Reason = "the turn's commits are already pushed"
	case paneGone:
		c.State = StateStale
		if !lastSign.IsZero() {
			c.Reason = fmt.Sprintf("pane %s; last sign of life %s ago", in.Pane, Age(in.Now, lastSign))
		} else {
			c.Reason = fmt.Sprintf("pane %s", in.Pane)
		}
	case beatStale && screenFrozen:
		c.State = StateChoked
		c.Reason = fmt.Sprintf("no heartbeat for %s and the screen has not changed for %s", in.Now.Sub(last).Round(time.Second), in.Now.Sub(in.Screen.Since).Round(time.Second))
	case signStale && !screenSampledFresh:
		c.State = StateStale
		if screenFromRun && !in.Screen.Seen.IsZero() {
			if !last.IsZero() {
				c.Reason = fmt.Sprintf("no heartbeat for %s and screen last seen %s ago", Age(in.Now, last), Age(in.Now, in.Screen.Seen))
			} else {
				c.Reason = fmt.Sprintf("screen last seen %s ago", Age(in.Now, in.Screen.Seen))
			}
		} else {
			c.Reason = fmt.Sprintf("no sign of life for %s", Age(in.Now, lastSign))
		}
	default:
		c.State, c.Reason = StateWorking, "a recent heartbeat or a screen that changed"
		// A hookless lane whose pane has gone idle but not yet still: say when it will have been,
		// so the next look is not a whole interval away.
		if in.IdleMarker != "" && in.CleanWorktree && !baseline.IsZero() && screenSampledFresh && !in.Screen.Since.Before(baseline) && AtIdlePrompt(in.Text, in.IdleMarker) {
			if left := idleStill - in.Now.Sub(in.Screen.Since); left > 0 {
				c.RecheckSecs = int((left + time.Second - 1) / time.Second)
			}
		}
	}
	return c
}

// turnBegun says whether a headless runner has run since the journal last asked for a turn:
// it journaled the turn, or why it could not run one. A resume is journaled after its reopen,
// so the park before it is what asked.
func turnBegun(entries []journal.Entry) bool {
	for i := len(entries) - 1; i >= 0; i-- {
		switch e := entries[i]; e.Kind {
		case lane.KindTurn:
			return true
		case lanerec.KindFailure:
			if str(e, "failure_kind") == "" && str(e, "head") == "" {
				return true
			}
		case lanerec.KindClaim, lanerec.KindWake, lanerec.KindReviewWake, lanerec.KindEscalate, lanerec.KindParked:
			return false
		}
	}
	return true
}

// baseline is the time of the lane's latest claim, wake, review wake, resume or escalation:
// the earliest a sign of life belongs to this run.
func baseline(entries []journal.Entry) time.Time {
	for i := len(entries) - 1; i >= 0; i-- {
		switch entries[i].Kind {
		case lanerec.KindClaim, lanerec.KindWake, lanerec.KindReviewWake, lanerec.KindResumed, lanerec.KindEscalate:
			return entries[i].Time
		}
	}
	return time.Time{}
}

// pushedSinceBaseline returns the time of the latest push recorded after the lane's latest
// turn-starting event (claim, wake, review wake, resume or escalation) or run end (close or
// claim_aborted). Once a turn's commits are pushed, the lane is waiting on CI or review.
func pushedSinceBaseline(entries []journal.Entry) time.Time {
	for i := len(entries) - 1; i >= 0; i-- {
		switch entries[i].Kind {
		case lanerec.KindPush:
			return entries[i].Time
		case lanerec.KindClaim, lanerec.KindWake, lanerec.KindReviewWake, lanerec.KindResumed, lanerec.KindEscalate, lanerec.KindClose, lanerec.KindClaimAborted:
			return time.Time{}
		}
	}
	return time.Time{}
}

func secs(d time.Duration) int {
	if d < 0 {
		return 0
	}
	return int(d / time.Second)
}

// promptWords are what a harness prints to ask for a yes. They are looked for in the last
// few lines of the pane only.
var promptWords = []string{
	"do you want to proceed", "do you want to make this edit", "do you want to create", "do you want to allow",
	"(y/n)", "[y/n]", "[y/n]?", "allow this action", "press enter to approve", "waiting for permission",
}

// LooksLikePrompt says whether the end of a pane's text reads like a permission prompt.
func LooksLikePrompt(text string) bool {
	lines := strings.Split(strings.TrimRight(text, "\n \t"), "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	tail := strings.ToLower(strings.Join(lines, "\n"))
	for _, w := range promptWords {
		if strings.Contains(tail, w) {
			return true
		}
	}
	return false
}

// AtIdlePrompt says whether the bottom non-empty line of a pane's text carries marker, the
// footer a hookless harness prints while waiting at its input prompt. Checking only the
// bottom line avoids matching the marker when an agent prints it in tool output above.
func AtIdlePrompt(text, marker string) bool {
	if marker == "" {
		return false
	}
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		return strings.Contains(strings.ToLower(line), strings.ToLower(marker))
	}
	return false
}
