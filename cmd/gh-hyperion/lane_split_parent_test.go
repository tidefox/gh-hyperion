package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

func TestLaneDoneMovesASplitParentWithItsLastPartMerged(t *testing.T) {
	e := statusLaneEnv(t, "pr_merged.json")
	b, err := os.ReadFile(filepath.Join(boardtest.Dir(), "claim-items-done.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Item 0103, Ready, becomes the parent that 0102, the merged lane's item, was split from.
	items := strings.Replace(string(b), `"body": "Body text.\n\n`+"```"+`hyperion\npaths = [\"docs\"]`,
		`"body": "Split into: PVTI_claim0102 (widget export)\n\n`+"```"+`hyperion\npaths = [\"docs\"]`, 1)
	if items == string(b) {
		t.Fatal("the fixture no longer has the body this test rewrites")
	}
	e.s.Reset("Items").OnRaw("Items", 200, items)
	before := statusWrites(e.s)

	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	set, _ := e.s.Last("SetStatus")
	if statusWrites(e.s) != before+1 || set.Vars["item"] != "PVTI_claim0103" || set.Vars["option"] != "opt_done" {
		t.Fatalf("want the parent moved to Done, got %v; output:\n%s", set.Vars, out)
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if es[len(es)-1].Fields["parents_done"] == nil {
		t.Errorf("close entry = %+v, want parents_done", es[len(es)-1].Fields)
	}
}
