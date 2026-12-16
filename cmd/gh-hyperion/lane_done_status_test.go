package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// statusLaneEnv is a claimed lane with a pushed commit for pull request 7, whose answer from
// GitHub is pr. The board lists the item as In progress.
func statusLaneEnv(t *testing.T, pr string) *laneEnvT {
	t.Helper()
	e := sweepLaneEnv(t)
	e.gh.pr = pr
	e.s.On("SetStatus", "set-status-done.json")
	return e
}

// statusWrites counts the Status writes the board has seen, which include the claim's own.
func statusWrites(s *boardtest.Server) int {
	n := 0
	for _, op := range s.Ops() {
		if op == "SetStatus" {
			n++
		}
	}
	return n
}

// hasLine reports whether out has a line that is exactly want, after its indent.
func hasLine(out, want string) bool {
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) == want {
			return true
		}
	}
	return false
}

func assertMovedToDone(t *testing.T, s *boardtest.Server, before int) {
	t.Helper()
	if got := statusWrites(s); got != before+1 {
		t.Fatalf("Status writes = %d, want %d; board calls: %v", got, before+1, s.Ops())
	}
	set, _ := s.Last("SetStatus")
	if set.Vars["item"] != "PVTI_claim0102" || set.Vars["option"] != "opt_done" {
		t.Errorf("SetStatus vars = %v, want the item moved to opt_done", set.Vars)
	}
}

func assertLaneClosed(t *testing.T, e *laneEnvT) {
	t.Helper()
	if _, err := os.Stat(e.info.Worktree); err == nil {
		t.Error("the worktree was not removed")
	}
	if _, freed := e.s.Last("ClearField"); !freed {
		t.Errorf("the slot was not freed; board calls: %v", e.s.Ops())
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if last := es[len(es)-1]; last.Kind != lane.KindClose {
		t.Errorf("journal ends with %+v, want a close", last)
	}
}

func TestLaneDoneMovesAMergedLanesItemToDone(t *testing.T) {
	e := statusLaneEnv(t, "pr_merged.json")
	before := statusWrites(e.s)

	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	assertMovedToDone(t, e.s, before)
	assertLaneClosed(t, e)
	if !hasLine(out, "status Done") {
		t.Errorf("output lacks %q:\n%s", "status Done", out)
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	if last := es[len(es)-1]; last.Fields["status"] != "Done" {
		t.Errorf("close entry = %+v, want status Done", last)
	}
}

func TestLaneSweepMovesAMergedLanesItemToDone(t *testing.T) {
	e := statusLaneEnv(t, "pr_merged.json")
	before := statusWrites(e.s)

	code, out, errb := hyp("lane", "sweep", "-C", e.root)
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	assertMovedToDone(t, e.s, before)
	assertLaneClosed(t, e)
	if !strings.Contains(out, "closed lane 2 PVTI_claim0102") || !hasLine(out, "status Done") {
		t.Errorf("output does not show the close and its status:\n%s", out)
	}
}

func TestLaneDoneForcedLeavesAMergedLanesStatusAlone(t *testing.T) {
	e := statusLaneEnv(t, "pr_merged.json")
	before := statusWrites(e.s)

	code, out, errb := hyp("lane", "done", "-C", e.root, "--force", "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	if got := statusWrites(e.s); got != before {
		t.Errorf("Status was written (%d writes, want %d)", got, before)
	}
	if strings.Contains(out, "status") {
		t.Errorf("output mentions a status:\n%s", out)
	}
	assertLaneClosed(t, e)
}

func TestLaneDoneWithoutForceLeavesAnOpenPullRequestsItemAlone(t *testing.T) {
	e := statusLaneEnv(t, "pr_mixed.json") // OPEN
	before := statusWrites(e.s)

	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	if got := statusWrites(e.s); got != before {
		t.Errorf("Status was written (%d writes, want %d)", got, before)
	}
	if strings.Contains(out, "status") {
		t.Errorf("output mentions a status:\n%s", out)
	}
}

func TestLaneDoneLeavesAnItemAlreadyDoneAlone(t *testing.T) {
	e := statusLaneEnv(t, "pr_merged.json")
	e.s.Reset("Items").On("Items", "claim-items-done.json")
	before := statusWrites(e.s)

	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	if got := statusWrites(e.s); got != before {
		t.Errorf("Status was written for an item already in Done (%d writes, want %d)", got, before)
	}
	if !strings.Contains(out, "status already Done") {
		t.Errorf("output lacks %q:\n%s", "status already Done", out)
	}
	assertLaneClosed(t, e)
}

func TestLaneDoneReportsAFailedStatusWriteAndStillCloses(t *testing.T) {
	e := statusLaneEnv(t, "pr_merged.json")
	e.s.Reset("SetStatus").OnRaw("SetStatus", 500, `{"errors":[{"message":"boom"}]}`)

	code, out, errb := hyp("lane", "done", "-C", e.root, "PVTI_claim0102")
	if code != 0 {
		t.Fatalf("code %d, want 0 as for any other close; stdout %q, stderr %q", code, out, errb)
	}
	if !strings.Contains(out, "status not set: ") {
		t.Errorf("output lacks %q:\n%s", "status not set: ", out)
	}
	if hasLine(out, "status Done") {
		t.Errorf("output claims the status was set:\n%s", out)
	}
	assertLaneClosed(t, e)
	if (lane.Repo{Dir: e.root}).BranchExists(context.Background(), e.info.Branch) {
		t.Error("the merged branch was not deleted")
	}
	es, _ := e.jr.Read("acme-widgets", "PVTI_claim0102")
	last := es[len(es)-1]
	if msg, _ := last.Fields["status_error"].(string); msg == "" || last.Fields["status"] != nil {
		t.Errorf("close entry = %+v, want a status_error and no status", last.Fields)
	}
}
