package foreman

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// FormatUntil writes an end time in UTC and in loc, so a reader sees both readings: the zone a
// bare HH:MM was read in is the host's, which is easy to forget on a host that is not on UTC.
func FormatUntil(t time.Time, loc *time.Location) string {
	return t.UTC().Format(time.RFC3339) + " (" + formatLocal(t, loc) + ")"
}

// formatLocal is t in loc as "2006-01-02 15:04 MST, -07:00"; a nil loc is the host's zone.
func formatLocal(t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	return t.In(loc).Format("2006-01-02 15:04 MST, -07:00")
}

// ParseUntil parses an end time into UTC. Accepted forms: RFC 3339, local date and time
// ("2006-01-02T15:04", "2006-01-02 15:04", with optional ":05"), or local time of day
// ("15:04", "15:04:05"). A local form is read in now's zone, the host's. A time of day that
// is not after now today is an error that gives both readings, not tomorrow's: a person who
// types HH:MM in the wrong zone would otherwise get a window of the wrong day without notice.
func ParseUntil(spec string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return time.Time{}, errors.New("end time is empty")
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t.UTC(), nil
		}
	}
	for _, layout := range []string{"15:04:05", "15:04"} {
		if tod, err := time.ParseInLocation(layout, s, loc); err == nil {
			t := time.Date(now.Year(), now.Month(), now.Day(), tod.Hour(), tod.Minute(), tod.Second(), 0, loc)
			if !t.After(now) {
				return time.Time{}, fmt.Errorf("end time %q has already passed today: read in the host's zone it is %s; give a later time, or a date (YYYY-MM-DDTHH:MM) or RFC 3339 time for another day", spec, FormatUntil(t, loc))
			}
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse end time %q (use RFC 3339, YYYY-MM-DDTHH:MM, or HH:MM)", spec)
}
