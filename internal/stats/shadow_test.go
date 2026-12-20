package stats

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

func TestShadowCountsDecisionsPerPool(t *testing.T) {
	root := t.TempDir()
	t0 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	add := func(project, item string, when time.Time, fields map[string]any) {
		t.Helper()
		jr := &journal.Journal{Root: root, Now: func() time.Time { return when }}
		if _, err := jr.Append(project, item, "pace", fields); err != nil {
			t.Fatal(err)
		}
	}
	dec := func(pool, verdict string) map[string]any {
		return map[string]any{"pool": pool, "shadow": true, "verdict": verdict, "reason": "r"}
	}
	add("acme-widgets", "PVTI_1", at(1), dec("claude", "would_allow"))
	add("acme-widgets", "PVTI_1", at(2), dec("claude", "would_refuse"))
	add("host", "pace", at(3), dec("claude", "would_refuse"))
	add("other", "PVTI_9", at(4), dec("agy", "would_allow"))                                                       // another project: pools are host-wide
	add("acme-widgets", "PVTI_2", at(5), map[string]any{"pool": "claude", "verdict": "would_refuse"})              // not shadow
	add("acme-widgets", "PVTI_2", at(6), map[string]any{"pool": "claude", "shadow": true, "verdict": "something"}) // unknown verdict
	add("acme-widgets", "PVTI_2", at(-48), dec("claude", "would_allow"))                                           // before the period
	add("acme-widgets", "PVTI_2", at(100), dec("claude", "would_allow"))                                           // after it

	data, err := ReadJournals(root, "acme-widgets", at(24))
	if err != nil {
		t.Fatal(err)
	}
	got := computeShadow(data.Shadow, at(0), at(24))
	want := []ShadowPoolStats{{Pool: "agy", WouldAllow: 1}, {Pool: "claude", WouldAllow: 1, WouldRefuse: 2}}
	if len(got.Pools) != len(want) {
		t.Fatalf("pools = %+v, want %+v", got.Pools, want)
	}
	for i := range want {
		if got.Pools[i] != want[i] {
			t.Fatalf("pool %d = %+v, want %+v", i, got.Pools[i], want[i])
		}
	}

	var buf bytes.Buffer
	writeShadow(&buf, got)
	out := buf.String()
	if !strings.Contains(out, "claude: 3 decisions; would allow 1, would refuse 2") || !strings.Contains(out, "agy: 1 decisions") {
		t.Fatalf("output:\n%s", out)
	}

	buf.Reset()
	writeShadow(&buf, ShadowStats{})
	if buf.Len() != 0 {
		t.Fatalf("no decisions, no section: %q", buf.String())
	}
}
