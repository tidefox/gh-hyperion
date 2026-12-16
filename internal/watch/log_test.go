package watch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestTailKeepsTheEndOfALongLog(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 5000; i++ {
		fmt.Fprintf(&b, "2026-12-12T09:41:%02d.123456789Z line %04d\r\n", i%60, i)
	}
	got, err := Tail(strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(got, "\n")
	if lines[0] != "(earlier output cut)" || lines[len(lines)-1] != "line 5000" {
		t.Errorf("first %q, last %q", lines[0], lines[len(lines)-1])
	}
	if len(got) > LogBytes+len("(earlier output cut)\n") || len(lines) > LogLines+1 {
		t.Errorf("%d bytes and %d lines are not bounded", len(got), len(lines))
	}
	if strings.ContainsAny(got, "\r") || strings.Contains(got, "2026-12-12T") {
		t.Errorf("timestamps or carriage returns left in:\n%s", got)
	}
}

func TestTailEndsAtTheLastErrorAndCleansLines(t *testing.T) {
	log := "2026-12-12T09:00:00Z start\n" +
		"2026-12-12T09:00:01Z \x1b[31mFAIL\x1b[0m\tacme/export\x07\n" +
		"2026-12-12T09:00:02Z ##[error]Process completed with exit code 1.\n" +
		"\n" +
		"2026-12-12T09:00:03Z Post job cleanup.\n" +
		"Cleaning up orphan processes" // no newline at the end
	got, err := Tail(strings.NewReader(log))
	if err != nil {
		t.Fatal(err)
	}
	want := "start\nFAIL acme/export\n##[error]Process completed with exit code 1."
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	// Without an error line, the very end is kept.
	got, _ = Tail(strings.NewReader("a\nb\n"))
	if got != "a\nb" {
		t.Errorf("got %q", got)
	}
	if got, _ := Tail(strings.NewReader("")); got != "" {
		t.Errorf("an empty log gave %q", got)
	}
}

func TestTailCutsALongLineAndKeepsOnlyTheWindowInMemory(t *testing.T) {
	long := strings.Repeat("y", 10<<20)
	got, err := Tail(strings.NewReader("first\n" + long + "\nlast\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > LogBytes+len("(earlier output cut)\n") || !strings.HasSuffix(got, "\nlast") {
		t.Errorf("%d bytes, ending %q", len(got), got[len(got)-10:])
	}
}

type fakeLogs struct {
	logs  map[int64]string
	calls []int64
}

func (f *fakeLogs) JobLog(_ context.Context, _, _ string, job int64) (io.ReadCloser, error) {
	f.calls = append(f.calls, job)
	if s, ok := f.logs[job]; ok {
		return io.NopCloser(strings.NewReader(s)), nil
	}
	return nil, errors.New("GET /repos/acme/widgets/actions/jobs/1/logs: 410 Gone: Logs expired")
}

func TestFailureLog(t *testing.T) {
	v := Verdict{Repo: "acme/widgets", Failing: []Failing{
		{Name: "build", Kind: KindCIFailed, JobID: 11},
		{Name: "lint", Kind: KindCIFailed, JobID: 11}, // the same job: read once
		{Name: "docs", Kind: KindCICancelled, JobID: 12},
		{Name: "gone", Kind: KindCIFailed, JobID: 13},
		{Name: "external", Kind: KindCIFailed}, // no job
		{Name: "third", Kind: KindCIFailed, JobID: 14},
	}}
	src := &fakeLogs{logs: map[int64]string{11: "ok\n--- FAIL: TestA\n", 14: "never read"}}
	got := FailureLog(context.Background(), src, v)
	want := "== build ==\nok\n--- FAIL: TestA\n\n== gone ==\n(log unavailable: GET /repos/acme/widgets/actions/jobs/1/logs: 410 Gone: Logs expired)"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if fmt.Sprint(src.calls) != "[11 13]" {
		t.Errorf("logs read: %v, want 11 and 13 only", src.calls)
	}
	if got := FailureLog(context.Background(), src, Verdict{Repo: "acme/widgets", Failing: []Failing{{Name: "x", Kind: KindCIInfra, JobID: 5}}}); got != "" {
		t.Errorf("a failure the lane cannot fix read a log: %q", got)
	}
}
