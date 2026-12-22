package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/tidefox/gh-hyperion/internal/usage"
)

func testPools() []PacePool {
	return []PacePool{{
		Name: "main", Harness: "claude", Mode: usage.ModeGradual, Window: usage.WindowWeekly, Target: 0.7,
		MaxAge: 15 * time.Minute, ConfigMode: usage.ModeGradual,
		Readings: []PaceReading{
			{Window: "five_hour", Used: 0.10, Age: time.Minute, ResetsAt: testNow.Add(time.Hour)},
			{Window: "seven_day", Used: 0.34, Age: time.Minute, ResetsAt: testNow.Add(72 * time.Hour)},
		},
	}}
}

// run delivers a command's messages, and those of a batch.
func run(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			m = run(m, c)
		}
		return m
	}
	return send(m, msg)
}

// paceOn is a Model with the panel open over pools; now moves the clock.
func paceOn(t *testing.T, f *fakeHyp, pools []PacePool, now *time.Time) Model {
	t.Helper()
	sim, err := json.Marshal(usage.SimReport{Pools: []usage.SimPool{{Pool: "main", Window: "seven_day", Modes: []usage.SimModeResult{
		{Mode: usage.ModeGradual, Target: 0.7, Allowed: 3, Curve: []usage.SimPoint{{Time: testNow, Actual: 0.34, Simulated: 0.30}}},
		{Mode: usage.ModeRace, Target: 0.7, Allowed: 4, Curve: []usage.SimPoint{{Time: testNow, Actual: 0.34, Simulated: 0.34}}},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	m := New(Options{
		Theme: NewTheme(PlainGlyphs()), Now: func() time.Time { return *now },
		Pace: func(time.Time) ([]PacePool, error) { return pools, nil },
		Exec: func(args []string) (string, error) {
			if len(args) > 1 && args[1] == "simulate" {
				return string(sim), nil
			}
			f.calls = append(f.calls, args)
			return f.out, f.err
		},
	})
	t.Cleanup(m.Close)
	m = send(m, tea.WindowSizeMsg{Width: 100, Height: 40})
	m = send(m, viewMsg{v: testView(), changed: true})
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	return run(next.(Model), cmd)
}

func TestPaceShowsModeReadingsAndReplay(t *testing.T) {
	now := testNow
	out := plain(paceOn(t, &fakeHyp{}, testPools(), &now))
	for _, want := range []string{"pool main", "mode gradual, target 70% of weekly", "enforcing", "34% used, read 1m ago", "replay of past claims under gradual at 70%", "30% (34%)"} {
		if !strings.Contains(out, want) {
			t.Errorf("panel lacks %q:\n%s", want, out)
		}
	}
}

// The risk: a reading that says nothing about the present must not look like room left.
func TestPaceNeverShowsAnOldOrMissingReadingAsPlenty(t *testing.T) {
	now := testNow
	pools := testPools()
	pools[0].Shadow = true
	pools[0].Readings = []PaceReading{
		{Window: "five_hour", Used: 0, Age: 3 * time.Hour, ResetPassed: true},
		{Window: "seven_day", Missing: true},
	}
	out := plain(paceOn(t, &fakeHyp{}, pools, &now))
	for _, want := range []string{"reset since it was read 3h ago: use is unknown", "no reading: use is unknown", "shadow (not enforced)"} {
		if !strings.Contains(out, want) {
			t.Errorf("panel lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "0% used") {
		t.Errorf("an unknown use is drawn as none:\n%s", out)
	}

	// A reading goes stale, and then its window resets, with the panel open and not read again.
	m := paceOn(t, &fakeHyp{}, testPools(), &now)
	now = testNow.Add(20 * time.Minute)
	if out = plain(m); !strings.Contains(out, "stale, 21m old: last read 34% used") {
		t.Errorf("the reading did not age:\n%s", out)
	}
	now = testNow.Add(2 * time.Hour)
	if out = plain(m); !strings.Contains(out, "reset since it was read") || strings.Contains(out, "10% used") {
		t.Errorf("the reset did not show:\n%s", out)
	}
}

func TestPaceControlsRunHypPaceOnlyAfterYes(t *testing.T) {
	now := testNow
	f := &fakeHyp{}
	m := press(paceOn(t, f, testPools(), &now), "m", "l", "d")
	if out := plain(m); !strings.Contains(out, "under race at 70%") {
		t.Errorf("the replay does not follow the mode:\n%s", out)
	}
	m = press(m, "enter")
	want := []string{"pace", "main", "race", "--to", "75", "--window", "weekly", "--for", "4h"}
	if m = press(m, "enter", "x"); len(f.calls) != 0 || !strings.Contains(plain(m), commandLine(want)) {
		t.Fatalf("ran before y, or the command is not shown:\n%s", plain(m))
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	m = run(next.(Model), cmd)
	if len(f.calls) != 1 || !slices.Equal(f.calls[0], want) {
		t.Fatalf("ran %q, want %q", f.calls, want)
	}
	if m = press(m, "esc"); !strings.Contains(plain(m), "pool main") {
		t.Errorf("not back on the panel:\n%s", plain(m))
	}
	// Off takes no target.
	got := press(m, "m", "m", "enter")
	if want := []string{"pace", "main", "off", "--for", "4h"}; !slices.Equal(got.palette.args, want) {
		t.Errorf("off: %q, want %q", got.palette.args, want)
	}
}

func TestPaceClickSetsModeAndTarget(t *testing.T) {
	now := testNow
	m := paceOn(t, &fakeHyp{}, testPools(), &now)
	hit := func(control string) {
		t.Helper()
		m.View()
		for n := 0; n < 200 && m.zone.Get(paceID(control)).IsZero(); n++ {
			time.Sleep(time.Millisecond)
		}
		z := m.zone.Get(paceID(control))
		if z.IsZero() {
			t.Fatalf("%s has no zone:\n%s", control, plain(m))
		}
		m = send(m, tea.MouseMsg{X: z.StartX, Y: z.StartY, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	}
	hit("mode:race")
	hit("to:40")
	hit("for:4")
	hit("set")
	want := []string{"pace", "main", "race", "--to", "40", "--window", "weekly", "--for", "24h"}
	if m.palette.step != paletteConfirm || !slices.Equal(m.palette.args, want) {
		t.Errorf("args = %q, want %q", m.palette.args, want)
	}
}

func TestPaceReaderReadsThePoolsAndOverride(t *testing.T) {
	root, cfg := t.TempDir(), t.TempDir()
	toml := "[pools.main]\nharness = \"claude\"\nweekly_share = 0.7\nwindow_reserve = 0.2\nshadow = true\n"
	if err := os.WriteFile(filepath.Join(cfg, "pools.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	read := PaceReader(root, cfg)
	pools, err := read(testNow)
	if err != nil || len(pools) != 1 {
		t.Fatalf("pools = %+v, %v", pools, err)
	}
	p := pools[0]
	if !p.Shadow || p.Mode != usage.ModeGradual || len(p.Readings) != 2 || !p.Readings[0].Missing || !p.Readings[1].Missing {
		t.Errorf("no snapshot: %+v", p)
	}
	o := usage.Override{Pool: "main", Mode: usage.ModeRace, Target: 0.5, SetAt: testNow, Until: testNow.Add(time.Hour)}
	if err := usage.SetOverride(root, o); err != nil {
		t.Fatal(err)
	}
	pools, err = read(testNow.Add(time.Minute))
	if err != nil || pools[0].Mode != usage.ModeRace || pools[0].Target != 0.5 || pools[0].ConfigMode != usage.ModeGradual || pools[0].Until.IsZero() {
		t.Errorf("override: %+v, %v", pools, err)
	}
	if err := os.WriteFile(filepath.Join(root, "pace-main.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if pools, _ = read(testNow); pools[0].Unknown == "" {
		t.Error("a damaged override reads as the configured mode")
	}
}
