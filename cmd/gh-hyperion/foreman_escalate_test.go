package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

func claimRoutedLaneEnv(t *testing.T, flagModel string) *laneEnvT {
	t.Helper()
	body := routeBody("feat", "routine", []string{"internal/export"})
	readyDoc := claimItemsDoc(routeIssueNode("PVTI_claim0102", "feat(export): Small task", "P0", "S", 31, body))
	e := newClaimEnv(t, claimModelsAdapter, "claim-items.json", func(s *boardtest.Server) {
		writeOps(s)
		s.Reset("Items").OnRaw("Items", 200, readyDoc)
	})
	gh := newFakeGitHub(t)
	t.Setenv("HYPERION_MODEL", "")
	code, out, errb := hyp("claim", "-C", e.root, "--model", flagModel)
	if code != 0 {
		t.Fatalf("claim --model %s: code %d, stderr %q", flagModel, code, errb)
	}
	var info lane.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("unmarshal claim: %v in %q", err, out)
	}
	e.s.On("Items", "claim-items-running.json").On("SetStatus", "set-status-needs-you.json")
	return &laneEnvT{claimEnv: e, gh: gh, info: info}
}

func TestForemanRoutedLaneEscalatesOnSecondRedCI(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	setClaimClock(t, now)
	e := claimRoutedLaneEnv(t, "auto")
	if !e.info.Routed || e.info.ModelClass != "small" || e.info.Model != "claude-haiku-4-5" {
		t.Fatalf("claimed = %+v, want routed small claude-haiku-4-5", e.info)
	}

	// 1st red CI run: tick wakes without escalating.
	head1 := e.commit(t)
	e.pushed(t, head1, 7)
	setClaimClock(t, now.Add(10*time.Minute))
	e.beat(t, hook.Beat{Event: "Stop", Time: now.Add(9 * time.Minute)})
	s1 := e.tick(t, "alive", "done\n")
	if s1.Action != foreman.ActWake || s1.Kind != watch.KindCIFailed || s1.Escalation != nil {
		t.Fatalf("1st red CI = %+v, want wake without escalation", s1)
	}
	// Run the wake-decision op to record wake 1 of 2.
	for _, op := range s1.Ops {
		if op.Op == "hyp" && len(op.Argv) > 0 && op.Argv[0] == "wake-decision" {
			if code, _, errb := hyp(op.Argv...); code != 0 {
				t.Fatalf("wake-decision: code %d, err %q", code, errb)
			}
		}
	}

	// 2nd red CI run: tick escalates small -> medium!
	head2 := e.commit(t)
	e.pushed(t, head2, 7)
	setClaimClock(t, now.Add(20*time.Minute))
	e.beat(t, hook.Beat{Event: "Stop", Time: now.Add(19 * time.Minute)})
	s2 := e.tick(t, "alive", "done\n")
	if s2.Action != foreman.ActEscalate || s2.Kind != watch.KindCIFailed || s2.Escalation == nil {
		t.Fatalf("2nd red CI = %+v, want escalate", s2)
	}
	if s2.Escalation.FromClass != "small" || s2.Escalation.ToClass != "medium" || s2.Escalation.ToModel != "claude-sonnet-5-5" {
		t.Fatalf("escalation = %+v, want small -> medium (claude-sonnet-5-5)", s2.Escalation)
	}

	// Execute hyp ops from the escalate step (hyp lane escalate, hyp brief).
	var ranEscalate, ranBrief, sawFreshReopen bool
	for _, op := range s2.Ops {
		switch op.Op {
		case "hyp":
			if code, _, errb := hyp(op.Argv...); code != 0 {
				t.Fatalf("hyp %v: code %d, err %q", op.Argv, code, errb)
			}
			if len(op.Argv) >= 2 && op.Argv[0] == "lane" && op.Argv[1] == "escalate" {
				ranEscalate = true
			}
			if len(op.Argv) >= 1 && op.Argv[0] == "brief" {
				ranBrief = true
			}
		case "reopen":
			if op.Fresh {
				sawFreshReopen = true
			}
		}
	}
	if !ranEscalate || !ranBrief || !sawFreshReopen {
		t.Fatalf("ops executed: escalate=%v brief=%v freshReopen=%v; ops=%+v", ranEscalate, ranBrief, sawFreshReopen, s2.Ops)
	}

	// Verify state record updated to medium + claude-sonnet-5-5.
	rec, err := lanerec.ReadState(e.jr, "acme-widgets", e.info.Item)
	if err != nil {
		t.Fatal(err)
	}
	if rec.ModelClass != "medium" || rec.Model != "claude-sonnet-5-5" || !rec.Routed {
		t.Fatalf("lane record after escalate = %+v, want medium / claude-sonnet-5-5 / routed", rec)
	}
	if rec.Launch.Env["HYPERION_MODEL"] != "claude-sonnet-5-5" || !contains(rec.Launch.Argv, "claude-sonnet-5-5") {
		t.Errorf("launch not updated: %+v", rec.Launch)
	}

	// Verify journal recorded escalate with reason.
	entries, err := e.jr.Read("acme-widgets", e.info.Item)
	if err != nil {
		t.Fatal(err)
	}
	var foundEsc bool
	for _, en := range entries {
		if en.Kind == lanerec.KindEscalate {
			foundEsc = true
			if en.Fields["from_class"] != "small" || en.Fields["to_class"] != "medium" || en.Fields["to_model"] != "claude-sonnet-5-5" {
				t.Errorf("escalate fields = %+v", en.Fields)
			}
			if reason, _ := en.Fields["reason"].(string); !strings.Contains(reason, "red in CI twice") {
				t.Errorf("escalate reason = %q", reason)
			}
		}
	}
	if !foundEsc {
		t.Fatalf("no escalate journal entry in %+v", entries)
	}

	// Verify rewritten brief mentions the escalation in History.
	briefBytes, err := os.ReadFile(filepath.Join(e.info.Worktree, ".hyperion", "brief.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(briefBytes), "escalate:") {
		t.Errorf("brief missing escalate history entry:\n%s", string(briefBytes))
	}
}

func TestForemanRoutedLaneEscalatesOutOfChokeWakes(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	setClaimClock(t, now)
	e := claimRoutedLaneEnv(t, "auto")
	e.jr.Now = func() time.Time { return clock() }

	// Spend both choke wakes after ClaimGrace.
	setClaimClock(t, now.Add(10*time.Minute))
	if _, err := e.jr.Append("acme-widgets", e.info.Item, lanerec.KindWake, map[string]any{"failure_kind": foreman.KindChoked, "n": 1}); err != nil {
		t.Fatal(err)
	}
	setClaimClock(t, now.Add(20*time.Minute))
	if _, err := e.jr.Append("acme-widgets", e.info.Item, lanerec.KindWake, map[string]any{"failure_kind": foreman.KindChoked, "n": 2}); err != nil {
		t.Fatal(err)
	}
	// Pane exited after both choke wakes are spent -> escalates small -> medium!
	setClaimClock(t, now.Add(35*time.Minute))
	s := e.tick(t, "exited", "stalled\n")
	if s.Action != foreman.ActEscalate || s.Kind != foreman.KindChoked || s.Escalation == nil {
		t.Fatalf("out of choke wakes = %+v, want escalate/choked", s)
	}
	if s.Escalation.FromClass != "small" || s.Escalation.ToClass != "medium" || s.Escalation.ToModel != "claude-sonnet-5-5" {
		t.Fatalf("escalation = %+v", s.Escalation)
	}
}

func TestForemanPinnedLaneNeverEscalatesEndToEnd(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	setClaimClock(t, now)
	e := claimRoutedLaneEnv(t, "claude-haiku-4-5")
	e.jr.Now = func() time.Time { return clock() }
	if e.info.Routed || e.info.ModelClass != lanerec.ModelClassPinned {
		t.Fatalf("claimed = %+v, want pinned unrouted", e.info)
	}

	head := e.commit(t)
	e.pushed(t, head, 7)

	// Record 1 prior ci_failed wake: 2nd red CI on a pinned lane still wakes (never escalates).
	setClaimClock(t, now.Add(5*time.Minute))
	if _, err := e.jr.Append("acme-widgets", e.info.Item, lanerec.KindWake, map[string]any{"failure_kind": watch.KindCIFailed, "n": 1}); err != nil {
		t.Fatal(err)
	}
	setClaimClock(t, now.Add(15*time.Minute))
	e.beat(t, hook.Beat{Event: "Stop", Time: now.Add(14 * time.Minute)})
	s1 := e.tick(t, "alive", "done\n")
	if s1.Action != foreman.ActWake || s1.Escalation != nil {
		t.Fatalf("pinned 2nd red CI = %+v, want normal wake", s1)
	}

	// Record 2nd ci_failed wake: 3rd red CI on a pinned lane goes to Needs you.
	setClaimClock(t, now.Add(20*time.Minute))
	if _, err := e.jr.Append("acme-widgets", e.info.Item, lanerec.KindWake, map[string]any{"failure_kind": watch.KindCIFailed, "n": 2}); err != nil {
		t.Fatal(err)
	}
	setClaimClock(t, now.Add(25*time.Minute))
	e.beat(t, hook.Beat{Event: "Stop", Time: now.Add(24 * time.Minute)})
	s2 := e.tick(t, "alive", "done\n")
	if s2.Action != foreman.ActNeedsYou || s2.Escalation != nil {
		t.Fatalf("pinned 3rd red CI = %+v, want needs-you", s2)
	}

	// Calling `hyp lane escalate` directly on a pinned lane refuses.
	code, _, errb := hyp("lane", "escalate", "-C", e.root, "--class", "medium", "--model", "claude-sonnet-5-5", "--kind", "ci_failed", "--reason", "test", e.info.Item)
	if code != 1 || !strings.Contains(errb, "pinned") {
		t.Fatalf("hyp lane escalate on pinned lane: code %d, err %q, want code 1 pinned refusal", code, errb)
	}
}

func TestRexScriptsSupportRoutingAndEscalationStatic(t *testing.T) {
	foremanBytes, err := os.ReadFile(filepath.Join("..", "..", "rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	fsrc := string(foremanBytes)
	for _, want := range []string{
		`model=auto`,
		`fresh=true`,
		`truthy(op.fresh)`,
		`(large quota threshold)`,
	} {
		if !strings.Contains(fsrc, want) {
			t.Errorf("rex/foreman.lua missing %q", want)
		}
	}

	laneBytes, err := os.ReadFile(filepath.Join("..", "..", "rex", "lane.lua"))
	if err != nil {
		t.Fatal(err)
	}
	lsrc := string(laneBytes)
	if !strings.Contains(lsrc, "truthy(args.fresh)") {
		t.Errorf("rex/lane.lua missing fresh=true handling for escalated reopen")
	}
	if strings.Contains(lsrc, `if model == "" then`) {
		t.Errorf("rex/lane.lua should let hyp claim decide when model is omitted (for [models] route = true)")
	}
}
