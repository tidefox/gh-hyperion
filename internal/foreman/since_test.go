package foreman

import (
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

var at = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func entry(min int, kind string, kv ...any) journal.Entry {
	f := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		f[kv[i].(string)] = kv[i+1]
	}
	return journal.Entry{Time: at.Add(time.Duration(min) * time.Minute), Kind: kind, Fields: f}
}

func TestSinceFor(t *testing.T) {
	es := []journal.Entry{
		entry(0, "claim"),
		entry(5, "push", "sha", "aaa", "pr", 7.0),
		entry(20, "wake", "reason", "ci_failed"),
		entry(30, "push", "sha", "bbb", "pr", 7.0),
		entry(31, "ci_seen", "sha", "ccc"),
		entry(40, "ci_seen", "sha", "ccc"),
	}
	for sha, want := range map[string]struct {
		min int
		src string
	}{"aaa": {5, "push"}, "bbb": {30, "push"}, "ccc": {31, "seen"}} {
		got, ok := SinceFor(es, sha)
		if !ok || !got.Time.Equal(at.Add(time.Duration(want.min)*time.Minute)) || got.Source != want.src {
			t.Errorf("%s: %+v %v, want %d %s", sha, got, ok, want.min, want.src)
		}
	}
	if _, ok := SinceFor(es, "zzz"); ok {
		t.Error("a commit nobody saw has no clock")
	}
	// A commit pushed again (a force push of the same commit) restarts its clock.
	es = append(es, entry(50, "push", "sha", "aaa"))
	if got, _ := SinceFor(es, "aaa"); !got.Time.Equal(at.Add(50 * time.Minute)) {
		t.Errorf("repush: %v", got)
	}
}

func TestLastClaim(t *testing.T) {
	if LastClaim(nil) != -1 {
		t.Error("no claim")
	}
	es := []journal.Entry{entry(0, "claim"), entry(1, "wake"), entry(2, "claim"), entry(3, "wake")}
	if got := LastClaim(es); got != 2 {
		t.Errorf("got %d", got)
	}
}
