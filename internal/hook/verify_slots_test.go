//go:build unix

package hook

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// slotLane is lane with host.verify_slots set in the host overlay ("" writes no overlay).
func slotLane(t *testing.T, overlay string) (*journal.Journal, lanerec.Info) {
	t.Helper()
	cfg := t.TempDir()
	t.Setenv("HYPERION_HOME", cfg)
	if overlay != "" {
		if err := os.WriteFile(filepath.Join(cfg, "acme-widgets.toml"), []byte(overlay), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	jr, rec, _ := lane(t)
	old := slotPoll
	slotPoll = 5 * time.Millisecond
	t.Cleanup(func() { slotPoll = old })
	return jr, rec
}

func hold(t *testing.T, jr *journal.Journal, n int) func() {
	t.Helper()
	release, ok, err := trySlot(slotPath(jr.Root, n))
	if err != nil || !ok {
		t.Fatalf("slot %d: ok %v, %v", n, ok, err)
	}
	t.Cleanup(release)
	return release
}

func passing() *fakeRun { return &fakeRun{outputs: []string{"ok"}, codes: []int{0}} }

func TestVerifyWithoutSlotsSetDoesNotWait(t *testing.T) {
	jr, rec := slotLane(t, "")
	hold(t, jr, 0)
	f := passing()
	if a := Verify(context.Background(), jr, rec, "s", f.run); a.Block || a.Notice != "" || f.calls != 1 {
		t.Fatalf("answer = %+v, ran %d times", a, f.calls)
	}
	if e := lastVerdict(t, jr, rec); e.Fields["slot_wait_seconds"] != nil {
		t.Errorf("entry = %+v", e)
	}
}

func TestVerifyWaitsForASlotAndJournalsTheWait(t *testing.T) {
	jr, rec := slotLane(t, "[host]\nverify_slots = 2\n")
	first := hold(t, jr, 0)
	hold(t, jr, 1)
	go func() {
		time.Sleep(1100 * time.Millisecond)
		first()
	}()
	f := passing()
	start := time.Now()
	if a := Verify(context.Background(), jr, rec, "s", f.run); a.Block || a.Notice != "" {
		t.Fatalf("answer = %+v", a)
	}
	if time.Since(start) < time.Second || f.calls != 1 {
		t.Fatalf("ran %d times after %s", f.calls, time.Since(start))
	}
	// The command keeps its whole limit: the wait is not taken out of it.
	if f.timeout != 7*time.Minute {
		t.Errorf("timeout = %s", f.timeout)
	}
	if e := lastVerdict(t, jr, rec); e.Fields["slot_wait_seconds"] != float64(1) {
		t.Errorf("entry = %+v", e)
	}
	// The slot is given back when verify ends.
	hold(t, jr, 0)
}

func TestVerifyHoldsItsSlotWhileTheCommandRuns(t *testing.T) {
	jr, rec := slotLane(t, "[host]\nverify_slots = 1\n")
	Verify(context.Background(), jr, rec, "s", func(context.Context, string, string, time.Duration) (string, int, bool) {
		if release, ok, _ := trySlot(slotPath(jr.Root, 0)); ok {
			release()
			t.Error("the slot was free while verify ran")
		}
		return "", 0, false
	})
}

func TestVerifyThatNeverGetsASlotEndsAsFailedWithoutRunning(t *testing.T) {
	jr, rec := slotLane(t, "[host]\nverify_slots = 1\n")
	hold(t, jr, 0)
	old := slotLimit
	slotLimit = func(time.Duration) time.Duration { return 20 * time.Millisecond }
	t.Cleanup(func() { slotLimit = old })
	f := passing()
	a := Verify(context.Background(), jr, rec, "s", f.run)
	if a.Block || !strings.Contains(a.Notice, "no verify slot came free") || f.calls != 0 {
		t.Fatalf("answer = %+v, ran %d times", a, f.calls)
	}
	// Not a verify try: the command never ran.
	if got := strings.Join(kinds(jr, rec), ","); got != lanerec.KindFailure {
		t.Errorf("journal = %s", got)
	}
	es := mustRead(t, jr, rec)
	if es[0].Fields["slot_wait_seconds"] == nil {
		t.Errorf("entry = %+v", es[0])
	}
	if b, _ := ReadBeat(jr, rec.Project, rec.Item); b.Event != "Stop" || !b.Failed {
		t.Errorf("beat = %+v", b)
	}
}

// TestSlotHolderProcess is not a test: it is the process the next test kills.
func TestSlotHolderProcess(t *testing.T) {
	path := os.Getenv("HYP_TEST_SLOT")
	if path == "" {
		return
	}
	if _, ok, err := trySlot(path); err != nil || !ok {
		os.Exit(1)
	}
	fmt.Println("held")
	io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func TestSlotIsFreedWhenItsHolderIsKilled(t *testing.T) {
	path := slotPath(t.TempDir(), 0)
	cmd := exec.Command(os.Args[0], "-test.run=^TestSlotHolderProcess$")
	cmd.Env = append(os.Environ(), "HYP_TEST_SLOT="+path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "held\n" {
		t.Fatalf("holder said %q, %v", line, err)
	}
	if _, ok, err := trySlot(path); err != nil || ok {
		t.Fatalf("taken twice: ok %v, %v", ok, err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	release, ok, err := trySlot(path)
	if err != nil || !ok {
		t.Fatalf("after the holder was killed: ok %v, %v", ok, err)
	}
	release()
}
