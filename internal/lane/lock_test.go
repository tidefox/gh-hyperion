//go:build unix

package lane

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestLockHelperProcess is a subprocess helper for cross-process flock tests. It does nothing
// unless HYP_LOCK_TEST_PATH is set.
func TestLockHelperProcess(t *testing.T) {
	path := os.Getenv("HYP_LOCK_TEST_PATH")
	if path == "" {
		return
	}
	holdFor, err := time.ParseDuration(os.Getenv("HYP_LOCK_TEST_HOLD"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "bad hold duration: %v\n", err)
		os.Exit(2)
	}
	release, err := Lock(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper Lock: %v\n", err)
		os.Exit(2)
	}
	fmt.Println("locked")
	time.Sleep(holdFor)
	if marker := os.Getenv("HYP_LOCK_TEST_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("released\n"), 0o600)
	}
	release()
	os.Exit(0)
}

func TestLockWaitsForHolderToRelease(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "claim.lock")
	marker := filepath.Join(dir, "released")

	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelperProcess$")
	cmd.Env = append(os.Environ(),
		"HYP_LOCK_TEST_PATH="+path,
		"HYP_LOCK_TEST_HOLD=100ms",
		"HYP_LOCK_TEST_MARKER="+marker,
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Wait() })

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "locked" {
		t.Fatalf("helper failed to acquire lock: line=%q err=%v stderr=%q", line, err, stderr.String())
	}

	start := time.Now()
	release, err := Lock(path)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Lock failed while holder released after 100ms: %v", err)
	}
	defer release()

	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("Lock returned before holder released the lock (marker missing: %v)", err)
	}
	if elapsed < 80*time.Millisecond {
		t.Errorf("Lock returned too early (%v); expected it to wait for holder", elapsed)
	}
}

func TestLockRefusesAfterLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claim.lock")
	release, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	var notice bytes.Buffer
	limit := 120 * time.Millisecond
	start := time.Now()
	_, err = lockWait(path, limit, 20*time.Millisecond, &notice)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected Lock to refuse after limit while holder kept lock")
	}
	if elapsed < limit {
		t.Errorf("refused too early: %v < %v", elapsed, limit)
	}
	if elapsed > 2*time.Second {
		t.Errorf("waited far past limit: %v", elapsed)
	}
	wantMsg := fmt.Sprintf("another claim or plan is running for this project (lock %s) after waiting ", path)
	if !strings.Contains(err.Error(), wantMsg) {
		t.Errorf("err = %q, want substring %q", err.Error(), wantMsg)
	}
	wantNotice := fmt.Sprintf("waiting for another claim or plan (lock %s)\n", path)
	if got := notice.String(); got != wantNotice {
		t.Errorf("notice = %q, want exactly once %q", got, wantNotice)
	}
}

func TestLockImmediateDoesNotAnnounce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claim.lock")
	var notice bytes.Buffer
	release, err := lockWait(path, time.Second, 20*time.Millisecond, &notice)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if notice.Len() != 0 {
		t.Errorf("immediate lock wrote notice %q, want empty", notice.String())
	}
}

func TestLockTwoWaitersSerialize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claim.lock")
	releaseFirst, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}

	type window struct {
		enter, exit time.Time
		notice      string
		err         error
	}
	results := make([]window, 2)
	var active, maxActive atomic.Int32
	var wg sync.WaitGroup

	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			var buf bytes.Buffer
			rel, err := lockWait(path, 5*time.Second, 15*time.Millisecond, &buf)
			if err != nil {
				results[idx] = window{err: err, notice: buf.String()}
				return
			}
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			enter := time.Now()
			time.Sleep(40 * time.Millisecond)
			exit := time.Now()
			active.Add(-1)
			rel()
			results[idx] = window{enter: enter, exit: exit, notice: buf.String()}
		}(i)
	}

	// Let both waiters enter the wait loop before releasing the initial holder.
	time.Sleep(40 * time.Millisecond)
	releaseFirst()
	wg.Wait()

	for i, r := range results {
		if r.err != nil {
			t.Fatalf("waiter %d failed: %v", i, r.err)
		}
		wantNotice := fmt.Sprintf("waiting for another claim or plan (lock %s)\n", path)
		if r.notice != wantNotice {
			t.Errorf("waiter %d notice = %q, want %q", i, r.notice, wantNotice)
		}
	}
	if got := maxActive.Load(); got != 1 {
		t.Errorf("max concurrent lock holders = %d, want 1", got)
	}
	a, b := results[0], results[1]
	if !(a.exit.Before(b.enter) || a.exit.Equal(b.enter) || b.exit.Before(a.enter) || b.exit.Equal(a.enter)) {
		t.Errorf("waiters overlapped: [0]=%v..%v, [1]=%v..%v", a.enter, a.exit, b.enter, b.exit)
	}
}

func TestLockDefaultWait(t *testing.T) {
	if LockWait != 60*time.Second {
		t.Errorf("LockWait = %v, want 60s", LockWait)
	}
}
