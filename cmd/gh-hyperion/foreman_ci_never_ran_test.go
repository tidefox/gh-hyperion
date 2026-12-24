package main

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
)

const (
	neverStartedPR = "../../internal/watch/testdata/pr_never_started.json"

	baseNeverRan = `{"__typename": "CheckRun", "name": "test", "status": "COMPLETED", "conclusion": "FAILURE", "startedAt": "2026-12-22T09:00:00Z",
		"checkSuite": {"app": {"slug": "github-actions"}}, "steps": {"totalCount": 0},
		"annotations": {"nodes": [{"message": "The job was not started because of the spending limit"}]}}`
)

func TestTickTakesANeverStartedJobToTheOperatorAndWakesNoLane(t *testing.T) {
	e := newLaneEnv(t)
	now := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })
	e.gh.pr = neverStartedPR
	e.pushed(t, e.commit(t), 7)
	e.beat(t, hook.Beat{Event: "Stop", Time: now})

	s := e.tick(t, "done\n")
	if s.Action != foreman.ActNeedsYou || s.Kind != "ci_infra" || opNames(s) != "hyp:needs-you" {
		t.Fatalf("step %+v (%s)", s, opNames(s))
	}
	if !strings.Contains(s.Reason, "The job was not started because recent account payments have failed") {
		t.Errorf("reason %q", s.Reason)
	}
	if e.gh.logFetches != 0 {
		t.Errorf("read %d logs of jobs that never ran", e.gh.logFetches)
	}
	if code, _, errb := hyp(s.Ops[0].Argv...); code != 0 {
		t.Fatalf("needs-you: code %d, err %q", code, errb)
	}
	if len(e.gh.comments) != 1 || !strings.Contains(e.gh.comments[0], "ci_infra: CI did not run: The job was not started because recent account payments have failed or your spending limit") {
		t.Errorf("comments %q", e.gh.comments)
	}
}

func TestClaimsWaitWithGitHubsReasonWhenTheDefaultBranchNeverRan(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	f := newBaseFake(t)
	f.set(baseNeverRan)

	d := canClaimBase(t, e.root)
	want := "default branch main is red at 0123456789ab: test (failure): The job was not started because of the spending limit"
	if d.Allow || d.StoppedBy != stopBaseRed || d.Reason != want {
		t.Fatalf("decision %+v", d)
	}
}
