package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// commands.scan gets HYPERION_SCAN_KIND, which hyp sets for it, and no other HYPERION_
// variable from the lane.
func TestScanTextSeesOnlyItsOwnHyperionVariable(t *testing.T) {
	root := t.TempDir()
	a := parseScanAdapter(t, `cat > text.txt; env > env.txt`)
	t.Setenv("HYPERION_HARNESS", "claude-code")
	t.Setenv("HYPERION_MODEL", "some-model")
	t.Setenv("HYPERION_MAX_LANES", "4")
	t.Setenv("SCAN_KEEP", "yes")
	if err := scanText(context.Background(), root, a, "pr_body", "text"); err != nil {
		t.Fatal(err)
	}
	env := readFile(t, filepath.Join(root, "env.txt"))
	hyperion := hyperionLines(env)
	if len(hyperion) != 1 || hyperion[0] != "HYPERION_SCAN_KIND=pr_body" {
		t.Errorf("the scan saw %v, want only HYPERION_SCAN_KIND=pr_body", hyperion)
	}
	if !strings.Contains(env, "SCAN_KEEP=yes") {
		t.Error("the scan lost the rest of the environment")
	}
}
