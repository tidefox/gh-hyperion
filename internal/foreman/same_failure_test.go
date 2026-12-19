package foreman

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
)

// ciLog is one CI log, as two runs of it would print it: the commit, the time, the
// duration and the temp directory change; the failure does not.
func ciLog(sha, clock, dur, tmp, failing string) string {
	return strings.Join([]string{
		"2026-12-19T10:" + clock + "Z checking out " + sha,
		"=== RUN   TestWidget",
		"    widget_test.go:41: open " + tmp + "/001/widget.json: no such file or directory",
		"--- FAIL: " + failing + " (" + dur + ")",
		"FAIL\tacme-widgets/widget\t" + dur,
	}, "\n")
}

func TestSignatureIgnoresWhatChangesBetweenRuns(t *testing.T) {
	a := Signature("ci_failed", ciLog("3510d64a1b2c", "01:02", "0.12s", "/tmp/TestWidget123", "TestWidget"))
	b := Signature("ci_failed", ciLog("78b7018527a7", "44:59", "1.50s", "/var/folders/zz/T/TestWidget987", "TestWidget"))
	if a == "" || a != b {
		t.Errorf("same failure, different run: %q vs %q", a, b)
	}
	if c := Signature("ci_failed", ciLog("3510d64a1b2c", "01:02", "0.12s", "/tmp/x", "TestOther")); c == a {
		t.Error("another failing test has the same signature")
	}
	if c := Signature("conflict", ciLog("3510d64a1b2c", "01:02", "0.12s", "/tmp/x", "TestWidget")); c == a {
		t.Error("another kind has the same signature")
	}
	if Signature("ci_failed", " \n\n") != "" {
		t.Error("an empty log has a signature")
	}
	// Only the end of the log counts: a longer head does not make another failure.
	long := strings.Repeat("noise line\n", 50) + "boom\n"
	if Signature("ci_failed", long) != Signature("ci_failed", "other head\n"+long) {
		t.Error("the signature reads past the tail")
	}
	// A word is a SHA only with a digit and a letter, so a real word stays in the signature.
	if Signature("ci_failed", "decade") == Signature("ci_failed", "defaced") {
		t.Error("words were stripped as SHAs")
	}
}

// failed is a "failure" entry as the foreman journals it.
func failed(min int, kind, log string) journal.Entry {
	return entry(min, "failure", "failure_kind", kind, "output", "", "log", log)
}

func TestSameFailureTwiceGoesToNeedsYou(t *testing.T) {
	first := ciLog("3510d64a1b2c", "01:02", "0.12s", "/tmp/a1", "TestWidget")
	again := ciLog("78b7018527a7", "44:59", "9.90s", "/tmp/b2", "TestWidget")
	es := []journal.Entry{entry(0, "claim"), failed(1, "ci_failed", first)}
	if d, _ := Decide(es, "ci_failed"); d.Action != Wake || d.Wakes != 0 {
		t.Fatalf("first failure: %+v", d)
	}
	es = append(es, entry(2, "wake", "failure_kind", "ci_failed"))
	if d, _ := Decide(es, "ci_failed"); d.Action != Wake || d.Wakes != 1 {
		t.Fatalf("woken, nothing back yet: %+v", d)
	}
	es = append(es, failed(3, "ci_failed", again))
	d, err := Decide(es, "ci_failed")
	if err != nil || d.Action != NeedsYou || d.Reason != "same failure twice" || d.Wakes != 1 {
		t.Fatalf("same failure after a wake: %+v, %v; want needs-you, same failure twice, 1 wake spent", d, err)
	}
	// Handing the item back to the lane starts over.
	es = append(es, entry(4, "needs_you", "failure_kind", "ci_failed"))
	if d, _ := Decide(es, "ci_failed"); d.Action != Wake || d.Wakes != 0 {
		t.Errorf("after a hand-back: %+v", d)
	}
	// RecordWake refuses it too, so a plan cannot send the wake.
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es[:4] {
		if _, err := jr.Append("acme", "PVTI_x", e.Kind, e.Fields); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := RecordWake(jr, "acme", "PVTI_x", "ci_failed", "again"); err == nil || !strings.Contains(err.Error(), "same failure twice") {
		t.Errorf("RecordWake over a repeated failure: %v", err)
	}
}

func TestDifferentFailureKeepsTheBudget(t *testing.T) {
	es := []journal.Entry{
		entry(0, "claim"),
		failed(1, "ci_failed", "--- FAIL: TestA\nFAIL"),
		entry(2, "wake", "failure_kind", "ci_failed"),
		failed(3, "ci_failed", "--- FAIL: TestB\nFAIL"),
	}
	if d, _ := Decide(es, "ci_failed"); d.Action != Wake || d.Wakes != 1 || d.Reason != "wake 2 of 2 for ci_failed" {
		t.Fatalf("another failure: %+v", d)
	}
	es = append(es, entry(4, "wake", "failure_kind", "ci_failed"), failed(5, "ci_failed", "--- FAIL: TestC\nFAIL"))
	if d, _ := Decide(es, "ci_failed"); d.Action != NeedsYou || d.Wakes != 2 || !strings.Contains(d.Reason, "2 of 2 wakes") {
		t.Errorf("budget spent on three different failures: %+v", d)
	}
}

// Two failures with no log to read are not known to be one, and a failure of another kind
// is never compared: both keep the budget.
func TestSameFailureNeedsALogAndTheKind(t *testing.T) {
	es := []journal.Entry{
		entry(0, "claim"), failed(1, "ci_failed", ""), entry(2, "wake", "failure_kind", "ci_failed"), failed(3, "ci_failed", ""),
	}
	if d, _ := Decide(es, "ci_failed"); d.Action != Wake {
		t.Errorf("empty logs: %+v", d)
	}
	es = []journal.Entry{
		entry(0, "claim"), failed(1, "conflict", "same text"), entry(2, "wake", "failure_kind", "ci_failed"), failed(3, "ci_failed", "same text"),
	}
	if d, _ := Decide(es, "ci_failed"); d.Action != Wake {
		t.Errorf("another kind's failure: %+v", d)
	}
}

// The Stop hook and hyp push name their kind in the entry itself, not in failure_kind.
func TestSameFailureFromHookEntries(t *testing.T) {
	for _, kind := range []string{KindVerifyFailed, KindPrePRFailed} {
		es := []journal.Entry{
			entry(0, "claim"), entry(1, kind, "output", "FAIL TestWidget at 10:01:02"),
			entry(2, "wake", "failure_kind", kind), entry(3, kind, "output", "FAIL TestWidget at 11:59:59"),
		}
		if d, _ := Decide(es, kind); d.Action != NeedsYou || d.Reason != "same failure twice" {
			t.Errorf("%s: %+v", kind, d)
		}
	}
}
