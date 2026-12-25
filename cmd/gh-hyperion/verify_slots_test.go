//go:build unix

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// slotOverlay sets host.verify_slots = 1 for the made-up project. It moves HYPERION_HOME, so
// it is called before anything reads or writes the state directory.
func slotOverlay(t *testing.T) {
	t.Helper()
	cfg := t.TempDir()
	t.Setenv("HYPERION_HOME", cfg)
	if err := os.WriteFile(filepath.Join(cfg, "acme-widgets.toml"), []byte("[host]\nverify_slots = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// holdSlot takes the only slot, as another command on the host would.
func holdSlot(t *testing.T, jr *journal.Journal) func() {
	t.Helper()
	release, _, err := hook.TakeSlot(context.Background(), jr.Root, 1, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	return release
}

// slotFree says whether the only slot can be taken at once.
func slotFree(jr *journal.Journal) bool {
	release, _, err := hook.TakeSlot(context.Background(), jr.Root, 1, time.Millisecond, nil)
	if err != nil {
		return false
	}
	release()
	return true
}

func shortMinutes(t *testing.T, d time.Duration) {
	t.Helper()
	old := minuteUnit
	minuteUnit = d
	t.Cleanup(func() { minuteUnit = old })
}

func entryOf(t *testing.T, jr *journal.Journal, kind string) journal.Entry {
	t.Helper()
	es, err := jr.Read("acme-widgets", "PVTI_x")
	if err != nil {
		t.Fatal(err)
	}
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Kind == kind {
			return es[i]
		}
	}
	t.Fatalf("no %s entry in %+v", kind, es)
	return journal.Entry{}
}

func noEntry(t *testing.T, jr *journal.Journal, kind string) {
	t.Helper()
	es, _ := jr.Read("acme-widgets", "PVTI_x")
	for _, e := range es {
		if e.Kind == kind {
			t.Errorf("unexpected %s entry: %+v", kind, e)
		}
	}
}

func slotPush(laneDir string) (int, string) {
	var out, errb bytes.Buffer
	code := run([]string{"push", "-C", laneDir}, &out, &errb)
	return code, errb.String()
}

// The wait is journaled, and the command's own limit (2s here) starts after it: 1.2s of
// waiting and a 1.2s command together are past it.
func TestPushPrePRWaitsForAVerifySlot(t *testing.T) {
	slotOverlay(t)
	ran := filepath.Join(t.TempDir(), "ran")
	laneDir, jr, _ := prePRLane(t, "sleep 1.2; touch "+ran)
	shortMinutes(t, 2*time.Second)
	release := holdSlot(t, jr)
	go func() {
		time.Sleep(1200 * time.Millisecond)
		if _, err := os.Stat(ran); err == nil {
			t.Error("pre_pr ran while the slot was held")
		}
		release()
	}()
	if code, errs := slotPush(laneDir); code != 0 {
		t.Fatalf("code %d, err %q", code, errs)
	}
	e := entryOf(t, jr, lanerec.KindVerifyPassed)
	if w, _ := e.Fields["slot_wait_seconds"].(float64); w < 1 {
		t.Errorf("entry = %+v", e)
	}
}

func TestPushPrePRThatNeverGetsASlotIsNotRun(t *testing.T) {
	slotOverlay(t)
	ran := filepath.Join(t.TempDir(), "ran")
	laneDir, jr, _ := prePRLane(t, "touch "+ran)
	shortMinutes(t, 50*time.Millisecond)
	holdSlot(t, jr)
	code, errs := slotPush(laneDir)
	if code != 1 || !strings.Contains(errs, "commands.pre_pr did not run: no verify slot came free") {
		t.Fatalf("code %d, err %q", code, errs)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("pre_pr ran")
	}
	noEntry(t, jr, lanerec.KindPrePRFailed)
	noEntry(t, jr, lanerec.KindVerifyPassed)
	e := entryOf(t, jr, lanerec.KindPushFailed)
	if r, _ := e.Fields["reason"].(string); !strings.Contains(r, "did not run") || e.Fields["slot_wait_seconds"] == nil {
		t.Errorf("entry = %+v", e)
	}
}

func TestPushPrePRHoldsTheSlotAndAFailureRecordsTheWait(t *testing.T) {
	slotOverlay(t)
	started, goOn := filepath.Join(t.TempDir(), "started"), filepath.Join(t.TempDir(), "go")
	laneDir, jr, _ := prePRLane(t, "touch "+started+"; while [ ! -f "+goOn+" ]; do sleep 0.05; done; exit 1")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 600 {
			if _, err := os.Stat(started); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if slotFree(jr) {
			t.Error("the slot was free while pre_pr ran")
		}
		os.WriteFile(goOn, nil, 0o600)
	}()
	code, errs := slotPush(laneDir)
	<-done
	if code != 1 {
		t.Fatalf("code %d, err %q", code, errs)
	}
	if e := entryOf(t, jr, lanerec.KindPrePRFailed); e.Fields["slot_wait_seconds"] == nil {
		t.Errorf("entry = %+v", e)
	}
	if !slotFree(jr) {
		t.Error("the slot was not given back")
	}
}

func TestPushSkippedPrePRTakesNoSlot(t *testing.T) {
	slotOverlay(t)
	laneDir, jr, _ := prePRLane(t, "true")
	sha := gitIn(t, laneDir, "rev-parse", "HEAD")
	if _, err := jr.Append("acme-widgets", "PVTI_x", lanerec.KindClaim, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := jr.Append("acme-widgets", "PVTI_x", lanerec.KindVerifyPassed, map[string]any{
		"state": lanerec.VerdictPass, "sha": sha, "dirty": false, "command": "true",
	}); err != nil {
		t.Fatal(err)
	}
	shortMinutes(t, 50*time.Millisecond)
	holdSlot(t, jr)
	if code, errs := slotPush(laneDir); code != 0 {
		t.Fatalf("code %d, err %q", code, errs)
	}
	entryOf(t, jr, lanerec.KindPrePRSkipped)
}

// slotRebase is a lane behind main, on a host with one slot.
func slotRebase(t *testing.T, verify string) *rebaseEnv {
	t.Helper()
	slotOverlay(t)
	e := newRebaseEnv(t, verify)
	e.mainMoves("b.txt", "two\n")
	return e
}

// setPrePR adds commands.pre_pr to the project's adapter.
func (e *rebaseEnv) setPrePR(command string) {
	e.t.Helper()
	path := filepath.Join(e.rec.Root, ".hyperion.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		e.t.Fatal(err)
	}
	s := strings.Replace(string(b), "[commands]\n", "[commands]\npre_pr = "+quote(command)+"\n", 1)
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// The rebase's verify and then its push's pre_pr each take the one slot, so the first is given
// back before the second asks. The branch is not touched while the rebase waits.
func TestRebaseVerifyWaitsForAVerifySlotAndGivesItBackBeforeThePush(t *testing.T) {
	e := slotRebase(t, "true")
	e.setPrePR("test -f a.txt")
	release := holdSlot(t, e.jr)
	go func() {
		time.Sleep(1200 * time.Millisecond)
		if got := e.head(); got != e.pushedA {
			t.Errorf("head moved to %s while the rebase waited", got)
		}
		release()
	}()
	res, code, errs := e.rebase()
	if code != 0 || res.Outcome != rebaseDone {
		t.Fatalf("code %d, result %+v, err %q", code, res, errs)
	}
	es, _ := e.jr.Read(e.rec.Project, e.rec.Item)
	waits := map[any]float64{}
	for _, x := range es {
		if w, ok := x.Fields["slot_wait_seconds"].(float64); ok && x.Kind == lanerec.KindVerifyPassed {
			waits[x.Fields["source"]] = w
		}
	}
	if _, ok := waits["pre_pr"]; !ok || waits["rebase"] < 1 {
		t.Errorf("waits = %v", waits)
	}
}

func TestRebaseVerifyThatNeverGetsASlotIsNotRun(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	e := slotRebase(t, "touch "+ran)
	shortMinutes(t, time.Millisecond) // lane_turn_minutes is 30 by default
	holdSlot(t, e.jr)
	_, code, errs := e.rebase()
	if code != 1 || !strings.Contains(errs, "commands.verify did not run: no verify slot came free") {
		t.Fatalf("code %d, err %q", code, errs)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("verify ran")
	}
	if e.head() != e.pushedA || e.remoteBranch() != e.pushedA {
		t.Error("the branch moved")
	}
	noEntry(t, e.jr, lanerec.KindRebaseFailed)
	if x := entryOf(t, e.jr, lanerec.KindPushFailed); x.Fields["slot_wait_seconds"] == nil {
		t.Errorf("entry = %+v", x)
	}
}

func TestRebaseVerifyFailureRecordsTheWait(t *testing.T) {
	e := slotRebase(t, "exit 1")
	if _, code, errs := e.rebase(); code != rebaseFailedExit {
		t.Fatalf("code %d, err %q", code, errs)
	}
	if x := entryOf(t, e.jr, lanerec.KindRebaseFailed); x.Fields["slot_wait_seconds"] == nil {
		t.Errorf("entry = %+v", x)
	}
	if !slotFree(e.jr) {
		t.Error("the slot was not given back")
	}
}
