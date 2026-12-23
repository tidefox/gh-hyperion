//go:build unix

package lane

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/usage"
)

func quotaLine(fiveHour, resetsAt string) string {
	return fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":%s,"resetsAt":%s},"seven_day":{"utilization":0.5,"resetsAt":1798297200}}}}`+"\n", fiveHour, resetsAt)
}

func TestHeadlessTurnRecordsTheRecordedStreamsQuota(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "driver", "testdata", "claude-headless-retry.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	r := newHeadlessRig(t)
	seen := time.Date(2026, 12, 20, 15, 46, 0, 0, time.UTC)
	r.jr.Now = func() time.Time { return seen }
	r.stream(string(b))
	r.run(context.Background())

	snap, err := usage.Read(r.jr.Root, "claude")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]usage.Window{
		"five_hour": {Used: 0.72, ResetsAt: time.Unix(1797786600, 0).UTC(), SeenAt: seen, Source: usage.ClaudeStreamSource},
		"seven_day": {Used: 0.19, ResetsAt: time.Unix(1798297200, 0).UTC(), SeenAt: seen, Source: usage.ClaudeStreamSource},
	}
	if !reflect.DeepEqual(snap.Windows, want) {
		t.Errorf("windows = %+v, want %+v", snap.Windows, want)
	}
}

func TestHeadlessTurnQuotaWrites(t *testing.T) {
	start := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	run := func(t *testing.T, before *usage.Window, stream string) (usage.Snapshot, error) {
		t.Helper()
		r := newHeadlessRig(t)
		r.turn.Pool = "claude-main"
		// Each look at the clock is later than the one before, so a second write would show.
		now := start
		r.jr.Now = func() time.Time { now = now.Add(time.Second); return now }
		if before != nil {
			if err := usage.Write(r.jr.Root, "claude-main", map[string]usage.Window{"five_hour": *before}); err != nil {
				t.Fatal(err)
			}
		}
		r.stream(stream)
		r.run(context.Background())
		return usage.Read(r.jr.Root, "claude-main")
	}

	t.Run("a repeated value is written once", func(t *testing.T) {
		once, err := run(t, nil, quotaLine("0.4", "1798000000"))
		if err != nil {
			t.Fatal(err)
		}
		twice, err := run(t, nil, quotaLine("0.4", "1798000000")+quotaLine("0.4", "1798000000"))
		if err != nil {
			t.Fatal(err)
		}
		if a, b := once.Windows["five_hour"].SeenAt, twice.Windows["five_hour"].SeenAt; !a.Equal(b) {
			t.Errorf("seen at %v, then %v: the repeat was written", a, b)
		}
	})

	t.Run("a newer reading is kept", func(t *testing.T) {
		newer := usage.Window{Used: 0.9, ResetsAt: start.Add(time.Hour), SeenAt: start.Add(time.Hour), Source: usage.ClaudeSource}
		snap, err := run(t, &newer, quotaLine("0.4", "1798000000"))
		if err != nil {
			t.Fatal(err)
		}
		if got := snap.Windows["five_hour"]; got != newer {
			t.Errorf("five_hour = %+v, want %+v", got, newer)
		}
	})

	for name, line := range map[string]string{
		"no unifiedWindows": rateLimitLine("allowed", start, false),
		"over 1":            quotaLine("1.5", "1798000000"),
		"negative":          quotaLine("-0.1", "1798000000"),
		"no reset":          quotaLine("0.4", "0"),
		"not a number":      quotaLine(`"40%"`, "1798000000"),
		"null":              quotaLine("null", "1798000000"),
	} {
		t.Run(name, func(t *testing.T) {
			if snap, err := run(t, nil, line); err == nil {
				t.Errorf("wrote %+v", snap)
			}
		})
	}
}

// A reading that cannot be used must not cost the park the same line asks for.
func TestHeadlessTurnParksDespiteABadReading(t *testing.T) {
	r := newHeadlessRig(t)
	r.stream(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1798000000,"rateLimitType":"five_hour","unifiedWindows":"none"}}` + "\n")
	r.run(context.Background())
	if got := r.entries(lanerec.KindParked); len(got) != 1 {
		t.Fatalf("parks = %+v", got)
	}
}
