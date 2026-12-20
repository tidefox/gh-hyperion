package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// overrideNeedsYou puts the lane's item in Needs you on the board and in the journal, as
// `hyp needs-you` leaves it, and returns the head of the lane's branch.
func overrideNeedsYou(t *testing.T, e *laneEnvT, kind, reason string) string {
	t.Helper()
	head := e.commit(t)
	e.s.On("Items", "foreman-items-needsyou.json").On("SetStatus", "set-status-in-progress.json")
	if _, err := e.jr.Append("acme-widgets", holdItem, lanerec.KindNeedsYou, map[string]any{
		"failure_kind": kind, "reason": reason, "previous_status": "In progress",
	}); err != nil {
		t.Fatal(err)
	}
	return head
}

// overrideEntries are the journal lines an override writes, and anything else it must not.
func overrideEntries(t *testing.T, e *laneEnvT) (override map[string]any, says []string, kinds []string) {
	t.Helper()
	es, err := e.jr.Read("acme-widgets", holdItem)
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range es {
		switch en.Kind {
		case lanerec.KindOverride:
			override = en.Fields
			kinds = append(kinds, en.Kind)
		case lane.KindSay:
			says = append(says, strField(en, "msg"))
			kinds = append(kinds, en.Kind)
		}
	}
	return override, says, kinds
}

// The claim wrote a status too, so a test compares against the count it took after setup,
// with statusWrites from lane_done_status_test.go.
func lastStatus(e *laneEnvT) string {
	set, _ := e.s.Last("SetStatus")
	opt, _ := set.Vars["option"].(string)
	return opt
}

func TestLaneOverrideLiftsAReportAndMovesTheItemBack(t *testing.T) {
	e := newLaneEnv(t)
	head := overrideNeedsYou(t, e, "blocked", "the task is unclear")
	base := statusWrites(e.s)

	code, out, errb := hyp("lane", "override", "-C", e.root, "--reason", "I clarified the issue", holdItem)
	if code != 0 {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
	if !strings.Contains(out, "report gate lifted") {
		t.Errorf("out %q", out)
	}
	if n := statusWrites(e.s); n != base+1 || lastStatus(e) != "opt_in_progress" {
		t.Errorf("%d status writes after %d, the last to %q: want one, to opt_in_progress", n, base, lastStatus(e))
	}
	if _, cleared := e.s.Last("ClearField"); cleared {
		t.Errorf("the lane's slot was freed")
	}
	ov, says, _ := overrideEntries(t, e)
	if ov == nil {
		t.Fatal("no override entry")
	}
	if ov["gate"] != "report" || ov["reason"] != "I clarified the issue" || ov["head"] != head || ov["to"] != "In progress" {
		t.Errorf("override fields %+v, want gate report, the reason, head %s", ov, head)
	}
	if len(says) != 1 || !strings.Contains(says[0], "Operator override: I clarified the issue") {
		t.Errorf("the lane's note %q", says)
	}
	// The lane is still the item's lane.
	es, _ := e.jr.Read("acme-widgets", holdItem)
	if _, ok := openClaim(es); !ok {
		t.Errorf("the lane was closed")
	}
}

func TestLaneOverrideLiftsASameFailureStop(t *testing.T) {
	e := newLaneEnv(t)
	head := overrideNeedsYou(t, e, "ci_failed", "CI failed on PR #7 (same failure twice)")

	code, out, errb := hyp("lane", "override", "-C", e.root, "--json", "--reason", "the flake is fixed on main", holdItem)
	if code != 0 {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
	var res struct {
		Item, Gate, Reason, Head, From, To string
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	if res.Item != holdItem || res.Gate != "same_failure" || res.Head != head || res.From != "Needs you" || res.To != "In progress" {
		t.Errorf("result %+v", res)
	}
	if ov, _, _ := overrideEntries(t, e); ov == nil || ov["gate"] != "same_failure" || ov["head"] != head {
		t.Errorf("override %+v", ov)
	}
}

func TestLaneOverrideRefusesWithoutAReasonAndChangesNothing(t *testing.T) {
	e := newLaneEnv(t)
	overrideNeedsYou(t, e, "blocked", "stuck")
	base := statusWrites(e.s)
	for _, args := range [][]string{
		{"-C", e.root, holdItem},
		{"-C", e.root, "--reason", "", holdItem},
		{"-C", e.root, "--reason", "  \n ", holdItem},
	} {
		code, out, errb := hyp(append([]string{"lane", "override"}, args...)...)
		if code != 2 || out != "" || !strings.Contains(errb, "--reason is required") {
			t.Errorf("%q: code %d, out %q, stderr %q", args, code, out, errb)
		}
	}
	if statusWrites(e.s) != base {
		t.Errorf("a refusal moved the item")
	}
	if _, _, kinds := overrideEntries(t, e); len(kinds) != 0 {
		t.Errorf("a refusal journaled %v", kinds)
	}
}

func TestLaneOverrideRefusesAGateNotOnTheList(t *testing.T) {
	for _, c := range []struct{ name, kind, reason string }{
		{"a human gate", "gate", "labels risk:high hold the item"},
		{"red CI before the second failure", "ci_failed", "CI failed on PR #7"},
		{"red CI with the budget spent", "ci_failed", "CI failed on PR #7 (2 of 2 wakes for ci_failed are used)"},
		{"three review rounds", "review_rounds", "three review rounds: the spec may be unclear"},
		{"a ruling", "ruling", "the operator must decide: same failure twice"},
		{"a tier L gate", "tier_l", "the pull request needs a design conversation"},
		{"a closed pull request", "pr_closed", "the pull request was closed"},
		{"a kind nobody listed", "something_new", "never seen before"},
		{"no kind", "", "same failure twice"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newLaneEnv(t)
			overrideNeedsYou(t, e, c.kind, c.reason)
			base := statusWrites(e.s)
			code, out, errb := hyp("lane", "override", "-C", e.root, "--reason", "I know what I am doing", holdItem)
			if code != 1 || out != "" || !strings.Contains(errb, "does not lift") {
				t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
			}
			if statusWrites(e.s) != base {
				t.Errorf("a refusal moved the item")
			}
			if _, _, kinds := overrideEntries(t, e); len(kinds) != 0 {
				t.Errorf("a refusal journaled %v", kinds)
			}
		})
	}
}

func TestLaneOverrideRefusesWhereThereIsNoGate(t *testing.T) {
	e := newLaneEnv(t)
	panes := stubPanes(t)
	// The item is In progress, not in Needs you.
	base := statusWrites(e.s)
	code, out, errb := hyp("lane", "override", "-C", e.root, "--reason", "why not", holdItem)
	if code != 1 || out != "" || !strings.Contains(errb, "not Needs you") {
		t.Errorf("an item in progress: code %d, out %q, stderr %q", code, out, errb)
	}
	overrideNeedsYou(t, e, "blocked", "stuck")
	for _, c := range []struct {
		name string
		args []string
		code int
		want string
	}{
		{"an item with no lane", []string{"-C", e.root, "--reason", "r", "PVTI_claim0103"}, 1, "no running lane"},
		{"an unknown item", []string{"-C", e.root, "--reason", "r", "PVTI_nope"}, 1, "PVTI_nope"},
		{"no item", []string{"-C", e.root, "--reason", "r"}, 2, "usage"},
		{"a lane's own worktree", []string{"-C", e.info.Worktree, "--reason", "r", holdItem}, 1, "a lane does not"},
		{"a reason too long", []string{"-C", e.root, "--reason", strings.Repeat("x", sayMax), holdItem}, 1, "Shorten"},
	} {
		code, out, errb := hyp(append([]string{"lane", "override"}, c.args...)...)
		if code != c.code || out != "" || !strings.Contains(errb, c.want) {
			t.Errorf("%s: code %d, out %q, stderr %q", c.name, code, out, errb)
		}
	}
	if statusWrites(e.s) != base {
		t.Errorf("a refusal moved the item")
	}
	if _, _, kinds := overrideEntries(t, e); len(kinds) != 0 {
		t.Errorf("a refusal journaled %v", kinds)
	}
	if len(panes.closed) != 0 {
		t.Errorf("a refusal closed panes %v", panes.closed)
	}
}

func TestOverridableGateIsClosed(t *testing.T) {
	for _, c := range []struct {
		kind, reason, want string
	}{
		{"blocked", "anything", "report"},
		{"verify_failed", "gave up (same failure twice)", "same_failure"},
		{"ci_failed", "CI failed (same failure twice)", "same_failure"},
		{"ci_failed", "CI failed", ""},
		// Only a kind a wake can fix is counted twice; the words in any other reason do not
		// make it a same-failure stop.
		{"gate", "same failure twice", ""},
		{"ruling", "same failure twice", ""},
		{"review_rounds", "same failure twice", ""},
		{"", "same failure twice", ""},
	} {
		ny := journal.Entry{Kind: lanerec.KindNeedsYou, Fields: map[string]any{"failure_kind": c.kind, "reason": c.reason}}
		if got := overridableGate(ny); got != c.want {
			t.Errorf("%q %q: gate %q, want %q", c.kind, c.reason, got, c.want)
		}
	}
}
