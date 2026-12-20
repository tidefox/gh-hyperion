package usage

import (
	"strings"
	"testing"
	"time"
)

// t0 is Thursday 2026-12-17 10:00 UTC. Weekly reset 84h out means halfway through the week
// (pace = share * 0.5); short reset 3h out means 2h of the 5h window have run (elapsed 0.4).
func modesSnap(weeklyUsed, shortUsed float64) Snapshot {
	seen := t0.Add(-2 * time.Minute)
	return makeSnap(t0, weeklyUsed, t0.Add(84*time.Hour), seen, shortUsed, t0.Add(3*time.Hour), seen)
}

func modesPool(extra string) Pool {
	body := "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.70\nwindow_reserve = 0.20\n" + extra
	cfg, err := ParseConfig([]byte(body), "pools.toml")
	if err != nil {
		panic(err)
	}
	return cfg.Pools["claude"]
}

func TestParseConfigModeKeys(t *testing.T) {
	p := modesPool("mode = \"race\"\ntarget = 0.5\nwindow = \"short\"\n[pools.claude.schedule]\ndays = [\"Mon\", \"tue\"]\nstart = \"09:00\"\nend = \"18:30\"\n")
	if p.Mode != ModeRace || p.Target != 0.5 || p.Window != WindowShort {
		t.Fatalf("pool = %+v", p)
	}
	if p.Schedule == nil || p.Schedule.Start != "09:00" || p.Schedule.End != "18:30" || strings.Join(p.Schedule.Days, ",") != "mon,tue" {
		t.Fatalf("schedule = %+v", p.Schedule)
	}

	// Defaults: gradual, weekly, target is the weekly share, always open.
	d := modesPool("").withDefaults()
	if d.Mode != ModeGradual || d.Window != WindowWeekly || d.Target != 0.70 || d.Schedule != nil {
		t.Fatalf("defaults = %+v", d)
	}
	// A short-window pool defaults its target to the window less the reserve.
	if s := modesPool("window = \"short\"\n").withDefaults(); s.Target != 0.80 {
		t.Fatalf("short default target = %v, want 0.80", s.Target)
	}
	// With a target on the weekly period, weekly_share may be omitted.
	cfg, err := ParseConfig([]byte("[pools.claude]\nharness = \"claude\"\nwindow_reserve = 0.2\ntarget = 0.6\n"), "pools.toml")
	if err != nil || cfg.Pools["claude"].WeeklyShare != 0.6 {
		t.Fatalf("target without weekly_share: %+v, %v", cfg.Pools, err)
	}
}

func TestParseConfigRejectsBadModeKeys(t *testing.T) {
	base := "[pools.claude]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = 0.2\n"
	cases := map[string]struct{ body, want string }{
		"unknown mode":             {base + "mode = \"burst\"\n", "unknown mode"},
		"empty mode":               {base + "mode = \"\"\n", "unknown mode"},
		"unknown window":           {base + "window = \"daily\"\n", "unknown window"},
		"target zero":              {base + "target = 0\n", "target"},
		"target above one":         {base + "target = 1.5\n", "target"},
		"unknown sched key":        {base + "[pools.claude.schedule]\nstart = \"09:00\"\nend = \"17:00\"\ntz = \"UTC\"\n", "unknown key"},
		"schedule no end":          {base + "[pools.claude.schedule]\nstart = \"09:00\"\n", "start and end are required"},
		"bad clock":                {base + "[pools.claude.schedule]\nstart = \"9am\"\nend = \"17:00\"\n", "HH:MM"},
		"empty span":               {base + "[pools.claude.schedule]\nstart = \"09:00\"\nend = \"09:00\"\n", "never open"},
		"bad day":                  {base + "[pools.claude.schedule]\ndays = [\"funday\"]\nstart = \"09:00\"\nend = \"17:00\"\n", "unknown day"},
		"short needs weekly_share": {"[pools.claude]\nharness = \"claude\"\nwindow_reserve = 0.2\ntarget = 0.6\nwindow = \"short\"\n", "weekly_share: required"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseConfig([]byte(tc.body), "pools.toml"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("ParseConfig error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

// Gradual with the default numbers is the ADR 0013 pace line: the same decisions, the same
// gate, and a refusal that still says "weekly pace" and "exceeds 35.0% pace".
func TestGradualDefaultsDecideAsBefore(t *testing.T) {
	legacy := Pool{Name: "claude", Harness: "claude", WeeklyShare: 0.70, WindowReserve: 0.20}
	explicit := modesPool("mode = \"gradual\"\ntarget = 0.70\n")
	for _, running := range []int{0, 1, 2} {
		for _, used := range []float64{0, 0.20, 0.21, 0.22, 0.28, 0.281, 0.35, 0.9} {
			for _, short := range []float64{0.10, 0.66, 0.80} {
				snap := modesSnap(used, short)
				want := CheckSnapshot(snap, legacy, running, t0)
				got := CheckSnapshot(snap, explicit, running, t0)
				if got.Allowed != want.Allowed {
					t.Errorf("used %v short %v running %d: allowed %v, want %v", used, short, running, got.Allowed, want.Allowed)
				}
				if !got.Allowed {
					if g, w := got.Refusal(), want.Refusal(); g.Gate != w.Gate || g.Window != w.Window {
						t.Errorf("refusal %v/%v, want %v/%v", g.Gate, g.Window, w.Gate, w.Window)
					}
				}
			}
		}
	}
	res := CheckSnapshot(modesSnap(0.30, 0.10), explicit, 0, t0)
	ref := res.Refusal()
	if ref == nil || ref.Gate != GateWeeklyPace {
		t.Fatalf("refusal = %+v", ref)
	}
	for _, want := range []string{"pool claude", "seven_day", "weekly pace", "mode gradual", "30.0% used", "exceeds 35.0% pace"} {
		if !strings.Contains(ref.Error(), want) {
			t.Errorf("error %q lacks %q", ref.Error(), want)
		}
	}
}

func TestGradualTargetMovesThePaceLine(t *testing.T) {
	// target 0.5 at half the week: pace 0.25. 0.18 + 0.07 fits; 0.19 + 0.07 does not.
	p := modesPool("target = 0.5\n")
	if !CheckSnapshot(modesSnap(0.18, 0.1), p, 0, t0).Allowed {
		t.Error("0.18 + 0.07 within 25% pace should be allowed")
	}
	if CheckSnapshot(modesSnap(0.19, 0.1), p, 0, t0).Allowed {
		t.Error("0.19 + 0.07 over 25% pace should be refused")
	}
}

func TestGradualOnShortWindowPacesThatWindow(t *testing.T) {
	// window = short, default target 0.80, elapsed 0.4 => pace 0.32. 0.25 + 0.07 fits.
	p := modesPool("window = \"short\"\n")
	if res := CheckSnapshot(modesSnap(0.0, 0.25), p, 0, t0); !res.Allowed {
		t.Fatalf("0.25 + 0.07 within 32%% pace: %s", res.Reason)
	}
	res := CheckSnapshot(modesSnap(0.0, 0.26), p, 0, t0)
	ref := res.Refusal()
	if ref == nil || ref.Gate != GateWindowPace || ref.Window != "five_hour" {
		t.Fatalf("refusal = %+v", ref)
	}
	for _, want := range []string{"pool claude", "five_hour", "mode gradual", "26.0% used", "exceeds 32.0% pace"} {
		if !strings.Contains(ref.Error(), want) {
			t.Errorf("error %q lacks %q", ref.Error(), want)
		}
	}
	// The weekly period keeps its own gate: 0.40 used is past the 35% pace line.
	res = CheckSnapshot(modesSnap(0.40, 0.0), p, 0, t0)
	if ref := res.Refusal(); ref == nil || ref.Gate != GateWeeklyPace || strings.Contains(ref.Error(), "mode") {
		t.Fatalf("weekly refusal under a short-governed pool = %+v", ref)
	}
}

func TestRaceClaimsUnderTargetThenRefuses(t *testing.T) {
	// Race ignores the pace line: at 0.40 weekly used the gradual line (0.35) is long past,
	// but target 0.60 leaves room: 0.40 + 0.07 <= 0.60.
	p := modesPool("mode = \"race\"\ntarget = 0.6\n")
	cases := []struct {
		name    string
		used    float64
		running int
		allowed bool
	}{
		{"far under", 0.10, 0, true},
		{"past the gradual line", 0.40, 0, true},
		{"exactly at target", 0.53, 0, true},
		{"just over target", 0.531, 0, false},
		{"one running lane still fits", 0.40, 1, true}, // 0.40 + 2*0.07 = 0.54
		{"two running lanes cross", 0.40, 2, false},    // 0.40 + 3*0.07 = 0.61
		{"at target", 0.60, 0, false},
		{"past target", 0.90, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := CheckSnapshot(modesSnap(tc.used, 0.10), p, tc.running, t0)
			if res.Allowed != tc.allowed {
				t.Fatalf("Allowed = %v, want %v (%s)", res.Allowed, tc.allowed, res.Reason)
			}
			if tc.allowed {
				return
			}
			ref := res.Refusal()
			if ref == nil || ref.Gate != GateRace || ref.Window != "seven_day" {
				t.Fatalf("refusal = %+v", ref)
			}
			for _, want := range []string{"pool claude", "seven_day", "race target", "mode race", "exceeds 60.0% target", "used", "cost"} {
				if !strings.Contains(ref.Error(), want) {
					t.Errorf("error %q lacks %q", ref.Error(), want)
				}
			}
		})
	}
	// After the reset the reading no longer counts: race opens again.
	seen := t0.Add(-2 * time.Minute)
	snap := makeSnap(t0, 0.90, t0.Add(-time.Hour), seen, 0.10, t0.Add(3*time.Hour), seen)
	if res := CheckSnapshot(snap, p, 0, t0); !res.Allowed {
		t.Fatalf("after the reset: %s", res.Reason)
	}
}

func TestRaceOnShortWindowUsesTheShortReading(t *testing.T) {
	p := modesPool("mode = \"race\"\nwindow = \"short\"\ntarget = 0.9\n")
	if res := CheckSnapshot(modesSnap(0.10, 0.80), p, 0, t0); !res.Allowed {
		t.Fatalf("0.80 + 0.07 <= 0.90: %s", res.Reason)
	}
	res := CheckSnapshot(modesSnap(0.10, 0.84), p, 0, t0)
	ref := res.Refusal()
	if ref == nil || ref.Gate != GateRace || ref.Window != "five_hour" || !strings.Contains(ref.Error(), "exceeds 90.0% target") {
		t.Fatalf("refusal = %+v", ref)
	}
}

func TestRaceStaleReadingStillRefuses(t *testing.T) {
	p := modesPool("mode = \"race\"\ntarget = 0.9\n")
	old := t0.Add(-time.Hour)
	snap := makeSnap(t0, 0.10, t0.Add(84*time.Hour), old, 0.10, t0.Add(3*time.Hour), old)
	res := CheckSnapshot(snap, p, 0, t0)
	if res.Allowed || !res.Refusal().Check.Stale {
		t.Fatalf("stale race reading: %+v", res)
	}
}

func TestOffRefusesEveryClaim(t *testing.T) {
	p := modesPool("mode = \"off\"\n")
	for _, used := range []float64{0, 0.10, 0.90} {
		res := CheckSnapshot(modesSnap(used, 0), p, 0, t0)
		ref := res.Refusal()
		if res.Allowed || ref == nil || ref.Gate != GateOff || ref.Pool != "claude" {
			t.Fatalf("used %v: %+v", used, res)
		}
		for _, want := range []string{"pool claude", "seven_day", "(off)", "mode off", "no claims", "used", "70.0% target"} {
			if !strings.Contains(ref.Error(), want) {
				t.Errorf("error %q lacks %q", ref.Error(), want)
			}
		}
	}
	// A missing reading does not hide the mode.
	res := CheckSnapshot(Snapshot{Pool: "claude"}, p, 0, t0)
	if ref := res.Refusal(); res.Allowed || ref == nil || ref.Gate != GateOff || !strings.Contains(ref.Error(), "no reading") {
		t.Fatalf("off with no reading: %+v", res)
	}
}

func TestScheduleClosesEveryMode(t *testing.T) {
	// t0 is Thursday 10:00. Open on weekdays 09:00-17:00 except the window below.
	cases := []struct {
		name     string
		schedule string
		open     bool
	}{
		{"inside", "days = [\"thu\"]\nstart = \"09:00\"\nend = \"17:00\"\n", true},
		{"no days means every day", "start = \"09:00\"\nend = \"17:00\"\n", true},
		{"start is inclusive", "start = \"10:00\"\nend = \"17:00\"\n", true},
		{"end is exclusive", "start = \"08:00\"\nend = \"10:00\"\n", false},
		{"before hours", "start = \"11:00\"\nend = \"17:00\"\n", false},
		{"wrong day", "days = [\"mon\", \"fri\"]\nstart = \"09:00\"\nend = \"17:00\"\n", false},
		{"overnight evening", "days = [\"thu\"]\nstart = \"09:00\"\nend = \"03:00\"\n", true},
		{"overnight morning of the next day", "days = [\"wed\"]\nstart = \"22:00\"\nend = \"11:00\"\n", true},
		{"overnight morning, wrong start day", "days = [\"fri\"]\nstart = \"22:00\"\nend = \"11:00\"\n", false},
	}
	for _, mode := range []string{"gradual", "race"} {
		for _, tc := range cases {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				p := modesPool("mode = \"" + mode + "\"\ntarget = 0.7\n[pools.claude.schedule]\n" + tc.schedule)
				// Plenty of room under both pace and target, so only the schedule can refuse.
				res := CheckSnapshot(modesSnap(0.01, 0.01), p, 0, t0)
				if res.Allowed != tc.open {
					t.Fatalf("Allowed = %v, want %v (%s)", res.Allowed, tc.open, res.Reason)
				}
				if tc.open {
					return
				}
				ref := res.Refusal()
				if ref == nil || ref.Gate != GateSchedule || ref.Pool != "claude" {
					t.Fatalf("refusal = %+v", ref)
				}
				for _, want := range []string{"pool claude", "(schedule)", "mode " + mode, "outside schedule", "1.0% used", "70.0% target"} {
					if !strings.Contains(ref.Error(), want) {
						t.Errorf("error %q lacks %q", ref.Error(), want)
					}
				}
			})
		}
	}
}

func TestScheduleClosesOffAndShortGoverned(t *testing.T) {
	closed := "[pools.claude.schedule]\nstart = \"11:00\"\nend = \"17:00\"\n"
	for _, extra := range []string{"mode = \"off\"\n", "window = \"short\"\n", "mode = \"race\"\nwindow = \"short\"\ntarget = 0.9\n"} {
		res := CheckSnapshot(modesSnap(0.01, 0.01), modesPool(extra+closed), 0, t0)
		ref := res.Refusal()
		if res.Allowed || ref == nil || ref.Gate != GateSchedule {
			t.Fatalf("%q: %+v", extra, res)
		}
		if res.Reason != ref.Error() {
			t.Errorf("pool reason %q != refusal %q", res.Reason, ref.Error())
		}
	}
}

func TestInvalidScheduleOrModeFailsClosed(t *testing.T) {
	snap := modesSnap(0.01, 0.01)
	bad := Pool{Name: "claude", Harness: "claude", WeeklyShare: 0.7, WindowReserve: 0.2, Schedule: &Schedule{Start: "nope", End: "17:00"}}
	if res := CheckSnapshot(snap, bad, 0, t0); res.Allowed || !strings.Contains(res.Reason, "invalid schedule") {
		t.Fatalf("invalid schedule: %+v", res)
	}
	odd := Pool{Name: "claude", Harness: "claude", WeeklyShare: 0.7, WindowReserve: 0.2, Mode: "burst"}
	if res := CheckSnapshot(snap, odd, 0, t0); res.Allowed || !strings.Contains(res.Reason, `unknown mode "burst"`) {
		t.Fatalf("unknown mode: %+v", res)
	}
}

func TestModesApplyThroughCheckHarness(t *testing.T) {
	cfg, err := ParseConfig([]byte("[pools.claude]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = 0.2\nmode = \"off\"\n"), "pools.toml")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := Write(root, "claude", modesSnap(0.01, 0.01).Windows); err != nil {
		t.Fatal(err)
	}
	checks, err := CheckHarness(root, cfg, "claude", 0, t0)
	var ref *RefusalError
	if len(checks) != 1 || !asRefusal(err, &ref) || ref.Gate != GateOff || !strings.Contains(err.Error(), "pool claude") {
		t.Fatalf("checks = %+v, err = %v", checks, err)
	}
}

func asRefusal(err error, target **RefusalError) bool {
	r, ok := err.(*RefusalError)
	if ok {
		*target = r
	}
	return ok
}
