// Package usage keeps the host's subscription quota readings, one snapshot per pool, in the
// state directory (docs/adr/0013-subscription-pacing.md). A harness that reports its quota
// is parsed into the one harness-free form here; every later decision reads it through Read.
//
// A reading that is missing, unparseable or invalid is an error, never plenty: Read has no
// default to fall back on, so a caller cannot mistake no information for free capacity.
package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// SourceKind says how a quota reading is obtained. Push and poll sources from the harness
// itself replace count estimates (docs/adr/0013-subscription-pacing.md).
type SourceKind string

const (
	SourcePush  SourceKind = "push"
	SourcePoll  SourceKind = "poll"
	SourceCount SourceKind = "count"
)

// Source describes a quota source registered in this package.
type Source struct {
	Name    string     // written to Window.Source (e.g. "claude-statusline", "count")
	Harness string     // harness it reads ("claude", "agy"), or "" for fallback sources like count
	Kind    SourceKind // SourcePush, SourcePoll, or SourceCount
}

var (
	sourcesMu sync.RWMutex
	sources   []Source
)

// RegisterSource registers a quota source. Calling it again with the same Name replaces the
// earlier entry.
func RegisterSource(s Source) {
	sourcesMu.Lock()
	defer sourcesMu.Unlock()
	for i, prev := range sources {
		if prev.Name == s.Name {
			sources[i] = s
			return
		}
	}
	sources = append(sources, s)
}

// Sources returns a copy of every registered quota source.
func Sources() []Source {
	sourcesMu.RLock()
	defer sourcesMu.RUnlock()
	out := make([]Source, len(sources))
	copy(out, sources)
	return out
}

// LiveSourceFor returns the registered push or poll source for harness, if any.
// Once a harness has a live source, it replaces count for that harness.
func LiveSourceFor(harness string) (Source, bool) {
	sourcesMu.RLock()
	defer sourcesMu.RUnlock()
	for _, s := range sources {
		if s.Harness == harness && (s.Kind == SourcePush || s.Kind == SourcePoll) {
			return s, true
		}
	}
	return Source{}, false
}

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
// pool's other windows stay as last seen (their SeenAt tells how old they are). A count
// estimate never overwrites a window from a push or poll source, while a push or poll reading
// always replaces a count window. Otherwise a reading seen before the one kept is dropped. It refuses an invalid window before touching the file, and
// replaces the file whole, so a reader sees the old snapshot or the new one, never half of one.
//
// There is no lock: two sessions of one account report the same quota, so of two writers
// racing the later reading wins and the loss is a reading a moment older. The file is not
// synced: the next status line render writes it again.
func Write(root, pool string, windows map[string]Window) error {
	if len(windows) == 0 {
		return nil
	}
	if !namePat.MatchString(pool) {
		return fmt.Errorf("usage: pool name %q is not a lowercase word (letters, digits, . _ -)", pool)
	}
	for name, w := range windows {
		if !namePat.MatchString(name) {
			return fmt.Errorf("usage: window name %q is not a lowercase word", name)
		}
		if err := w.Validate(); err != nil {
			return fmt.Errorf("usage: window %s: %w", name, err)
		}
	}
	next := Snapshot{Pool: pool, Windows: map[string]Window{}}
	// An old snapshot that cannot be read is replaced, not carried: what it held is gone.
	if old, err := Read(root, pool); err == nil {
		for name, w := range old.Windows {
			next.Windows[name] = w
		}
	}
	changed := false
	for name, w := range windows {
		if prev, ok := next.Windows[name]; ok {
			// A count estimate and a live reading are ranked by source, two of a rank by age.
			count, prevCount := w.Source == CountSource, prev.Source == CountSource
			if count && !prevCount || count == prevCount && prev.SeenAt.After(w.SeenAt) {
				continue
			}
		}
		next.Windows[name] = w
		changed = true
	}
	if !changed {
		return nil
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
	return replaceFile(root, p, append(b, '\n'))
}

// replaceFile writes b to p, a file under root, replacing it whole.
func replaceFile(root, p string, b []byte) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(root, ".usage-*.tmp") // mode 0600
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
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

// Poller fetches a fresh set of quota windows for a harness (for example, by running a CLI
// command). model names the model the lane would run so a harness with per-model-group
// quotas selects the right group.
type Poller func(ctx context.Context, model string, now time.Time) (map[string]Window, error)

var pollers = map[string]Poller{}

// RegisterPoller registers a poll source for harness (for example, "agy").
func RegisterPoller(harness string, p Poller) {
	pollers[harness] = p
}

// PollerFor returns the poll source registered for harness, or nil if harness is not polled.
func PollerFor(harness string) Poller {
	return pollers[harness]
}

// GroupPoller fetches a fresh set of quota windows for every model group of a harness in one
// reading, by GroupKey of the group's name. A harness with one has a quota per group, and each
// group is filed to the pool that names it.
type GroupPoller func(ctx context.Context, now time.Time) (map[string]map[string]Window, error)

var groupPollers = map[string]GroupPoller{}

// RegisterGroupPoller registers a per-group poll source for harness (for example, "agy").
func RegisterGroupPoller(harness string, p GroupPoller) {
	groupPollers[harness] = p
}

// FileReading writes windows to the pool whose harness, account and group match (Config.PoolFor)
// and returns that pool. With no such pool it writes nothing and returns an error, so a reading
// of one account's quota is never filed to another's.
func FileReading(root string, cfg Config, harness, account, group string, windows map[string]Window) (Pool, error) {
	p, ok := cfg.PoolFor(harness, account, group)
	if !ok {
		return Pool{}, fmt.Errorf("usage: no pool for harness %q, account %q, group %q", harness, account, group)
	}
	return p, Write(root, p.Name, windows)
}

// NeedsPoll reports whether pool's snapshot under stateRoot is missing, unreadable, lacks a
// required window, or has a required window older than pool.MaxAge at now.
func NeedsPoll(stateRoot string, pool Pool, now time.Time) bool {
	pool = pool.withDefaults()
	snap, err := Read(stateRoot, pool.Name)
	if err != nil {
		return true
	}
	for _, name := range []string{pool.WeeklyWindow, pool.ShortWindow} {
		w, ok := snap.Windows[name]
		if !ok || w.Age(now) > pool.MaxAge {
			return true
		}
	}
	return false
}

// PollHarness refreshes any pool configured for harness whose snapshot is missing or older
// than its max_age, using the poller registered for harness. A failing or unparseable poll
// writes nothing and leaves any prior snapshot untouched; its error is returned so callers
// can log it while still letting CheckHarness refuse on staleness or missing data. When
// harness has no registered poller, PollHarness does nothing and returns nil.
func PollHarness(ctx context.Context, stateRoot string, cfg Config, harness, model string, now time.Time) error {
	return PollHarnessSince(ctx, stateRoot, cfg, harness, model, time.Time{}, now)
}

// PollHarnessSince is like PollHarness, and when since is non-zero also refreshes any pool
// whose required windows have not been seen strictly after since (for example, at lane done
// so a polled harness records a post-lane reading even for a lane shorter than max_age).
func PollHarnessSince(ctx context.Context, stateRoot string, cfg Config, harness, model string, since, now time.Time) error {
	p, gp := pollers[harness], groupPollers[harness]
	if p == nil && gp == nil {
		return nil
	}
	// A pool that names a group takes that group's reading; the others take the reading of
	// the group that holds model. A poll reads the account the harness is signed in as, so
	// it does not look at a pool's account.
	var plain, grouped []Pool
	for _, pool := range cfg.PoolsForHarness(harness) {
		if !needsPollSince(stateRoot, pool, since, now) {
			continue
		}
		if pool.Group != "" && gp != nil {
			grouped = append(grouped, pool)
		} else if p != nil {
			plain = append(plain, pool)
		}
	}
	var firstErr error
	keep := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if len(plain) > 0 {
		windows, err := p(ctx, model, now)
		keep(err)
		if err == nil && len(windows) > 0 {
			for _, pool := range plain {
				keep(Write(stateRoot, pool.Name, windows))
			}
		}
	}
	if len(grouped) > 0 {
		byGroup, err := gp(ctx, now)
		keep(err)
		if err == nil {
			// For the listing only, so a failure is not the poll's: its age shows there.
			_ = WriteGroups(stateRoot, harness, byGroup)
			for _, pool := range grouped {
				windows, ok := byGroup[GroupKey(pool.Group)]
				if !ok {
					keep(fmt.Errorf("usage: pool %s: %s did not report model group %q", pool.Name, harness, pool.Group))
					continue
				}
				keep(Write(stateRoot, pool.Name, windows))
			}
		}
	}
	return firstErr
}

func needsPollSince(stateRoot string, pool Pool, since, now time.Time) bool {
	if NeedsPoll(stateRoot, pool, now) {
		return true
	}
	if since.IsZero() {
		return false
	}
	pool = pool.withDefaults()
	snap, err := Read(stateRoot, pool.Name)
	if err != nil {
		return true
	}
	for _, name := range []string{pool.WeeklyWindow, pool.ShortWindow} {
		w, ok := snap.Windows[name]
		if !ok || !w.SeenAt.After(since) {
			return true
		}
	}
	return false
}
