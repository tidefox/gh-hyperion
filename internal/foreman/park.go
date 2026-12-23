package foreman

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// Park is a lane's active usage-limit park: which pool hit its limit, when it resets, and
// what the harness printed. A park is a lane state, never a failure kind (ADR 0013).
type Park struct {
	Pool       string    `json:"pool"`
	Harness    string    `json:"harness,omitempty"`
	ResetAt    time.Time `json:"reset_at"`
	ParkedAt   time.Time `json:"parked_at,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	ScreenHash string    `json:"screen_hash,omitempty"`
}

// LimitHit is a harness usage-limit message matched in a lane's pane.
type LimitHit struct {
	Harness string    `json:"harness"`
	ResetAt time.Time `json:"reset_at"`
	Reason  string    `json:"reason"`
}

// ResumePrefix is the fixed opening of ResumeText. DetectLimit ignores pane lines at or
// above it so an earlier limit banner still visible in scrollback after a resume is not
// matched again.
const ResumePrefix = "Hyperion resumed you after the usage limit reset"

// ResumeText is what a parked lane is told once its usage limit has reset.
func ResumeText() string {
	return ResumePrefix + ". Continue your work from where you left off, verify, commit, and end your turn."
}

// parkTailLines bounds how much of the end of a pane DetectLimit reads: a limit banner
// sits near the bottom, not deep in earlier scrollback.
const parkTailLines = 20

// DetectLimit looks at the end of a lane's pane text for a harness's usage-limit message
// and parses its reset time relative to now. When harness is empty, every known harness's
// format is checked. Only a reset time strictly after now counts, so an already-passed
// banner never parks a lane.
func DetectLimit(harness, text string, now time.Time) (LimitHit, bool) {
	if strings.TrimSpace(text) == "" || now.IsZero() {
		return LimitHit{}, false
	}
	lines := parkTail(text)
	if len(lines) == 0 {
		return LimitHit{}, false
	}
	order := driver.Names()
	if harness != "" {
		if _, err := driver.Get(harness); err != nil {
			return LimitHit{}, false
		}
		order = []string{harness}
	}
	for _, h := range order {
		d, err := driver.Get(h)
		if err != nil {
			continue
		}
		if hit, ok := d.DetectLimit(lines, now); ok && hit.ResetAt.After(now) {
			return LimitHit{Harness: h, ResetAt: hit.ResetAt.UTC(), Reason: hit.Reason}, true
		}
	}
	return LimitHit{}, false
}

// parkTail returns the last non-empty decorated-stripped lines of text after the latest
// ResumePrefix line or headless park line, if any.
func parkTail(text string) []string {
	raw := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	start := 0
	for i, l := range raw {
		if strings.Contains(l, ResumePrefix) || strings.HasPrefix(l, lane.HeadlessParkedPrefix) {
			start = i + 1
		}
	}
	raw = raw[start:]
	var nonEmpty []string
	for _, l := range raw {
		if s := stripPanePrefix(l); s != "" {
			nonEmpty = append(nonEmpty, s)
		}
	}
	if len(nonEmpty) > parkTailLines {
		nonEmpty = nonEmpty[len(nonEmpty)-parkTailLines:]
	}
	return nonEmpty
}

// stripPanePrefix trims whitespace and leading TUI frame/bullet markers (such as box edges
// or prompt glyphs) without altering code or test-log lines.
func stripPanePrefix(line string) string {
	s := strings.TrimSpace(line)
	for {
		trimmed := s
		for _, p := range []string{"│", "┃", "⎿", "●", "•", "⚠", "!", ">"} {
			if strings.HasPrefix(trimmed, p) {
				rest := strings.TrimSpace(strings.TrimPrefix(trimmed, p))
				trimmed = rest
			}
		}
		if trimmed == s {
			return s
		}
		s = trimmed
	}
}

func parseParkEntry(e journal.Entry) (Park, bool) {
	pool := str(e, "pool")
	resetStr := str(e, "reset_at")
	if pool == "" || resetStr == "" {
		return Park{}, false
	}
	resetAt, err := time.Parse(time.RFC3339, resetStr)
	if err != nil {
		return Park{}, false
	}
	return Park{
		Pool:       pool,
		Harness:    str(e, "harness"),
		ResetAt:    resetAt.UTC(),
		ParkedAt:   e.Time.UTC(),
		Reason:     str(e, "reason"),
		ScreenHash: str(e, "screen_hash"),
	}, true
}

// ActivePark returns the lane's active usage-limit park in this run (since the latest
// claim), if the lane is currently parked and has not been resumed, closed or moved to
// Needs you since.
func ActivePark(entries []journal.Entry) (Park, bool) {
	es := Run(entries)
	for i := len(es) - 1; i >= 0; i-- {
		switch es[i].Kind {
		case lanerec.KindResumed, lanerec.KindClose, lanerec.KindNeedsYou:
			return Park{}, false
		case lanerec.KindParked:
			return parseParkEntry(es[i])
		}
	}
	return Park{}, false
}

// LastParkScreenHash returns the screen_hash of the latest parked entry in this run, or "".
// Plan uses it so a pane whose text has not changed since it was parked and resumed is not
// parked a second time on the same banner.
func LastParkScreenHash(entries []journal.Entry) string {
	es := Run(entries)
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Kind == lanerec.KindParked {
			return str(es[i], "screen_hash")
		}
	}
	return ""
}

// RecordPark appends a parked entry for (project, item). Repeating it for the same active
// pool and reset_at is a no-op and returns recorded=false.
func RecordPark(jr *journal.Journal, project, item string, p Park) (bool, error) {
	if strings.TrimSpace(p.Pool) == "" {
		return false, errors.New("park: pool is required")
	}
	if p.ResetAt.IsZero() {
		return false, errors.New("park: reset_at is required")
	}
	entries, err := jr.Read(project, item)
	if err != nil {
		return false, err
	}
	if cur, ok := ActivePark(entries); ok && cur.Pool == p.Pool && cur.ResetAt.Equal(p.ResetAt) {
		return false, nil
	}
	fields := map[string]any{
		"pool":     p.Pool,
		"reset_at": p.ResetAt.UTC().Format(time.RFC3339),
	}
	if p.Harness != "" {
		fields["harness"] = p.Harness
	}
	if p.Reason != "" {
		fields["reason"] = p.Reason
	}
	if p.ScreenHash != "" {
		fields["screen_hash"] = p.ScreenHash
	}
	if _, err := jr.Append(project, item, lanerec.KindParked, fields); err != nil {
		return false, err
	}
	return true, nil
}

// RecordResume appends a resumed entry for a parked lane. Calling it when the lane is not
// actively parked is a no-op and returns recorded=false.
func RecordResume(jr *journal.Journal, project, item, pool string, resetAt time.Time) (bool, error) {
	entries, err := jr.Read(project, item)
	if err != nil {
		return false, err
	}
	cur, ok := ActivePark(entries)
	if !ok {
		return false, nil
	}
	if pool == "" {
		pool = cur.Pool
	}
	if resetAt.IsZero() {
		resetAt = cur.ResetAt
	}
	fields := map[string]any{
		"pool":     pool,
		"reset_at": resetAt.UTC().Format(time.RFC3339),
	}
	if _, err := jr.Append(project, item, lanerec.KindResumed, fields); err != nil {
		return false, err
	}
	return true, nil
}

// PoolParkEntries reports whether any journal in journals holds a parked entry for pool
// whose reset_at is still after now (and not followed by a resumed entry in that run).
// Closing a lane does not reset the provider's quota, so a closed lane's unexpired park
// still holds claims on pool until reset_at. When several parks apply, the latest reset_at
// is returned.
func PoolParkEntries(journals [][]journal.Entry, pool string, now time.Time) (Park, bool) {
	if pool == "" || now.IsZero() {
		return Park{}, false
	}
	var best Park
	found := false
	for _, entries := range journals {
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i]
			if e.Kind == lanerec.KindClaim {
				break
			}
			if e.Kind == lanerec.KindResumed {
				// A resumed entry ends the park for its pool (or any pool if omitted).
				if p := str(e, "pool"); p == "" || p == pool {
					break
				}
			}
			if e.Kind == lanerec.KindParked {
				p, ok := parseParkEntry(e)
				if !ok || p.Pool != pool {
					continue
				}
				if p.ResetAt.After(now) && (!found || p.ResetAt.After(best.ResetAt)) {
					best, found = p, true
				}
				break
			}
		}
	}
	return best, found
}

// PoolParked checks every journal under jr.Root across all projects on the host for an
// unexpired usage-limit park on pool at now.
func PoolParked(jr *journal.Journal, pool string, now time.Time) (Park, bool, error) {
	if pool == "" || now.IsZero() {
		return Park{}, false, nil
	}
	dirs, err := os.ReadDir(jr.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return Park{}, false, nil
	}
	if err != nil {
		return Park{}, false, fmt.Errorf("read host journals: %w", err)
	}
	var all [][]journal.Entry
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		items, err := jr.Items(d.Name())
		if err != nil {
			continue
		}
		for _, item := range items {
			es, err := jr.Read(d.Name(), item)
			if err != nil {
				return Park{}, false, fmt.Errorf("read journal %s/%s: %w", d.Name(), item, err)
			}
			if len(es) > 0 {
				all = append(all, es)
			}
		}
	}
	p, ok := PoolParkEntries(all, pool, now)
	return p, ok, nil
}
