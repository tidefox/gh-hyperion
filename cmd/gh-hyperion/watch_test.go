package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

func watchVerdict(t *testing.T, args ...string) (int, watch.Verdict, string) {
	t.Helper()
	code, out, errb := hyp(append([]string{"watch"}, args...)...)
	var v watch.Verdict
	if out != "" {
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("%v in %q", err, out)
		}
	}
	return code, v, errb
}

func TestWatchPrintsAVerdict(t *testing.T) {
	newFakeGitHub(t)
	_, sub := project(t, goodAdapter)
	code, v, errb := watchVerdict(t, "-C", sub, "acme/widgets#7", "--since", time.Now().Add(-time.Minute).Format(time.RFC3339))
	if code != 0 || v.Verdict != watch.Red || v.Kind != watch.KindCIFailed || v.SinceSource != "flag" || v.PR != 7 || v.Repo != "acme/widgets" {
		t.Fatalf("code %d, verdict %+v, stderr %q", code, v, errb)
	}
	if len(v.Failing) != 1 || v.Failing[0].Name != "build" || !strings.Contains(v.Failing[0].Log, "--job 9001") {
		t.Errorf("failing %+v", v.Failing)
	}
}

func TestWatchMapsDeadlines(t *testing.T) {
	fg := newFakeGitHub(t)
	_, sub := project(t, goodAdapter) // ci_start_minutes 10, ci_minutes 45
	f := func(since time.Duration) string {
		_, v, _ := watchVerdict(t, "-C", sub, "acme/widgets#7", "--since", time.Now().Add(-since).Format(time.RFC3339))
		return v.Verdict
	}
	fg.pr = "pr_no_rollup.json" // GitHub answers unknown for mergeability, so the wait ends at ci_minutes
	for since, want := range map[time.Duration]string{2 * time.Minute: "pending", 11 * time.Minute: "pending", 60 * time.Minute: "no-start"} {
		if got := f(since); got != want {
			t.Errorf("no checks for %s: %s, want %s", since, got, want)
		}
	}
	fg.pr = "pr_merged.json"
	if got := f(time.Hour); got != "merged" {
		t.Errorf("merged: %s", got)
	}
}

func TestWatchReadsTheClockFromTheJournal(t *testing.T) {
	fg := newFakeGitHub(t)
	fg.pr = "pr_no_rollup.json" // head commit abc123, no checks yet
	_, sub := project(t, goodAdapter)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	// Another commit was pushed two hours ago, and abc123 two minutes ago: the clock is the
	// push of the head commit, so CI has not been late yet.
	jr.Now = func() time.Time { return time.Now().Add(-2 * time.Hour) }
	jr.Append("acme-widgets", "PVTI_x", "push", map[string]any{"sha": "other", "pr": 7})
	jr.Now = func() time.Time { return time.Now().Add(-2 * time.Minute) }
	jr.Append("acme-widgets", "PVTI_x", "push", map[string]any{"sha": "abc123", "pr": 7})
	code, v, errb := watchVerdict(t, "-C", sub, "--item", "PVTI_x", "acme/widgets#7")
	if code != 0 || v.SinceSource != "push" || v.Verdict != watch.Pending || v.ElapsedSecs < 100 || v.ElapsedSecs > 200 {
		t.Fatalf("code %d, %+v, %q", code, v, errb)
	}
	// With no record of the head commit, the fallback is the pull request's own dates.
	code, v, _ = watchVerdict(t, "-C", sub, "--item", "PVTI_unknown", "acme/widgets#7")
	if code != 0 || v.SinceSource != "pr" {
		t.Fatalf("fallback: code %d, %+v", code, v)
	}
}

// Run inside a lane's worktree without --item, watch finds the lane itself: the push the lane
// journaled for the head commit is the clock, not the pull request's creation.
func TestWatchFindsTheLaneItsClockFromTheWorktree(t *testing.T) {
	fg := newFakeGitHub(t)
	fg.pr = "pr_no_rollup.json" // head commit abc123, no checks yet
	_, sub := project(t, goodAdapter)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	jr, err := journal.New("")
	if err != nil {
		t.Fatal(err)
	}
	if err := lanerec.Save(jr, lanerec.Info{Project: "acme-widgets", Item: "PVTI_x", Worktree: sub}); err != nil {
		t.Fatal(err)
	}
	jr.Now = func() time.Time { return time.Now().Add(-2 * time.Minute) }
	jr.Append("acme-widgets", "PVTI_x", "push", map[string]any{"sha": "abc123", "pr": 7})
	code, v, errb := watchVerdict(t, "-C", sub, "acme/widgets#7")
	if code != 0 || v.SinceSource != "push" || v.Verdict != watch.Pending || v.ElapsedSecs < 100 || v.ElapsedSecs > 200 {
		t.Fatalf("code %d, %+v, %q", code, v, errb)
	}
	// Outside any lane the fallback is the pull request's own dates.
	if err := lanerec.RemoveState(jr, "acme-widgets", "PVTI_x"); err != nil {
		t.Fatal(err)
	}
	if _, v, _ = watchVerdict(t, "-C", sub, "acme/widgets#7"); v.SinceSource != "pr" {
		t.Fatalf("outside a lane: %+v", v)
	}
}

func TestWatchUsageAndErrors(t *testing.T) {
	fg := newFakeGitHub(t)
	_, sub := project(t, goodAdapter)
	for _, args := range [][]string{{}, {"a", "b"}, {"-C", sub, "nonsense"}, {"-C", sub, "--since", "yesterday", "acme/widgets#7"}} {
		if code, _, _ := hyp(append([]string{"watch"}, args...)...); code != 2 {
			t.Errorf("watch %v: code %d, want 2", args, code)
		}
	}
	fg.failPR = true
	code, out, errb := hyp("watch", "-C", sub, "acme/widgets#7")
	if code != 1 || out != "" || !strings.Contains(errb, "502") {
		t.Errorf("an API error: code %d, out %q, err %q", code, out, errb)
	}
	if code, _, errb := hyp("watch", "-C", t.TempDir(), "acme/widgets#7"); code != 1 || !strings.Contains(errb, ".hyperion.toml") {
		t.Errorf("no adapter: code %d, err %q", code, errb)
	}
}
