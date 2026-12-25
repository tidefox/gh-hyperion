package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// MaxOverride is the longest an override may last, and DefaultOverride the length used when
// the operator names none. There is no open-ended override (ADR 0026).
const (
	MaxOverride     = 24 * time.Hour
	DefaultOverride = time.Hour
)

// Journal kinds of an override being set and cleared, written to the host journal.
const (
	KindOverrideSet   = "pace_override"
	KindOverrideClear = "pace_clear"
)

// Sources of the mode in force for a pool.
const (
	SourceConfig   = "pools.toml"
	SourceOverride = "override"
)

// Override is a timed replacement of a pool's mode, and optionally its target and governed
// window, kept in the state directory beside the usage snapshots. A lane cannot write it.
// It lapses on its own at Until; the configured mode then applies again.
type Override struct {
	Pool   string    `json:"pool"`
	Mode   string    `json:"mode"`
	Target float64   `json:"target,omitempty"`
	Window string    `json:"window,omitempty"`
	SetAt  time.Time `json:"set_at"`
	Until  time.Time `json:"until"`
}

// Active reports whether the override is still in force at now.
func (o Override) Active(now time.Time) bool { return now.Before(o.Until) }

// Validate checks every field, so a damaged file is an error and never a silent fallback.
func (o Override) Validate() error {
	if !namePat.MatchString(o.Pool) {
		return fmt.Errorf("pool name %q is not a lowercase word (letters, digits, . _ -)", o.Pool)
	}
	if !slices.Contains(knownModes, o.Mode) {
		return fmt.Errorf("unknown mode %q (must be one of %v)", o.Mode, knownModes)
	}
	if o.Target != 0 && !(o.Target > 0 && o.Target <= 1) {
		return fmt.Errorf("target %v must be greater than 0 and at most 1", o.Target)
	}
	if o.Window != "" && !slices.Contains(knownPeriods, o.Window) {
		return fmt.Errorf("unknown window %q (must be one of %v)", o.Window, knownPeriods)
	}
	if o.SetAt.IsZero() || o.Until.IsZero() {
		return errors.New("set_at and until are required")
	}
	if !o.Until.After(o.SetAt) {
		return errors.New("until must be after set_at")
	}
	if o.Until.Sub(o.SetAt) > MaxOverride {
		return fmt.Errorf("lasts %s, more than the %s maximum", o.Until.Sub(o.SetAt), MaxOverride)
	}
	return nil
}

// OverridePath is the pool's override file under root, which is the state directory.
func OverridePath(root, pool string) (string, error) {
	if !namePat.MatchString(pool) {
		return "", fmt.Errorf("usage: pool name %q is not a lowercase word (letters, digits, . _ -)", pool)
	}
	return filepath.Join(root, "pace-"+pool+".json"), nil
}

// ReadOverride returns the pool's override file whether or not it has lapsed. ok is false
// when there is no file. A file that cannot be read, parsed or validated is an error.
func ReadOverride(root, pool string) (o Override, ok bool, err error) {
	p, err := OverridePath(root, pool)
	if err != nil {
		return Override{}, false, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return Override{}, false, nil
	}
	if err != nil {
		return Override{}, false, fmt.Errorf("usage: read override %s: %w", p, err)
	}
	if err := json.Unmarshal(b, &o); err != nil {
		return Override{}, false, fmt.Errorf("usage: override %s does not parse: %w", p, err)
	}
	if o.Pool != pool {
		return Override{}, false, fmt.Errorf("usage: override %s is for pool %q, not %q", p, o.Pool, pool)
	}
	if err := o.Validate(); err != nil {
		return Override{}, false, fmt.Errorf("usage: override %s: %w", p, err)
	}
	return o, true, nil
}

// ActiveOverride returns the pool's override when one is in force at now. A lapsed override
// is not active and not an error.
func ActiveOverride(root, pool string, now time.Time) (Override, bool, error) {
	o, ok, err := ReadOverride(root, pool)
	if err != nil || !ok || !o.Active(now) {
		return Override{}, false, err
	}
	return o, true, nil
}

// SetOverride validates o, replaces the pool's override file whole (a reader sees the old
// file or the new one, never half of one) and journals it in the host journal.
func SetOverride(root string, o Override) error {
	if err := o.Validate(); err != nil {
		return fmt.Errorf("usage: %w", err)
	}
	p, err := OverridePath(root, o.Pool)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(root, ".pace-*.tmp") // mode 0600
	if err != nil {
		return err
	}
	_, werr := f.Write(append(b, '\n'))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(f.Name(), p)
	}
	if werr != nil {
		os.Remove(f.Name())
		return werr
	}
	fields := map[string]any{
		"pool":  o.Pool,
		"mode":  o.Mode,
		"until": o.Until.UTC().Format(time.RFC3339),
	}
	if o.Target != 0 {
		fields["target"] = o.Target
	}
	if o.Window != "" {
		fields["window"] = o.Window
	}
	return journalHost(root, KindOverrideSet, fields, o.SetAt)
}

// ClearOverride removes the pool's override file and journals it. It reports whether a file
// was there; clearing nothing journals nothing.
func ClearOverride(root, pool string, now time.Time) (bool, error) {
	p, err := OverridePath(root, pool)
	if err != nil {
		return false, err
	}
	if err := os.Remove(p); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, journalHost(root, KindOverrideClear, map[string]any{"pool": pool}, now)
}

func journalHost(root, kind string, fields map[string]any, now time.Time) error {
	jr := &journal.Journal{Root: root, Now: func() time.Time { return now }}
	_, err := jr.Append(ShadowHostProject, ShadowHostItem, kind, fields)
	return err
}

// applyOverride returns p with o's mode, and its target and window when o names them. A
// window change that names no target drops the configured target, which belonged to the other
// period, so the new period's default applies.
func applyOverride(p Pool, o Override) Pool {
	p.Mode = o.Mode
	if o.Window != "" {
		was := p.Window
		if was == "" {
			was = WindowWeekly
		}
		if o.Window != was {
			p.Target = 0
		}
		p.Window = o.Window
	}
	if o.Target != 0 {
		p.Target = o.Target
	}
	return p
}

// PoolInForce returns p as the gate sees it at now, and where its mode comes from: the active
// override when there is one (SourceOverride, with the override), else SourceConfig. An
// override file that cannot be read is an error, and the gate refuses on it.
func PoolInForce(root string, p Pool, now time.Time) (Pool, string, *Override, error) {
	o, ok, err := ActiveOverride(root, p.Name, now)
	if err != nil || !ok {
		return p, SourceConfig, nil, err
	}
	return applyOverride(p, o), SourceOverride, &o, nil
}

// Modes are the pacing modes a pool may name.
func Modes() []string { return slices.Clone(knownModes) }

// WithDefaults returns p with its omitted mode, window and target filled in as the gate sees
// them, for showing the mode in force.
func WithDefaults(p Pool) Pool { return p.withDefaults() }
