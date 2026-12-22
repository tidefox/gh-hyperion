package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// slotsEnv is a project whose adapter allows 4 lanes and whose host overlay sets lanes = 2,
// the setup hyp status reads as 2 slots.
func slotsEnv(t *testing.T) *nextEnv {
	t.Helper()
	e := newNextEnv(t)
	overlay := overlayHost(t)
	adapterBody := strings.Replace(claimAdapter, "max_lanes = 2", "max_lanes = 4", 1)
	if err := os.WriteFile(filepath.Join(e.root, ".hyperion.toml"), []byte(adapterBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, []byte("[host]\nlanes = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestBriefMeCountsSlotsWithTheHostOverlay(t *testing.T) {
	e := slotsEnv(t)
	e.setItems(boardIssue("PVTI_ready", "Ready", "feat: first thing", "", "P0", "", 1))

	out, b := e.brief("--json", "--peek")
	if b.Board.MaxLanes != 2 {
		t.Fatalf("board.max_lanes = %d, want 2 (host.lanes)", b.Board.MaxLanes)
	}
	text, _ := e.brief("--peek")
	if !strings.Contains(text, "No lanes (0/2 slots).") {
		t.Errorf("brief text lacks 0/2 slots:\n%s\n%s", text, out)
	}
	if len(b.Next) == 0 || !strings.Contains(b.Next[0].Why, "2 of 2 lane slots free") {
		t.Errorf("next = %+v, want the claim to count 2 slots", b.Next)
	}
}

func TestBriefMeLaneWidthFollowsStatusPrecedence(t *testing.T) {
	e := slotsEnv(t)
	e.setItems()

	t.Setenv("HYPERION_MAX_LANES", "3")
	if _, b := e.brief("--json", "--peek"); b.Board.MaxLanes != 3 {
		t.Errorf("with the environment at 3: max_lanes = %d, want 3", b.Board.MaxLanes)
	}
	if _, b := e.brief("--json", "--peek", "--max-lanes", "1"); b.Board.MaxLanes != 1 {
		t.Errorf("with --max-lanes 1: max_lanes = %d, want 1", b.Board.MaxLanes)
	}

	t.Setenv("HYPERION_MAX_LANES", "")
	if _, b := e.brief("--json", "--peek"); b.Board.MaxLanes != 2 {
		t.Errorf("with the overlay only: max_lanes = %d, want 2", b.Board.MaxLanes)
	}
	if err := os.Remove(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "hyperion", "acme-widgets.toml")); err != nil {
		t.Fatal(err)
	}
	if _, b := e.brief("--json", "--peek"); b.Board.MaxLanes != 4 {
		t.Errorf("with no overlay: max_lanes = %d, want 4 (adapter)", b.Board.MaxLanes)
	}
}

// A width above the project's ceiling is refused, as hyp status refuses it, not shown.
func TestBriefMeRefusesAWidthAboveTheCeiling(t *testing.T) {
	e := slotsEnv(t)
	e.setItems()
	code, _, errb := hyp("brief", "--me", "-C", e.root, "--max-lanes", "9")
	if code != 1 || !strings.Contains(errb, "exceeds project.max_lanes (4)") {
		t.Errorf("code %d, stderr %q, want 1 and the ceiling named", code, errb)
	}
}
