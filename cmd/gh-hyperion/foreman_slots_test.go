package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// tryClaimOut is the part of `hyp foreman can-claim --json` the claim loop reads.
type tryClaimOut struct {
	FreeSlots *int   `json:"free_slots"`
	TryClaim  *bool  `json:"try_claim"`
	TryReason string `json:"try_reason"`
	ReadyKey  string `json:"ready_key"`
}

func canClaimTry(t *testing.T, root string, extra ...string) tryClaimOut {
	t.Helper()
	args := append([]string{"foreman", "can-claim", "-C", root, "--json"}, extra...)
	code, out, errb := hyp(args...)
	if code != 0 {
		t.Fatalf("can-claim %v: code %d, err %q", extra, code, errb)
	}
	var d tryClaimOut
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("unmarshal: %v in %q", err, out)
	}
	return d
}

// TestForemanCanClaimTryClaim checks the claim loop's question to Go: with --running, can-claim
// says whether to try a claim now, backs off after "nothing claimed" until Ready changes, the
// backoff passes or a start or close arms a claim, and reports the Ready key from the snapshot.
func TestForemanCanClaimTryClaim(t *testing.T) {
	now := time.Date(2026, 12, 20, 14, 0, 0, 0, time.UTC)
	setClaimClock(t, now)
	e := newLaneEnv(t) // claimAdapter sets max_lanes = 2
	t.Setenv(lane.MaxLanesEnv, "")

	snap := foreman.Snapshot{Version: foreman.SnapshotVersion, Project: "acme-widgets", Taken: now,
		Items: []foreman.SnapshotItem{{ID: "PVTI_a", Status: "Ready"}, {ID: "PVTI_b", Status: "In progress"}}}
	if err := foreman.WriteSnapshot(e.jr, snap); err != nil {
		t.Fatal(err)
	}
	key := foreman.ReadyKey(snap)

	d := canClaimTry(t, e.root, "--running", "0")
	if d.TryClaim == nil || !*d.TryClaim || d.FreeSlots == nil || *d.FreeSlots != 2 || d.ReadyKey != key {
		t.Fatalf("two free slots: got %+v, want try with ready_key %q", d, key)
	}
	if d = canClaimTry(t, e.root, "--running", "2", "--armed"); d.TryClaim == nil || *d.TryClaim {
		t.Fatalf("no free slot: got %+v, want no try", d)
	}
	idle := now.Add(-time.Minute).Format(time.RFC3339)
	if d = canClaimTry(t, e.root, "--running", "1", "--idle-since", idle, "--idle-ready", key); *d.TryClaim {
		t.Fatalf("idle, Ready unchanged: got %+v, want no try", d)
	}
	if d = canClaimTry(t, e.root, "--running", "1", "--idle-since", idle, "--idle-ready", "other"); !*d.TryClaim {
		t.Fatalf("idle, Ready changed: got %+v, want try", d)
	}
	if d = canClaimTry(t, e.root, "--running", "1", "--idle-since", idle, "--idle-ready", key, "--armed"); !*d.TryClaim {
		t.Fatalf("idle but armed by a close: got %+v, want try", d)
	}
	old := now.Add(-foreman.ClaimIdleBackoff).Format(time.RFC3339)
	if d = canClaimTry(t, e.root, "--running", "1", "--idle-since", old, "--idle-ready", key); !*d.TryClaim {
		t.Fatalf("idle past the backoff: got %+v, want try", d)
	}
	if code, _, _ := hyp("foreman", "can-claim", "-C", e.root, "--running", "1", "--idle-since", "yesterday"); code != 2 {
		t.Fatalf("a bad --idle-since must be a usage error, got code %d", code)
	}
}
