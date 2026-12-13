package foreman

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

func TestPauseSetReadClear(t *testing.T) {
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	// Fresh project: not paused, and reading does not create the state directory.
	p, err := ReadPause(jr, "acme-widgets")
	if err != nil || p != nil {
		t.Fatalf("fresh ReadPause: %+v, %v", p, err)
	}
	if _, err := os.Stat(filepath.Join(jr.Root, "acme-widgets")); !os.IsNotExist(err) {
		t.Fatalf("ReadPause created state dir: err=%v", err)
	}

	// Clearing when not paused reports false with no error.
	cleared, err := ClearPause(jr, "acme-widgets")
	if err != nil || cleared {
		t.Fatalf("ClearPause unset: cleared=%v, err=%v", cleared, err)
	}

	// Setting writes the pause file in the project's state directory.
	set, err := SetPause(jr, "acme-widgets", "  deploy\nin progress  ", now)
	if err != nil {
		t.Fatalf("SetPause: %v", err)
	}
	if !set.Since.Equal(now) || set.Reason != "deploy in progress" {
		t.Fatalf("SetPause returned %+v", set)
	}
	path := filepath.Join(jr.Root, "acme-widgets", "foreman.pause")
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("pause file missing at %s: %v", path, err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Errorf("pause file mode %o, want 600", perm)
	}

	// Reading sees the pause.
	got, err := ReadPause(jr, "acme-widgets")
	if err != nil || got == nil || !got.Since.Equal(now) || got.Reason != "deploy in progress" {
		t.Fatalf("ReadPause: %+v, %v", got, err)
	}
	if text := FormatPause(*got, now.Add(5*time.Minute)); !strings.Contains(text, "2026-12-13T10:00:00Z") || !strings.Contains(text, "5m ago") || !strings.Contains(text, "deploy in progress") {
		t.Errorf("FormatPause = %q", text)
	}

	// Clearing removes it and reports true; reading is nil again.
	cleared, err = ClearPause(jr, "acme-widgets")
	if err != nil || !cleared {
		t.Fatalf("ClearPause: cleared=%v, err=%v", cleared, err)
	}
	if got, err := ReadPause(jr, "acme-widgets"); err != nil || got != nil {
		t.Fatalf("after ClearPause: %+v, %v", got, err)
	}
}

func TestPauseCorruptFileFailsClosedAndClears(t *testing.T) {
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := jr.File("acme-widgets", ForemanItem, PauseExt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadPause(jr, "acme-widgets"); err == nil || got != nil {
		t.Fatalf("corrupt pause file should error: got=%+v err=%v", got, err)
	}
	// ClearPause still recovers by removing the damaged file.
	if cleared, err := ClearPause(jr, "acme-widgets"); err != nil || !cleared {
		t.Fatalf("ClearPause on corrupt file: cleared=%v err=%v", cleared, err)
	}
}

func TestCheckClaim(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	pause := &Pause{Since: now.Add(-10 * time.Minute), Reason: "maintenance"}

	for _, tc := range []struct {
		name      string
		in        ClaimGateInput
		allow     bool
		stoppedBy string
		remaining int
		wantSub   string
	}{
		{
			name:    "no pause and no budget allows",
			in:      ClaimGateInput{Now: now},
			allow:   true,
			wantSub: "ok",
		},
		{
			name:      "paused blocks claim",
			in:        ClaimGateInput{Paused: pause, Claims: 0, MaxClaims: 5, Until: now.Add(time.Hour), Now: now},
			allow:     false,
			stoppedBy: StopPaused,
			wantSub:   "maintenance",
		},
		{
			name:      "within claim count budget allows and reports remaining",
			in:        ClaimGateInput{Claims: 1, MaxClaims: 3, Now: now},
			allow:     true,
			remaining: 2,
		},
		{
			name:      "at max claims blocks",
			in:        ClaimGateInput{Claims: 3, MaxClaims: 3, Now: now},
			allow:     false,
			stoppedBy: StopMaxClaims,
			wantSub:   "3 of 3",
		},
		{
			name:      "over max claims blocks",
			in:        ClaimGateInput{Claims: 4, MaxClaims: 3, Now: now},
			allow:     false,
			stoppedBy: StopMaxClaims,
			wantSub:   "4 of 3",
		},
		{
			name:      "negative max claims fails closed",
			in:        ClaimGateInput{Claims: 0, MaxClaims: -1, Now: now},
			allow:     false,
			stoppedBy: StopMaxClaims,
		},
		{
			name:    "before end time allows",
			in:      ClaimGateInput{Until: now.Add(time.Minute), Now: now},
			allow:   true,
		},
		{
			name:      "at end time blocks",
			in:        ClaimGateInput{Until: now, Now: now},
			allow:     false,
			stoppedBy: StopUntil,
			wantSub:   "2026-12-13T12:00:00Z",
		},
		{
			name:      "past end time blocks",
			in:        ClaimGateInput{Until: now.Add(-time.Second), Now: now},
			allow:     false,
			stoppedBy: StopUntil,
			wantSub:   "2026-12-13T11:59:59Z",
		},
		{
			name:      "both budgets within limits allows",
			in:        ClaimGateInput{Claims: 2, MaxClaims: 5, Until: now.Add(2 * time.Hour), Now: now},
			allow:     true,
			remaining: 3,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := CheckClaim(tc.in)
			if d.Allow != tc.allow || d.StoppedBy != tc.stoppedBy || d.Remaining != tc.remaining {
				t.Fatalf("got %+v, want allow=%v stoppedBy=%q remaining=%d", d, tc.allow, tc.stoppedBy, tc.remaining)
			}
			if tc.wantSub != "" && !strings.Contains(d.Reason, tc.wantSub) {
				t.Errorf("reason %q does not contain %q", d.Reason, tc.wantSub)
			}
		})
	}
}

func TestParseUntilAndFor(t *testing.T) {
	loc := time.FixedZone("ICT", 7*3600)
	now := time.Date(2026, 12, 13, 22, 0, 0, 0, loc) // 15:00Z

	for _, tc := range []struct {
		spec string
		want time.Time
	}{
		{"2026-12-14T06:00:00Z", time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC)},
		{"2026-12-14T06:00:00+07:00", time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)},
		{"2026-12-14T06:00", time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)},
		{"2026-12-14 06:00", time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)},
		{"23:30", time.Date(2026, 12, 13, 16, 30, 0, 0, time.UTC)}, // later today
		{"06:00", time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)},  // already passed today -> tomorrow 06:00 ICT
		{"22:00", time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)},  // equal to now -> tomorrow 22:00 ICT
	} {
		got, err := ParseUntil(tc.spec, now)
		if err != nil || !got.Equal(tc.want) {
			t.Errorf("ParseUntil(%q) = %v, %v; want %v", tc.spec, got, err, tc.want)
		}
	}

	for _, bad := range []string{"", "tomorrow", "25:00", "2026-13-01T00:00:00Z"} {
		if _, err := ParseUntil(bad, now); err == nil {
			t.Errorf("ParseUntil(%q) succeeded, want error", bad)
		}
	}

	for spec, dur := range map[string]time.Duration{"4h": 4 * time.Hour, "2.5h": 150 * time.Minute, "30m": 30 * time.Minute} {
		got, err := ParseFor(spec, now)
		if err != nil || !got.Equal(now.Add(dur).UTC()) {
			t.Fatalf("ParseFor(%q) = %v, %v; want %v", spec, got, err, now.Add(dur).UTC())
		}
	}
	for _, bad := range []string{"", "0s", "-1h", "four"} {
		if _, err := ParseFor(bad, now); err == nil {
			t.Errorf("ParseFor(%q) succeeded, want error", bad)
		}
	}
}
