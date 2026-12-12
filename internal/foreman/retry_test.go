package foreman

import (
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

func TestDecideBudget(t *testing.T) {
	var es []journal.Entry
	step := func(want string, wakes int) {
		t.Helper()
		d, err := Decide(es, "ci_failed")
		if err != nil || d.Action != want || d.Wakes != wakes || d.Budget != 2 {
			t.Fatalf("got %+v, %v; want %s with %d wakes", d, err, want, wakes)
		}
	}
	es = append(es, entry(0, "claim"))
	step(Wake, 0)
	step(Wake, 0) // asking again changes nothing
	es = append(es, entry(1, "wake", "failure_kind", "ci_failed"))
	step(Wake, 1)
	es = append(es, entry(2, "wake", "failure_kind", "conflict")) // another kind has its own budget
	step(Wake, 1)
	es = append(es, entry(3, "wake", "failure_kind", "ci_failed"))
	step(NeedsYou, 2)
	if d, _ := Decide(es, "conflict"); d.Action != Wake || d.Wakes != 1 {
		t.Errorf("conflict: %+v", d)
	}
	// Claimed again, the budget starts over.
	es = append(es, entry(4, "claim"))
	step(Wake, 0)
}

func TestDecideKinds(t *testing.T) {
	for _, kind := range []string{"ci_failed", "conflict", "verify_failed", "choked"} {
		if d, err := Decide(nil, kind); err != nil || d.Action != Wake {
			t.Errorf("%s: %+v, %v", kind, d, err)
		}
	}
	// Nothing a wake can fix, and a kind nobody has listed: straight to the human.
	for _, kind := range []string{"permission_prompt", "action_required", "ci_no_start", "ci_deadline", "ci_cancelled", "ci_infra", "pr_closed", "gate", "push_failed", "never_heard_of"} {
		if d, err := Decide(nil, kind); err != nil || d.Action != NeedsYou || d.Wakes != 0 {
			t.Errorf("%s: %+v, %v", kind, d, err)
		}
	}
	for _, kind := range []string{"", "CI", "ci failed", "1ci", "ci-failed", strings.Repeat("a", 41)} {
		if _, err := Decide(nil, kind); err == nil {
			t.Errorf("kind %q should be refused", kind)
		}
	}
}

func TestRecordWake(t *testing.T) {
	jr := &journal.Journal{Root: t.TempDir(), Now: func() time.Time { return at }}
	jr.Append("acme", "PVTI_x", "claim", nil)
	for i := 1; i <= 2; i++ {
		d, err := RecordWake(jr, "acme", "PVTI_x", "ci_failed", "build failed")
		if err != nil || d.Wakes != i {
			t.Fatalf("wake %d: %+v, %v", i, d, err)
		}
	}
	if _, err := RecordWake(jr, "acme", "PVTI_x", "ci_failed", "again"); err == nil || !strings.Contains(err.Error(), "2 of 2 wakes") {
		t.Fatalf("third wake: %v", err)
	}
	es, _ := jr.Read("acme", "PVTI_x")
	if len(es) != 3 || es[2].Kind != "wake" || es[2].Fields["n"] != 2.0 || es[2].Fields["failure_kind"] != "ci_failed" || es[2].Fields["reason"] != "build failed" {
		t.Fatalf("journal %+v", es)
	}
}

// A human who hands an item back from Needs you has chosen to try again: the wakes before it
// no longer count.
func TestDecideAfterAHandback(t *testing.T) {
	es := []journal.Entry{
		entry(0, "claim"), entry(1, "wake", "failure_kind", "ci_failed"), entry(2, "wake", "failure_kind", "ci_failed"),
	}
	if d, _ := Decide(es, "ci_failed"); d.Action != NeedsYou {
		t.Fatalf("before: %+v", d)
	}
	es = append(es, entry(3, "needs_you", "failure_kind", "ci_failed"))
	if d, _ := Decide(es, "ci_failed"); d.Action != Wake || d.Wakes != 0 {
		t.Fatalf("after a hand-back: %+v", d)
	}
}

// A wake sent in the moments after a claim was spent on a lane whose harness was only
// starting: it is no failure, and it does not use up the budget.
func TestDecideIgnoresAWakeRightAfterAClaim(t *testing.T) {
	es := []journal.Entry{entry(0, "claim")}
	es = append(es, journal.Entry{Time: at.Add(3 * time.Second), Kind: "wake", Fields: map[string]any{"failure_kind": "choked", "n": 1.0}})
	if d, _ := Decide(es, "choked"); d.Action != Wake || d.Wakes != 0 {
		t.Fatalf("a choked wake 3s after the claim: %+v", d)
	}
	// Another kind, or a wake after the grace, counts as before.
	es = append(es,
		journal.Entry{Time: at.Add(4 * time.Second), Kind: "wake", Fields: map[string]any{"failure_kind": "ci_failed"}},
		journal.Entry{Time: at.Add(ClaimGrace), Kind: "wake", Fields: map[string]any{"failure_kind": "choked"}})
	if d, _ := Decide(es, "choked"); d.Wakes != 1 {
		t.Errorf("choked after the grace: %+v", d)
	}
	if d, _ := Decide(es, "ci_failed"); d.Wakes != 1 {
		t.Errorf("ci_failed: %+v", d)
	}
}
