package foreman

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestNextBaseCIReadsAtMostOnceAMinute(t *testing.T) {
	start := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	reads := 0
	var fail error
	read := func() (string, string, error) {
		reads++
		return "abc123", BaseCIPassing, fail
	}

	first, err := NextBaseCI(nil, "main", start, read)
	if err != nil || reads != 1 || first.SHA != "abc123" || first.Verdict != BaseCIPassing || !first.Seen.Equal(start) {
		t.Fatalf("first read: %+v, %v, %d reads", first, err, reads)
	}
	if got, _ := NextBaseCI(first, "main", start.Add(59*time.Second), read); reads != 1 || *got != *first {
		t.Errorf("read again within a minute: %+v, %d reads", got, reads)
	}

	// A failed read keeps the last value and its old time, and counts against the minute.
	fail = errors.New("bad gateway")
	failed, err := NextBaseCI(first, "main", start.Add(time.Minute), read)
	if err == nil || reads != 2 || failed.SHA != "abc123" || failed.Verdict != BaseCIPassing || !failed.Seen.Equal(start) {
		t.Fatalf("failed read: %+v, %v, %d reads", failed, err, reads)
	}
	if _, err := NextBaseCI(failed, "main", start.Add(90*time.Second), read); err != nil || reads != 2 {
		t.Errorf("a failed read is retried within a minute: %v, %d reads", err, reads)
	}

	// Another base branch: the old value says nothing of it, and it is read at once.
	other, err := NextBaseCI(first, "next", start.Add(time.Second), read)
	if err == nil || reads != 3 || other.Branch != "next" || other.SHA != "" || other.Verdict != BaseCIUnknown || !other.Seen.IsZero() {
		t.Errorf("other branch: %+v, %v, %d reads", other, err, reads)
	}
}

func TestASnapshotWithoutBaseCIStillLoads(t *testing.T) {
	var s Snapshot
	if err := json.Unmarshal([]byte(`{"version": 1, "project": "acme-widgets", "items": []}`), &s); err != nil {
		t.Fatal(err)
	}
	if s.BaseCI != nil {
		t.Errorf("base CI = %+v", s.BaseCI)
	}
}
