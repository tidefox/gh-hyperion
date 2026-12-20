package foreman

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

func TestHaltSetReadClearIsApartFromPause(t *testing.T) {
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := at
	if h, err := ReadHalt(jr, "acme-widgets"); err != nil || h != nil {
		t.Fatalf("no halt yet: %+v, %v", h, err)
	}
	h, err := SetHalt(jr, "acme-widgets", "  freeze\n now ", now)
	if err != nil || h.Reason != "freeze now" || !h.Since.Equal(now) {
		t.Fatalf("SetHalt: %+v, %v", h, err)
	}
	if p, err := ReadPause(jr, "acme-widgets"); err != nil || p != nil {
		t.Fatalf("a halt is not a pause: %+v, %v", p, err)
	}
	got, err := ReadHalt(jr, "acme-widgets")
	if err != nil || got == nil || got.Reason != "freeze now" {
		t.Fatalf("ReadHalt: %+v, %v", got, err)
	}
	if s := FormatHalt(*got, now.Add(time.Hour)); !strings.HasPrefix(s, "halted since ") || !strings.Contains(s, "(1h") || !strings.HasSuffix(s, ": freeze now") {
		t.Errorf("FormatHalt = %q", s)
	}
	if ok, err := ClearHalt(jr, "acme-widgets"); err != nil || !ok {
		t.Fatalf("ClearHalt: %v, %v", ok, err)
	}
	if ok, err := ClearHalt(jr, "acme-widgets"); err != nil || ok {
		t.Fatalf("second ClearHalt: %v, %v", ok, err)
	}
}

func TestCheckClaimHaltComesFirst(t *testing.T) {
	now := at
	h := &Pause{Since: now, Reason: "freeze"}
	d := CheckClaim(ClaimGateInput{Halted: h, Paused: &Pause{Since: now}, Claims: 9, MaxClaims: 1, Now: now})
	if d.Allow || d.StoppedBy != StopHalted || d.Halted == nil || !strings.HasPrefix(d.Reason, "halted") {
		t.Fatalf("%+v", d)
	}
	// A halt is still a gate that opens: the foreman keeps the claim it owes.
	if c := CheckStartClaim(StartClaimInput{Running: 0, MaxLanes: 2, Gate: d}); !c.ClaimOnStart {
		t.Errorf("a halted start must keep its claim for resume: %+v", c)
	}
}

// A halt leaves every lane alone, whatever its pane or CI says; a merge still closes it.
func TestPlanHaltHoldsEveryLaneButStillClosesAMerge(t *testing.T) {
	halted := ClaimGateInput{Halted: &Pause{Since: at, Reason: "freeze"}, Now: at.Add(time.Hour)}
	for name, mod := range map[string]func(*Facts){
		"red CI":           func(f *Facts) { f.PR = verdict(watch.Red, "ci_failed") },
		"unpushed commits": func(f *Facts) { f.Pushed = "" },
		"green CI":         func(f *Facts) { f.PR = verdict(watch.Green, "") },
		"choked":           func(f *Facts) { f.Choke = Choke{State: StateChoked, Reason: "still"} },
	} {
		t.Run(name, func(t *testing.T) {
			s := Plan(facts(mod, func(f *Facts) { f.ClaimGate = halted }))
			if s.Action != ActNone || len(s.Ops) != 0 || s.Record != nil || !strings.Contains(s.Reason, "halted") {
				t.Fatalf("%+v", s)
			}
		})
	}
	s := Plan(facts(func(f *Facts) {
		f.PR = verdict(watch.Merged, "")
		f.ClaimGate = halted
	}))
	if s.Action != ActClose || s.ClaimNext || s.ClaimBlocked != StopHalted {
		t.Fatalf("a merged lane closes with no claim: %+v", s)
	}
}
