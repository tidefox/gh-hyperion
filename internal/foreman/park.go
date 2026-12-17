package foreman

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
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

var (
	// Claude Code usage-limit messages (testdata/park/claude-*.txt).
	claudeLimitPats = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^you'?ve hit your limit\s*(?:[·•\-—.,|]\s*|\s+)resets?\s+(?:at\s+)?(.+?)\.?\s*$`),
		regexp.MustCompile(`(?i)^(?:5-hour|session|weekly|usage)\s+limit\s+reached\b.*?resets?\s+(?:at\s+)?(.+?)\.?\s*$`),
		regexp.MustCompile(`(?i)^claude\s+usage\s+limit\s+reached\b.*?(?:will\s+)?resets?\s+(?:at\s+)?(.+?)\.?\s*$`),
	}

	// Antigravity CLI (agy) usage-limit messages (testdata/park/agy-*.txt).
	agyInlinePats = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^you have exhausted your capacity\b.*?\breset(?:s)?\s+(?:after|in|at)\s+(.+?)\.?\s*$`),
		regexp.MustCompile(`(?i)^(?:individual\s+quota\s+reached|quota\s+(?:limit\s+)?(?:reached|exhausted)|resource_exhausted)\b.*?\bresets?\s+(?:after|in|at)\s+(.+?)\.?\s*$`),
	}
	agyHeaderPat = regexp.MustCompile(`(?i)^(?:individual\s+quota\s+reached|quota\s+(?:limit\s+)?(?:reached|exhausted)|you have exhausted your capacity|resource_exhausted)\b`)
	agyResetPat  = regexp.MustCompile(`(?i)^resets?\s+(?:after|in|at)\s+(.+?)\.?\s*$`)

	tzParenPat  = regexp.MustCompile(`^(.*?)\s*\(([^()]+)\)\s*$`)
	monthDayPat = regexp.MustCompile(`(?i)^([A-Za-z]{3,9})\s+(\d{1,2})(?:,\s*|\s+at\s+|\s+)(.+)$`)
	clock12Pat  = regexp.MustCompile(`(?i)^(\d{1,2})(?::(\d{2}))?\s*(am|pm)$`)
	clock24Pat  = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)
	durTokenPat = regexp.MustCompile(`(?i)(\d+)\s*(days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)`)
	durWholePat = regexp.MustCompile(`(?i)^(?:\d+\s*(?:days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)\s*,?\s*)+$`)
)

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
	var order []string
	switch harness {
	case "claude", "agy":
		order = []string{harness}
	case "":
		order = []string{"claude", "agy"}
	default:
		return LimitHit{}, false
	}
	for _, h := range order {
		var hit LimitHit
		var ok bool
		switch h {
		case "claude":
			hit, ok = matchClaudeLimit(lines, now)
		case "agy":
			hit, ok = matchAgyLimit(lines, now)
		}
		if ok && hit.ResetAt.After(now) {
			hit.ResetAt = hit.ResetAt.UTC()
			return hit, true
		}
	}
	return LimitHit{}, false
}

// parkTail returns the last non-empty decorated-stripped lines of text after the latest
// ResumePrefix line, if any.
func parkTail(text string) []string {
	raw := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	start := 0
	for i, l := range raw {
		if strings.Contains(l, ResumePrefix) {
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

func matchClaudeLimit(lines []string, now time.Time) (LimitHit, bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		for _, pat := range claudeLimitPats {
			m := pat.FindStringSubmatch(line)
			if len(m) != 2 {
				continue
			}
			at, ok := parseResetTime(m[1], now)
			if !ok {
				continue
			}
			return LimitHit{Harness: "claude", ResetAt: at, Reason: line}, true
		}
	}
	return LimitHit{}, false
}

func matchAgyLimit(lines []string, now time.Time) (LimitHit, bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		for _, pat := range agyInlinePats {
			m := pat.FindStringSubmatch(line)
			if len(m) != 2 {
				continue
			}
			at, ok := parseResetSpecOrDuration(m[1], now)
			if !ok {
				continue
			}
			return LimitHit{Harness: "agy", ResetAt: at, Reason: line}, true
		}
		if m := agyResetPat.FindStringSubmatch(line); len(m) == 2 {
			header := ""
			for j := i - 1; j >= 0 && j >= i-3; j-- {
				if agyHeaderPat.MatchString(lines[j]) {
					header = lines[j]
					break
				}
			}
			if header == "" {
				continue
			}
			at, ok := parseResetSpecOrDuration(m[1], now)
			if !ok {
				continue
			}
			return LimitHit{Harness: "agy", ResetAt: at, Reason: header + " " + line}, true
		}
	}
	return LimitHit{}, false
}

func parseResetSpecOrDuration(spec string, now time.Time) (time.Time, bool) {
	if d, ok := parseResetDuration(spec); ok && d > 0 {
		return now.Add(d).UTC(), true
	}
	return parseResetTime(spec, now)
}

func parseResetDuration(spec string) (time.Duration, bool) {
	s := strings.TrimSpace(strings.TrimRight(spec, "."))
	if s == "" || !durWholePat.MatchString(s) {
		return 0, false
	}
	matches := durTokenPat.FindAllStringSubmatch(s, -1)
	if len(matches) == 0 {
		return 0, false
	}
	var total time.Duration
	for _, m := range matches {
		n, err := strconv.Atoi(m[1])
		if err != nil || n < 0 {
			return 0, false
		}
		switch strings.ToLower(m[2])[0] {
		case 'd':
			total += time.Duration(n) * 24 * time.Hour
		case 'h':
			total += time.Duration(n) * time.Hour
		case 'm':
			total += time.Duration(n) * time.Minute
		case 's':
			total += time.Duration(n) * time.Second
		}
	}
	return total, total > 0
}

func parseResetTime(spec string, now time.Time) (time.Time, bool) {
	s := strings.TrimSpace(strings.TrimRight(spec, "."))
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), true
	}
	loc := now.Location()
	if loc == nil {
		loc = time.UTC
	}
	if m := tzParenPat.FindStringSubmatch(s); len(m) == 3 {
		var err error
		if loc, err = loadZone(strings.TrimSpace(m[2])); err != nil {
			return time.Time{}, false
		}
		s = strings.TrimSpace(m[1])
	}
	localNow := now.In(loc)
	var month time.Month
	var day int
	hasDate := false
	if m := monthDayPat.FindStringSubmatch(s); len(m) == 4 {
		var ok bool
		if month, ok = parseMonth(m[1]); !ok {
			return time.Time{}, false
		}
		d, err := strconv.Atoi(m[2])
		if err != nil || d < 1 || d > 31 {
			return time.Time{}, false
		}
		day = d
		hasDate = true
		s = strings.TrimSpace(m[3])
	}
	hour, min, ok := parseClock(s)
	if !ok {
		return time.Time{}, false
	}
	if hasDate {
		year := localNow.Year()
		cand := time.Date(year, month, day, hour, min, 0, 0, loc)
		if cand.Month() != month || cand.Day() != day {
			return time.Time{}, false
		}
		// Roll over the year when a December timestamp names a reset in January.
		if cand.Before(localNow.Add(-30 * 24 * time.Hour)) {
			cand = time.Date(year+1, month, day, hour, min, 0, 0, loc)
			if cand.Month() != month || cand.Day() != day {
				return time.Time{}, false
			}
		}
		return cand.UTC(), true
	}
	cand := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), hour, min, 0, 0, loc)
	if !cand.After(localNow) {
		cand = cand.AddDate(0, 0, 1)
	}
	return cand.UTC(), true
}

func loadZone(name string) (*time.Location, error) {
	switch strings.ToUpper(name) {
	case "UTC", "GMT", "Z":
		return time.UTC, nil
	}
	return time.LoadLocation(name)
}

func parseMonth(name string) (time.Month, bool) {
	switch strings.ToLower(name) {
	case "jan", "january":
		return time.January, true
	case "feb", "february":
		return time.February, true
	case "mar", "march":
		return time.March, true
	case "apr", "april":
		return time.April, true
	case "may":
		return time.May, true
	case "jun", "june":
		return time.June, true
	case "jul", "july":
		return time.July, true
	case "aug", "august":
		return time.August, true
	case "sep", "sept", "september":
		return time.September, true
	case "oct", "october":
		return time.October, true
	case "nov", "november":
		return time.November, true
	case "dec", "december":
		return time.December, true
	}
	return 0, false
}

func parseClock(s string) (hour, min int, ok bool) {
	if m := clock12Pat.FindStringSubmatch(s); len(m) == 4 {
		h, err := strconv.Atoi(m[1])
		if err != nil || h < 1 || h > 12 {
			return 0, 0, false
		}
		if m[2] != "" {
			if min, err = strconv.Atoi(m[2]); err != nil || min < 0 || min > 59 {
				return 0, 0, false
			}
		}
		ampm := strings.ToLower(m[3])
		if ampm == "am" {
			if h == 12 {
				h = 0
			}
		} else if h != 12 {
			h += 12
		}
		return h, min, true
	}
	if m := clock24Pat.FindStringSubmatch(s); len(m) == 3 {
		h, err1 := strconv.Atoi(m[1])
		mn, err2 := strconv.Atoi(m[2])
		if err1 != nil || err2 != nil || h < 0 || h > 23 || mn < 0 || mn > 59 {
			return 0, 0, false
		}
		return h, mn, true
	}
	return 0, 0, false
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
