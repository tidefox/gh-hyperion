package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

func usageEnv(t *testing.T, now time.Time) string {
	t.Helper()
	state := filepath.Join(t.TempDir(), "state")
	t.Setenv("XDG_STATE_HOME", state)
	old := usageNow
	usageNow = func() time.Time { return now }
	t.Cleanup(func() { usageNow = old })
	return filepath.Join(state, "hyperion")
}

func usageFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "usage", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func runUsage(in string, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := runWith(append([]string{"usage"}, args...), strings.NewReader(in), &out, &errb)
	return code, out.String(), errb.String()
}

func TestUsageRecordWritesTheSnapshotAndShowReadsIt(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	root := usageEnv(t, now)
	code, out, errs := runUsage(usageFixture(t, "claude-statusline.json"), "record", "--harness", "claude")
	if code != 0 || out != "" || errs != "" {
		t.Fatalf("record = %d, %q, %q; want 0 and silence", code, out, errs)
	}
	s, err := quota.Read(root, "claude")
	if err != nil || len(s.Windows) != 2 || s.Windows["five_hour"].Used != 0.375 {
		t.Fatalf("snapshot = %+v, %v", s, err)
	}

	usageNow = func() time.Time { return now.Add(90 * time.Second) }
	code, out, errs = runUsage("", "show")
	if code != 0 || errs != "" {
		t.Fatalf("show = %d, %q", code, errs)
	}
	for _, want := range []string{"pool claude: newest reading 2m ago", "five_hour", "37.5% used", "seven_day", "12.5% used", "source claude-statusline", "(in 2h59m)"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output lacks %q:\n%s", want, out)
		}
	}
}

func TestUsageRecordWithoutRateLimitsWritesNothing(t *testing.T) {
	root := usageEnv(t, time.Now())
	code, out, errs := runUsage(usageFixture(t, "claude-statusline-no-limits.json"), "record", "--harness", "claude")
	if code != 0 || out != "" || errs != "" {
		t.Fatalf("record = %d, %q, %q; want 0 and silence", code, out, errs)
	}
	if _, err := os.Stat(root); err == nil {
		t.Error("the state directory was made for input with no readings")
	}
}

func TestUsageRecordRefusesInputItCannotRead(t *testing.T) {
	root := usageEnv(t, time.Now())
	code, _, errs := runUsage("not json", "record", "--harness", "claude")
	if code != 1 || !strings.Contains(errs, "usage record:") {
		t.Errorf("record = %d, %q; want 1 and a reason", code, errs)
	}
	if _, err := os.Stat(root); err == nil {
		t.Error("the state directory was made for unreadable input")
	}
}

func TestUsageShowWithNoSnapshotFails(t *testing.T) {
	usageEnv(t, time.Now())
	code, out, errs := runUsage("", "show")
	if code != 1 || out != "" || !strings.Contains(errs, "no snapshot for pool claude") {
		t.Errorf("show = %d, %q, %q", code, out, errs)
	}
}

func TestUsageBadUsage(t *testing.T) {
	usageEnv(t, time.Now())
	for _, args := range [][]string{{}, {"nope"}, {"record"}, {"record", "--harness", "unknown"}, {"show", "extra"}, {"show", "--harness", "claude"}} {
		if code, _, _ := runUsage("{}", args...); code != 2 {
			t.Errorf("hyp usage %v = %d, want 2", args, code)
		}
	}
}
