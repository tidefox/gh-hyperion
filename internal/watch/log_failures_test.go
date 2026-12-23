package watch

import (
	"fmt"
	"strings"
	"testing"
)

func screenDump(b *strings.Builder, n int) {
	for i := 1; i <= n; i++ {
		fmt.Fprintf(b, "screen row %04d %s\n", i, strings.Repeat(".", 60))
	}
}

func tailOf(t *testing.T, log string) string {
	t.Helper()
	got, err := Tail(strings.NewReader(log))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func checkBounds(t *testing.T, got string) {
	t.Helper()
	if n := strings.Count(got, "\n") + 1; len(got) > LogBytes || n > LogLines {
		t.Errorf("%d bytes and %d lines are over the bounds", len(got), n)
	}
}

func TestTailListsFailuresCutByAScreenDump(t *testing.T) {
	var b strings.Builder
	b.WriteString("=== RUN   TestScreen\n" +
		"2026-12-12T09:00:00Z --- FAIL: TestScreen (0.01s)\n" +
		"    screen_test.go:42: wrong screen:\n" +
		"    --- FAIL: TestScreen/narrow (0.00s)\n" +
		"panic: boom [recovered]\n" +
		"--- FAIL: TestScreen (0.01s)\n" +
		"FAIL\tacme/widgets/ui\t0.2s\n" +
		"./draw.go:7:3: undefined: x\n" +
		"FAIL\n")
	screenDump(&b, 500)
	b.WriteString("##[error]Process completed with exit code 1.\n--- FAIL: TestCleanup\n")

	got := tailOf(t, b.String())
	want := "--- FAIL: TestScreen (0.01s)\n" +
		"screen_test.go:42: wrong screen:\n" +
		"--- FAIL: TestScreen/narrow (0.00s)\n" +
		"panic: boom [recovered]\n" +
		"FAIL acme/widgets/ui 0.2s\n" +
		"./draw.go:7:3: undefined: x\n" +
		"(earlier output cut)\nscreen row "
	if !strings.HasPrefix(got, want) {
		t.Errorf("got:\n%s\nwant it to start:\n%s", got, want)
	}
	if !strings.HasSuffix(got, "##[error]Process completed with exit code 1.") || strings.Contains(got, "TestCleanup") {
		t.Errorf("the tail is wrong:\n%s", got)
	}
	checkBounds(t, got)
}

func TestTailDoesNotRepeatAFailureTheTailKeeps(t *testing.T) {
	var b strings.Builder
	b.WriteString("--- FAIL: TestA\n")
	screenDump(&b, 500)
	b.WriteString("--- FAIL: TestA\n--- FAIL: TestB\n")
	got := tailOf(t, b.String())
	for _, name := range []string{"TestA", "TestB"} {
		if n := strings.Count(got, name); n != 1 {
			t.Errorf("%s is there %d times:\n%s", name, n, got)
		}
	}
	checkBounds(t, got)
}

func TestTailListsAFailureThatMakingRoomPushesOut(t *testing.T) {
	var b strings.Builder
	b.WriteString("--- FAIL: TestEarly\n")
	screenDump(&b, 100)
	b.WriteString("--- FAIL: TestEdge\n")
	for i := 1; i < LogLines; i++ {
		fmt.Fprintf(&b, "row %d\n", i)
	}
	got := tailOf(t, b.String())
	if !strings.HasPrefix(got, "--- FAIL: TestEarly\n--- FAIL: TestEdge\n(earlier output cut)\n") {
		t.Errorf("got:\n%s", got)
	}
	checkBounds(t, got)
}

func TestTailPutsTestNamesBeforeMessagesWhenThereAreTooMany(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 1000; i++ {
		fmt.Fprintf(&b, "    a_test.go:%d: %s\n", i, strings.Repeat("m", 100))
	}
	b.WriteString("--- FAIL: TestLast\n")
	screenDump(&b, 500)
	got := tailOf(t, b.String())
	if !strings.HasPrefix(got, "a_test.go:1: ") || !strings.Contains(got, "\n--- FAIL: TestLast\n(earlier output cut)\nscreen row ") {
		t.Errorf("got:\n%s", got)
	}
	if !strings.HasSuffix(got, "screen row 0500 "+strings.Repeat(".", 60)) {
		t.Errorf("the end of the log is lost:\n%s", got)
	}
	checkBounds(t, got)
}
