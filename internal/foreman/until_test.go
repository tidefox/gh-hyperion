package foreman

import (
	"strings"
	"testing"
	"time"
)

func TestParseUntilTimeOfDayIsRefusedOnceItHasPassed(t *testing.T) {
	loc := time.FixedZone("ICT", 7*3600)
	now := time.Date(2026, 12, 13, 22, 0, 0, 0, loc) // 15:00Z

	for _, spec := range []string{"06:00", "22:00", "21:59:59"} {
		got, err := ParseUntil(spec, now)
		if err == nil {
			t.Fatalf("ParseUntil(%q) = %v, want an error: it is not after now today", spec, got)
		}
		// Both readings: the host's zone and UTC.
		if !strings.Contains(err.Error(), "+07:00") || !strings.Contains(err.Error(), "Z (") {
			t.Errorf("ParseUntil(%q) error %q lacks the host-zone and UTC readings", spec, err)
		}
	}
	// 06:00 today in ICT is 2026-12-12T23:00:00Z; it must not be moved to tomorrow.
	_, err := ParseUntil("06:00", now)
	if err == nil || !strings.Contains(err.Error(), "2026-12-12T23:00:00Z (2026-12-13 06:00 ICT, +07:00)") {
		t.Errorf("error %v does not give today's 06:00 in UTC and in ICT", err)
	}
}

func TestParseUntilKeepsLaterTimesAndRFC3339(t *testing.T) {
	loc := time.FixedZone("ICT", 7*3600)
	now := time.Date(2026, 12, 13, 22, 0, 0, 0, loc)

	// A time of day after now is today, in the host's zone; RFC 3339 and dates read as before,
	// including an RFC 3339 time already in the past (the foreman passes its own UTC time back).
	for spec, want := range map[string]time.Time{
		"23:30":                     time.Date(2026, 12, 13, 16, 30, 0, 0, time.UTC),
		"22:00:01":                  time.Date(2026, 12, 13, 15, 0, 1, 0, time.UTC),
		"2026-12-14T06:00:00Z":      time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC),
		"2026-12-14T06:00:00+07:00": time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC),
		"2026-12-13T06:00:00Z":      time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC),
		"2026-12-14T06:00":          time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC),
	} {
		got, err := ParseUntil(spec, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("ParseUntil(%q) = %v, %v; want %v", spec, got, err, want)
		}
	}
}

func TestFormatUntilGivesUTCAndTheHostZone(t *testing.T) {
	loc := time.FixedZone("ICT", 7*3600)
	got := FormatUntil(time.Date(2026, 12, 13, 10, 28, 0, 0, time.UTC), loc)
	if want := "2026-12-13T10:28:00Z (2026-12-13 17:28 ICT, +07:00)"; got != want {
		t.Errorf("FormatUntil = %q, want %q", got, want)
	}
}

func TestCheckClaimGivesUntilInTheHostZone(t *testing.T) {
	loc := time.FixedZone("ICT", 7*3600)
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, loc)
	d := CheckClaim(ClaimGateInput{Until: time.Date(2026, 12, 13, 10, 28, 0, 0, time.UTC), Now: now})
	if want := "2026-12-13 17:28 ICT, +07:00"; d.UntilLocal != want {
		t.Errorf("UntilLocal = %q, want %q", d.UntilLocal, want)
	}
	if d := CheckClaim(ClaimGateInput{Now: now}); d.UntilLocal != "" {
		t.Errorf("UntilLocal = %q with no end time, want empty", d.UntilLocal)
	}
}
