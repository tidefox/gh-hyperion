// Package usage keeps the host's subscription quota readings, one snapshot per pool, in the
// state directory (docs/adr/0013-subscription-pacing.md). A harness that reports its quota
// is parsed into the one harness-free form here; every later decision reads it through Read.
//
// A reading that is missing, unparseable or invalid is an error, never plenty: Read has no
// default to fall back on, so a caller cannot mistake no information for free capacity.
package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Window is one quota window of a pool as last seen: how much of it is used, when it resets
// and when and from where the reading came.
type Window struct {
	Used     float64   `json:"used"` // 0 to 1
	ResetsAt time.Time `json:"resets_at"`
	SeenAt   time.Time `json:"seen_at"`
	Source   string    `json:"source"`
}

// Snapshot is the last reading of every window a pool has reported, by window name
// (five_hour, seven_day, ...).
type Snapshot struct {
	Pool    string            `json:"pool"`
	Windows map[string]Window `json:"windows"`
}

// Age is how long ago the window was seen.
func (w Window) Age(now time.Time) time.Duration { return now.Sub(w.SeenAt) }

var namePat = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

// Validate refuses a window no decision should rest on.
func (w Window) Validate() error {
	switch {
	case math.IsNaN(w.Used) || w.Used < 0 || w.Used > 1:
		return fmt.Errorf("used %v is not between 0 and 1", w.Used)
	case w.ResetsAt.IsZero():
		return errors.New("no reset time")
	case w.SeenAt.IsZero():
		return errors.New("no time seen")
	case w.Source == "":
		return errors.New("no source")
	}
	return nil
}

func (s Snapshot) validate() error {
	if !namePat.MatchString(s.Pool) {
		return fmt.Errorf("pool name %q is not a lowercase word (letters, digits, . _ -)", s.Pool)
	}
	if len(s.Windows) == 0 {
		return errors.New("no windows")
	}
	for name, w := range s.Windows {
		if !namePat.MatchString(name) {
			return fmt.Errorf("window name %q is not a lowercase word", name)
		}
		if err := w.Validate(); err != nil {
			return fmt.Errorf("window %s: %w", name, err)
		}
	}
	return nil
}

// Path is the pool's snapshot file under root (journal.DefaultRoot: $XDG_STATE_HOME/hyperion).
// It is a plain file beside the project directories, shared by every project on the host, and
// never in a worktree.
func Path(root, pool string) (string, error) {
	if !namePat.MatchString(pool) {
		return "", fmt.Errorf("usage: pool name %q is not a lowercase word (letters, digits, . _ -)", pool)
	}
	return filepath.Join(root, "usage-"+pool+".json"), nil
}

// Read returns the pool's snapshot. A missing file wraps fs.ErrNotExist; a file that does not
// parse or hold a valid reading is an error too.
func Read(root, pool string) (Snapshot, error) {
	p, err := Path(root, pool)
	if err != nil {
		return Snapshot{}, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return Snapshot{}, fmt.Errorf("usage: no snapshot for pool %s: %w", pool, err)
	}
	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		return Snapshot{}, fmt.Errorf("usage: snapshot %s does not parse: %w", p, err)
	}
	if s.Pool != pool {
		return Snapshot{}, fmt.Errorf("usage: snapshot %s is for pool %q, not %q", p, s.Pool, pool)
	}
	if err := s.validate(); err != nil {
		return Snapshot{}, fmt.Errorf("usage: snapshot %s: %w", p, err)
	}
	return s, nil
}

// Write records windows in the pool's snapshot: each replaces the window of its name, and the
// pool's other windows stay as last seen (their SeenAt tells how old they are). It refuses an
// invalid window before touching the file, and replaces the file whole, so a reader sees the
// old snapshot or the new one, never half of one.
//
// There is no lock: two sessions of one account report the same quota, so of two writers
// racing the later reading wins and the loss is a reading a moment older. The file is not
// synced: the next status line render writes it again.
func Write(root, pool string, windows map[string]Window) error {
	if len(windows) == 0 {
		return nil
	}
	next := Snapshot{Pool: pool, Windows: map[string]Window{}}
	// An old snapshot that cannot be read is replaced, not carried: what it held is gone.
	if old, err := Read(root, pool); err == nil {
		for name, w := range old.Windows {
			next.Windows[name] = w
		}
	}
	for name, w := range windows {
		next.Windows[name] = w
	}
	if err := next.validate(); err != nil {
		return fmt.Errorf("usage: %w", err)
	}
	p, err := Path(root, pool)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(root, ".usage-*.tmp") // mode 0600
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
	}
	return werr
}
