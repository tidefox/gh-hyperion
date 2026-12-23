package driver

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// LimitHit is a usage-limit message a driver matched: when the limit lifts and the line
// that said so.
type LimitHit struct {
	ResetAt time.Time
	Reason  string
}

var (
	// Claude Code usage-limit messages.
	claudeLimitPats = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^you'?ve hit your (?:(?:5-hour|session|weekly|usage|opus|sonnet)\s+)*limit\s*(?:[·•\-—.,|]\s*|\s+)resets?\s+(?:at\s+)?(.+?)\.?\s*$`),
		regexp.MustCompile(`(?i)^(?:5-hour|session|weekly|usage)\s+limit\s+reached\b.*?resets?\s+(?:at\s+)?(.+?)\.?\s*$`),
		regexp.MustCompile(`(?i)^claude\s+usage\s+limit\s+reached\b.*?(?:will\s+)?resets?\s+(?:at\s+)?(.+?)\.?\s*$`),
	}

	// Antigravity CLI (agy) usage-limit messages.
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
			return LimitHit{ResetAt: at, Reason: line}, true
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
			return LimitHit{ResetAt: at, Reason: line}, true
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
			return LimitHit{ResetAt: at, Reason: header + " " + line}, true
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
