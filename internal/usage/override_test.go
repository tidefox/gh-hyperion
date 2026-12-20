package usage

import (
	"os"
	"strings"
	"testing"
	"time"
)

func testOverride(mode string, from time.Time, d time.Duration) Override {
	return Override{Pool: "claude", Mode: mode, SetAt: from, Until: from.Add(d)}
}

func TestOverrideRoundTripAndJournal(t *testing.T) {
	root := t.TempDir()
	o := testOverride(ModeRace, t0, 2*time.Hour)
	o.Target = 0.9
	o.Window = WindowShort
	if err := SetOverride(root, o); err != nil {
		t.Fatal(err)
	}
	got, ok, err := ReadOverride(root, "claude")
	if err != nil || !ok || got.Mode != ModeRace || got.Target != 0.9 || got.Window != WindowShort || !got.Until.Equal(o.Until) {
		t.Fatalf("read = %+v, %v, %v", got, ok, err)
	}
	es := paceEntries(t, root, ShadowHostProject, ShadowHostItem)
	if len(es) != 1 || es[0].Kind != KindOverrideSet || es[0].Fields["pool"] != "claude" || es[0].Fields["mode"] != ModeRace {
		t.Fatalf("journal = %+v", es)
	}
	cleared, err := ClearOverride(root, "claude", t0.Add(time.Minute))
	if err != nil || !cleared {
		t.Fatalf("clear = %v, %v", cleared, err)
	}
	if _, ok, _ := ReadOverride(root, "claude"); ok {
		t.Fatal("override still there after clear")
	}
	if es := paceEntries(t, root, ShadowHostProject, ShadowHostItem); len(es) != 2 || es[1].Kind != KindOverrideClear {
		t.Fatalf("journal after clear = %+v", es)
	}
	// Clearing nothing journals nothing.
	if cleared, err := ClearOverride(root, "claude", t0); err != nil || cleared {
		t.Fatalf("second clear = %v, %v", cleared, err)
	}
	if es := paceEntries(t, root, ShadowHostProject, ShadowHostItem); len(es) != 2 {
		t.Fatalf("clearing nothing journaled: %+v", es)
	}
}

func TestOverrideValidation(t *testing.T) {
	root := t.TempDir()
	cases := map[string]Override{
		"unknown mode":   testOverride("burst", t0, time.Hour),
		"over a day":     testOverride(ModeOff, t0, MaxOverride+time.Minute),
		"no duration":    testOverride(ModeOff, t0, 0),
		"target over 1":  {Pool: "claude", Mode: ModeRace, Target: 1.5, SetAt: t0, Until: t0.Add(time.Hour)},
		"unknown window": {Pool: "claude", Mode: ModeRace, Window: "daily", SetAt: t0, Until: t0.Add(time.Hour)},
		"bad pool":       {Pool: "Claude!", Mode: ModeOff, SetAt: t0, Until: t0.Add(time.Hour)},
	}
	for name, o := range cases {
		if err := SetOverride(root, o); err == nil {
			t.Errorf("%s: SetOverride accepted %+v", name, o)
		}
	}
	if err := SetOverride(root, testOverride(ModeOff, t0, MaxOverride)); err != nil {
		t.Errorf("exactly 24h must be allowed: %v", err)
	}
}

func TestGateUsesOverrideUntilItExpires(t *testing.T) {
	root := t.TempDir()
	writeShadowSnap(t, root, 0.40) // gradual: 0.40 + 0.07 is past the 0.35 pace, so refused
	pool := shadowCfg(t, "max_age = \"3h\"\n").Pools["claude"]
	if c := CheckPool(root, pool, 0, t0); c.Allowed {
		t.Fatalf("configured gradual should refuse: %+v", c)
	}
	if err := SetOverride(root, testOverride(ModeRace, t0, time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Race up to the weekly share of 0.70 admits 0.40 + 0.07.
	if c := CheckPool(root, pool, 0, t0.Add(time.Minute)); !c.Allowed || c.Pool.Mode != ModeRace {
		t.Fatalf("race override should admit: %+v", c)
	}
	// An override of off refuses a pool that would otherwise admit.
	writeShadowSnap(t, root, 0.10)
	if err := SetOverride(root, testOverride(ModeOff, t0, time.Hour)); err != nil {
		t.Fatal(err)
	}
	c := CheckPool(root, pool, 0, t0.Add(time.Minute))
	if c.Allowed || !strings.Contains(c.Reason, "mode off") {
		t.Fatalf("off override should refuse: %+v", c)
	}
	// At Until the override has lapsed: the configured gradual mode admits 0.10 + 0.07.
	if c := CheckPool(root, pool, 0, t0.Add(time.Hour)); !c.Allowed || c.Pool.Mode != ModeGradual {
		t.Fatalf("lapsed override must fall back to pools.toml: %+v", c)
	}
	if c := CheckPool(root, pool, 0, t0.Add(59*time.Minute)); c.Allowed {
		t.Fatalf("one minute before Until the override still holds: %+v", c)
	}
}

func TestDamagedOverrideRefusesAndNeverLapsToPlenty(t *testing.T) {
	root := t.TempDir()
	writeShadowSnap(t, root, 0.10)
	pool := shadowCfg(t, "max_age = \"3h\"\n").Pools["claude"]
	p, err := OverridePath(root, "claude")
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"not json":     "{",
		"unknown mode": `{"pool":"claude","mode":"burst","set_at":"2026-12-17T10:00:00Z","until":"2026-12-17T11:00:00Z"}`,
		"other pool":   `{"pool":"agy","mode":"off","set_at":"2026-12-17T10:00:00Z","until":"2026-12-17T11:00:00Z"}`,
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		c := CheckPool(root, pool, 0, t0)
		if c.Allowed || !strings.Contains(c.Reason, "pace override") {
			t.Errorf("%s: damaged override must refuse, got %+v", name, c)
		}
	}
}

func TestOverrideWindowChangeDropsTheOtherPeriodsTarget(t *testing.T) {
	pool := shadowCfg(t, "target = 0.6\n").Pools["claude"]
	short := applyOverride(pool, Override{Mode: ModeRace, Window: WindowShort}).withDefaults()
	if short.Window != WindowShort || short.Target != 0.80 {
		t.Fatalf("short override = window %s target %v, want short and the 0.80 default", short.Window, short.Target)
	}
	same := applyOverride(pool, Override{Mode: ModeRace, Window: WindowWeekly}).withDefaults()
	if same.Target != 0.6 {
		t.Fatalf("same-window override changed the target to %v", same.Target)
	}
	named := applyOverride(pool, Override{Mode: ModeRace, Window: WindowShort, Target: 0.5}).withDefaults()
	if named.Target != 0.5 {
		t.Fatalf("named target lost: %v", named.Target)
	}
}
