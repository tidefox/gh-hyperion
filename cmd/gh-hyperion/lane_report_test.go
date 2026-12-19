package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// recordReportLane gives acme/widgets#31 (lane 2 on the board) a lane record whose worktree is
// sub, a directory inside the project's checkout.
func recordReportLane(t *testing.T, jr *journal.Journal, sub string) {
	t.Helper()
	rec := lanerec.Info{Project: "acme-widgets", Item: "PVTI_claim0102", Worktree: sub, Root: filepath.Dir(filepath.Dir(sub))}
	if err := lanerec.WriteState(jr, rec); err != nil {
		t.Fatal(err)
	}
}

func TestLaneReportMovesToNeedsYouAndJournals(t *testing.T) {
	s, gh, sub, jr := foremanEnv(t)
	recordReportLane(t, jr, sub)
	jr.Append("acme-widgets", "PVTI_claim0102", "claim", nil)

	long := "the toolchain is gone:\n" + strings.Repeat("no go binary ", 60)
	code, out, errb := hyp("lane", "report", "-C", sub, long)
	if code != 0 {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	if set, _ := s.Last("SetStatus"); set.Vars["option"] != "opt_needs_you" || set.Vars["item"] != "PVTI_claim0102" {
		t.Errorf("SetStatus %v", set.Vars)
	}
	if len(gh.comments) != 1 || !strings.Contains(gh.comments[0], "hyperion: needs you (lane 2): blocked: the toolchain is gone: no go binary") {
		t.Fatalf("comments %q", gh.comments)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_claim0102")
	var report, needs bool
	for _, e := range es {
		switch e.Kind {
		case lanerec.KindReport:
			report = true
			r, _ := e.Fields["reason"].(string)
			if strings.Contains(r, "\n") || len(r) == 0 || len(r) > 300+len("...") || !strings.HasSuffix(r, "...") || !strings.HasPrefix(r, "the toolchain is gone: no go binary") {
				t.Errorf("report reason %q: want one capped line", r)
			}
		case lanerec.KindNeedsYou:
			needs = true
			if e.Fields["failure_kind"] != "blocked" {
				t.Errorf("needs_you %+v", e.Fields)
			}
		}
	}
	if !report || !needs {
		t.Fatalf("journal %+v: report %v, needs_you %v", es, report, needs)
	}
}

func TestLaneReportIsNotWokenUntilHandedBack(t *testing.T) {
	_, _, sub, jr := foremanEnv(t)
	recordReportLane(t, jr, sub)
	jr.Append("acme-widgets", "PVTI_claim0102", "claim", nil)
	if code, _, errb := hyp("lane", "report", "-C", sub, "the task is unclear"); code != 0 {
		t.Fatalf("code %d, err %q", code, errb)
	}
	es, _ := jr.Read("acme-widgets", "PVTI_claim0102")
	// The item is in Needs you now: even a red pull request wakes nothing.
	f := foreman.Facts{
		Item:  board.Item{ID: "PVTI_claim0102", Kind: "issue", Status: board.NeedsYou, Lane: "2", Repo: "acme/widgets", Number: 31},
		Local: true, Entries: es, Pane: foreman.PaneAlive, Now: time.Now().Add(time.Hour),
		PR: &watch.Verdict{Verdict: watch.Red, Kind: watch.KindCIFailed, PR: 7, Head: "abc", Repo: "acme/widgets"},
	}
	if st := foreman.Plan(f); st.Action != foreman.ActNone || len(st.Ops) != 0 {
		t.Errorf("a lane in Needs you after a report: action %q, ops %v", st.Action, st.Ops)
	}
	// And a wake of any failure kind is refused until a human hands the lane back.
	if d, err := foreman.Decide(es, "verify_failed"); err != nil || d.Wakes != 0 {
		t.Fatalf("decide: %+v, %v", d, err)
	}
}

func TestLaneReportOutsideALaneRefuses(t *testing.T) {
	s, gh, sub, jr := foremanEnv(t)
	code, out, errb := hyp("lane", "report", "-C", sub, "stuck")
	if code != 1 || out != "" || !strings.Contains(errb, "lane report: not in a lane") || !strings.Contains(errb, "worktree of a claimed lane") {
		t.Fatalf("code %d, out %q, err %q", code, out, errb)
	}
	for _, op := range s.Ops() {
		if op == "SetStatus" {
			t.Errorf("the board was written: %v", s.Ops())
		}
	}
	if len(gh.comments) != 0 {
		t.Errorf("comments %q", gh.comments)
	}
	if es, _ := jr.Read("acme-widgets", "PVTI_claim0102"); len(es) != 0 {
		t.Errorf("journal %+v", es)
	}
}

func TestLaneReportNeedsAReason(t *testing.T) {
	_, _, sub, jr := foremanEnv(t)
	recordReportLane(t, jr, sub)
	for _, args := range [][]string{{"lane", "report", "-C", sub}, {"lane", "report", "-C", sub, "  \n "}} {
		if code, _, _ := hyp(args...); code != 2 {
			t.Errorf("%q: code %d, want 2", args, code)
		}
	}
}

func TestLaneReportBriefNamesIt(t *testing.T) {
	for name, info := range map[string]lanerec.Info{"foreman lane": {}, "operator lane": {Mode: lanerec.ModeOperator}} {
		got := lane.Brief(lane.BriefInput{Lane: info})
		_, end, ok := strings.Cut(got, "## End of turn")
		if !ok || !strings.Contains(end, "hyp lane report") {
			t.Errorf("%s: the End of turn section does not name hyp lane report:\n%s", name, got)
		}
	}
}
