package main

import (
	"strings"
	"testing"
)

func TestClaimRefusesCodex(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	code, _, errb := hyp("claim", "-C", e.root, "--self", "--harness", "codex")
	if code != 1 || !strings.Contains(errb, "spec-only") {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if w := e.writes(); len(w) != 0 {
		t.Errorf("writes before the refusal: %v", w)
	}
}

func TestDoctorShowsCodex(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	code, out := doctor(t, lane)
	if code != 0 || !strings.Contains(out, "info  codex: spec-only driver") {
		t.Fatalf("code %d\n%s", code, out)
	}
}
