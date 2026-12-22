package foreman

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// ForemanItem and PauseExt name the project-wide pause file in the state directory
// ($XDG_STATE_HOME/hyperion/<project>/foreman.pause).
const (
	ForemanItem = "foreman"
	PauseExt    = ".pause"
	HaltExt     = ".halt" // foreman.halt: the project-wide halt (halt.go); same shape as the pause
)

// Reasons ClaimDecision.StoppedBy can hold when claiming is not allowed.
const (
	StopPaused    = "paused"
	StopHalted    = "halted"
	StopMaxClaims = "max_claims"
	StopUntil     = "until"
	StopQuota     = "quota"
)

// Pause is the owner's pause on new claims for a project, stored in its state directory.
// Running lanes are untouched.
type Pause struct {
	Since  time.Time `json:"since"`
	Reason string    `json:"reason,omitempty"`
}

// ClaimGateInput is everything that decides whether the foreman may claim another lane.
type ClaimGateInput struct {
	Paused    *Pause    // non-nil while the project's pause file is set
	Halted    *Pause    // non-nil while the project's halt file is set: claims stop and no lane is woken
	Claims    int       // claims already made in this foreman run
	MaxClaims int       // at most this many claims in this run; 0 means no claim limit
	Until     time.Time // end time for claiming in this run; zero means no time limit
	Now       time.Time // current time
}

// ClaimDecision is the answer to "may the foreman claim another lane now?".
type ClaimDecision struct {
	Allow     bool      `json:"allow"`
	Reason    string    `json:"reason"`
	StoppedBy string    `json:"stopped_by,omitempty"`
	Paused    *Pause    `json:"paused,omitempty"`
	Halted    *Pause    `json:"halted,omitempty"`
	Claims    int       `json:"claims"`
	MaxClaims int       `json:"max_claims,omitempty"`
	Remaining int       `json:"remaining_claims,omitempty"`
	Until     time.Time `json:"until,omitempty"`
	// UntilLocal is Until in the host's zone, for a person to read next to the UTC time.
	UntilLocal string `json:"until_local,omitempty"`
}

func pausePathReadOnly(jr *journal.Journal, project, ext string) (string, error) {
	// Validate project name without creating the state directory.
	if _, err := jr.Items(project); err != nil {
		return "", err
	}
	return filepath.Join(jr.Root, project, ForemanItem+ext), nil
}

func cleanReason(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const limit = 200
	if len(s) > limit {
		s = s[:limit]
	}
	return s
}

// SetPause writes the project's pause file atomically in its state directory (mode 0600).
func SetPause(jr *journal.Journal, project, reason string, now time.Time) (Pause, error) {
	return setStateFile(jr, project, PauseExt, reason, now)
}

// setStateFile writes a pause-shaped file (the pause, the halt) atomically.
func setStateFile(jr *journal.Journal, project, ext, reason string, now time.Time) (Pause, error) {
	p, err := jr.File(project, ForemanItem, ext)
	if err != nil {
		return Pause{}, err
	}
	if now.IsZero() {
		now = jr.Now()
	}
	state := Pause{Since: now.UTC(), Reason: cleanReason(reason)}
	data, err := json.Marshal(state)
	if err != nil {
		return Pause{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".pause-*")
	if err != nil {
		return Pause{}, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return Pause{}, err
	}
	if err := tmp.Close(); err != nil {
		return Pause{}, err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return Pause{}, err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return Pause{}, err
	}
	return state, nil
}

// ClearPause removes the project's pause file and reports whether one existed.
func ClearPause(jr *journal.Journal, project string) (bool, error) {
	return clearStateFile(jr, project, PauseExt)
}

func clearStateFile(jr *journal.Journal, project, ext string) (bool, error) {
	p, err := pausePathReadOnly(jr, project, ext)
	if err != nil {
		return false, err
	}
	err = os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// ReadPause reads the project's pause file without creating directories. A missing file
// returns (nil, nil). A damaged file returns an error so callers fail closed.
func ReadPause(jr *journal.Journal, project string) (*Pause, error) {
	return readStateFile(jr, project, PauseExt)
}

func readStateFile(jr *journal.Journal, project, ext string) (*Pause, error) {
	p, err := pausePathReadOnly(jr, project, ext)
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
	var state Pause
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return &state, nil
}

// FormatPause describes a pause for humans.
func FormatPause(p Pause, now time.Time) string {
	var b strings.Builder
	b.WriteString("paused")
	if !p.Since.IsZero() {
		fmt.Fprintf(&b, " since %s", p.Since.UTC().Format(time.RFC3339))
		if !now.IsZero() {
			fmt.Fprintf(&b, " (%s ago)", Age(now, p.Since))
		}
	}
	if p.Reason != "" {
		b.WriteString(": ")
		b.WriteString(p.Reason)
	}
	return b.String()
}

// CheckClaim decides whether the foreman may claim another lane now. Order: project halt,
// project pause, then per-run claim limit, then per-run end time.
func CheckClaim(in ClaimGateInput) ClaimDecision {
	d := ClaimDecision{
		Paused:    in.Paused,
		Halted:    in.Halted,
		Claims:    in.Claims,
		MaxClaims: in.MaxClaims,
	}
	if !in.Until.IsZero() {
		d.Until = in.Until.UTC()
		d.UntilLocal = formatLocal(in.Until, in.Now.Location())
	}
	if in.Halted != nil {
		d.Allow = false
		d.StoppedBy = StopHalted
		d.Reason = FormatHalt(*in.Halted, in.Now)
		return d
	}
	if in.Paused != nil {
		d.Allow = false
		d.StoppedBy = StopPaused
		d.Reason = FormatPause(*in.Paused, in.Now)
		return d
	}
	if in.MaxClaims < 0 {
		d.Allow = false
		d.StoppedBy = StopMaxClaims
		d.Reason = fmt.Sprintf("invalid claim budget (%d)", in.MaxClaims)
		return d
	}
	if in.MaxClaims > 0 && in.Claims >= in.MaxClaims {
		d.Allow = false
		d.StoppedBy = StopMaxClaims
		d.Reason = fmt.Sprintf("claim budget reached (%d of %d claims used)", in.Claims, in.MaxClaims)
		return d
	}
	if !in.Until.IsZero() && !in.Now.Before(in.Until) {
		d.Allow = false
		d.StoppedBy = StopUntil
		d.Reason = fmt.Sprintf("claim window ended at %s", in.Until.UTC().Format(time.RFC3339))
		return d
	}
	d.Allow = true
	if in.MaxClaims > 0 {
		d.Remaining = in.MaxClaims - in.Claims
	}
	d.Reason = "ok"
	return d
}

// ParseFor parses a positive Go duration (such as "4h" or "90m") and returns now+d in UTC.
func ParseFor(spec string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(spec)
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return time.Time{}, fmt.Errorf("duration %q must be a positive Go duration (for example 4h or 30m)", spec)
	}
	return now.Add(d).UTC(), nil
}
