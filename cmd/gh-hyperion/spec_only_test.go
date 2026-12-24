package main

import (
	"strings"
	"testing"
)

func TestClaimRefusesASpecOnlyDriver(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	code, _, errb := hyp("claim", "-C", e.root, "--self", "--harness", "opencode")
	if code != 1 || !strings.Contains(errb, "spec-only") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if w := e.writes(); len(w) != 0 {
		t.Errorf("writes before the refusal: %v", w)
	}
}

func TestCheckSpecOnly(t *testing.T) {
	if err := checkSpecOnly("opencode"); err == nil {
		t.Error("opencode was not refused")
	}
	for _, h := range []string{"claude", "agy"} {
		if err := checkSpecOnly(h); err != nil {
			t.Errorf("%s: %v", h, err)
		}
	}
}

func TestDoctorShowsSpecOnlyDrivers(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	code, out := doctor(t, lane)
	if code != 0 || !strings.Contains(out, "info  opencode: spec-only driver") {
		t.Fatalf("code %d\n%s", code, out)
	}
}
