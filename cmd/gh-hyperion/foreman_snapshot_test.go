package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

func readSnapshotFile(t *testing.T, e *nextEnv) foreman.Snapshot {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(e.stateDir, "hyperion", "acme-widgets", "snapshot.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s foreman.Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("snapshot.json is not JSON: %v\n%s", err, data)
	}
	return s
}

func snapshotItem(t *testing.T, s foreman.Snapshot, id string) foreman.SnapshotItem {
	t.Helper()
	for _, it := range s.Items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("snapshot has no item %s: %+v", id, s.Items)
	return foreman.SnapshotItem{}
}

func TestStatusSnapshotWritesBoard(t *testing.T) {
	e := newNextEnv(t)
	newBaseCIFake(t)
	e.setItems(
		boardIssue("PVTI_snap0001", board.InProgress, "feat: lane work", "```hyperion\nclass = \"routine\"\n```\n", "P1", "1", 41),
		boardIssue("PVTI_snap0002", board.Ready, "docs: next up", "", "P2", "", 0),
	)
	code, _, errb := hyp("status", "-C", e.root, "--no-checks", "--snapshot")
	if code != 0 {
		t.Fatalf("status --snapshot: code %d, stderr %q", code, errb)
	}
	s := readSnapshotFile(t, e)
	if s.Version != foreman.SnapshotVersion || s.Project != "acme-widgets" || !s.Taken.Equal(e.now) {
		t.Fatalf("header = %+v, want version %d, acme-widgets, taken %s", s, foreman.SnapshotVersion, e.now)
	}
	if len(s.Items) != 2 || len(s.PullRequests) != 0 {
		t.Fatalf("items %d, pull requests %d, want 2 and 0", len(s.Items), len(s.PullRequests))
	}
	lane1 := snapshotItem(t, s, "PVTI_snap0001")
	if lane1.Status != board.InProgress || lane1.Lane != "1" || lane1.Tier == "" || lane1.Title != "feat: lane work" {
		t.Errorf("lane item = %+v", lane1)
	}
	// Created 2026-12-10T09:00Z, taken 2026-12-12T10:00Z.
	if lane1.AgeSeconds == nil || *lane1.AgeSeconds != 2*86400+3600 {
		t.Errorf("lane item age = %v, want %d", lane1.AgeSeconds, 2*86400+3600)
	}
	if ready := snapshotItem(t, s, "PVTI_snap0002"); ready.Status != board.Ready || ready.Lane != "" {
		t.Errorf("ready item = %+v", ready)
	}
}

func TestStatusWithoutSnapshotWritesNothing(t *testing.T) {
	e := newNextEnv(t)
	e.setItems(boardIssue("PVTI_snap0003", board.Ready, "docs: a", "", "P2", "", 0))
	for _, args := range [][]string{{"--no-checks"}, {"--no-checks", "--json"}} {
		if code, _, errb := hyp(append([]string{"status", "-C", e.root}, args...)...); code != 0 {
			t.Fatalf("status %v: code %d, stderr %q", args, code, errb)
		}
	}
	if _, err := os.Stat(filepath.Join(e.stateDir, "hyperion", "acme-widgets", "snapshot.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("status without --snapshot left a snapshot: %v", err)
	}
}

// The base branch's CI is the one read a snapshot makes of its own.
func TestStatusSnapshotCostsOnlyTheBaseBranchRead(t *testing.T) {
	e := newNextEnv(t)
	base := newBaseCIFake(t)
	e.setItems(boardIssue("PVTI_snap0004", board.InProgress, "feat: x", "", "P1", "1", 42))
	e.gh.prs = []nextFakePR{{Number: 7, State: "OPEN"}}
	before := e.gh.queries
	if code, _, errb := hyp("status", "-C", e.root, "--no-checks", "--snapshot"); code != 0 {
		t.Fatalf("status --snapshot: code %d, stderr %q", code, errb)
	}
	if e.gh.queries != before {
		t.Errorf("the snapshot made %d GitHub queries", e.gh.queries-before)
	}
	if base.queries != 1 {
		t.Errorf("the snapshot read the base branch %d times, want 1", base.queries)
	}
	for _, op := range e.board.Ops() {
		if op != "Project" && op != "Items" {
			t.Errorf("status --snapshot sent board write %q", op)
		}
	}
}

// A lane's tick leaves the pull request it looked at; the snapshot lists it with its checks,
// and drops it once merged, without a call of its own for the pull request.
func TestSnapshotListsOpenPullRequestsFromTick(t *testing.T) {
	e := newNextEnv(t)
	newBaseCIFake(t)
	const id = "PVTI_snap0005"
	e.setItems(boardIssue(id, board.InProgress, "feat: export", "", "P1", "1", 43))
	wt := makeWorktreeWithCommits(t, e.root, "feat/snap-export", 1)
	e.jr.Now = func() time.Time { return e.now.Add(-10 * time.Minute) }
	if _, err := e.jr.Append("acme-widgets", id, lanerec.KindClaim, map[string]any{"worktree": wt, "branch": "feat/snap-export", "base": "origin/main", "lane": "1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.jr.Append("acme-widgets", id, lanerec.KindPush, map[string]any{"sha": "abc123", "branch": "feat/snap-export", "pr": 7}); err != nil {
		t.Fatal(err)
	}
	e.gh.prs = []nextFakePR{{Number: 7, State: "OPEN", Branch: "feat/snap-export", Checks: []map[string]any{greenCheck("build"), failedCheck("lint"), pendingCheck("test")}}}

	look := func() {
		t.Helper()
		ctx := context.Background()
		le, err := openLaneEnv(ctx, e.root)
		if err != nil {
			t.Fatal(err)
		}
		items, err := le.t.List(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		item, err := board.Find(items, id)
		if err != nil {
			t.Fatal(err)
		}
		l, err := le.local(item)
		if err != nil {
			t.Fatal(err)
		}
		var errb bytes.Buffer
		if _, err := le.pullRequest(ctx, item, l, true, &errb); err != nil {
			t.Fatalf("pullRequest: %v (%s)", err, errb.String())
		}
		if errb.Len() != 0 {
			t.Fatalf("pullRequest warned: %s", errb.String())
		}
	}
	look()
	before := e.gh.queries
	if code, _, errb := hyp("status", "-C", e.root, "--no-checks", "--snapshot"); code != 0 {
		t.Fatalf("status --snapshot: code %d, stderr %q", code, errb)
	}
	if e.gh.queries != before {
		t.Errorf("the snapshot made %d GitHub queries", e.gh.queries-before)
	}
	s := readSnapshotFile(t, e)
	if len(s.PullRequests) != 1 {
		t.Fatalf("pull requests = %+v, want one", s.PullRequests)
	}
	pr := s.PullRequests[0]
	if pr.Item != id || pr.PR != 7 || pr.State != "open" || !pr.Seen.Equal(e.now) {
		t.Errorf("pull request = %+v", pr)
	}
	if pr.Checks.Counted != 3 || pr.Checks.Passed != 1 || !reflect.DeepEqual(pr.Checks.Failing, []string{"lint"}) || !reflect.DeepEqual(pr.Checks.Pending, []string{"test"}) {
		t.Errorf("checks = %+v, want 1 of 3 passed, lint failing, test pending", pr.Checks)
	}

	e.gh.prs[0].State = "MERGED"
	look()
	if code, _, errb := hyp("status", "-C", e.root, "--no-checks", "--snapshot"); code != 0 {
		t.Fatalf("status --snapshot: code %d, stderr %q", code, errb)
	}
	if s := readSnapshotFile(t, e); len(s.PullRequests) != 0 {
		t.Errorf("a merged pull request is still listed: %+v", s.PullRequests)
	}
}

func TestSnapshotTimeShowsStaleness(t *testing.T) {
	e := newNextEnv(t)
	newBaseCIFake(t)
	e.setItems(boardIssue("PVTI_snap0006", board.Ready, "docs: b", "", "P2", "", 0))
	if code, _, errb := hyp("status", "-C", e.root, "--no-checks", "--snapshot"); code != 0 {
		t.Fatalf("status --snapshot: code %d, stderr %q", code, errb)
	}
	s := readSnapshotFile(t, e)
	if s.Stale(e.now.Add(30*time.Second), 3*time.Minute) {
		t.Error("a snapshot 30s old is stale at 3m")
	}
	if !s.Stale(e.now.Add(10*time.Minute), 3*time.Minute) {
		t.Error("a snapshot 10m old is not stale at 3m")
	}
	if got := s.Age(e.now.Add(10 * time.Minute)); got != 10*time.Minute {
		t.Errorf("age = %s, want 10m", got)
	}
	if !(foreman.Snapshot{}).Stale(e.now, time.Hour) {
		t.Error("a snapshot with no time is not stale")
	}

	// A later tick moves the time on and rewrites the file whole, leaving no temporary file.
	later := e.now.Add(2 * time.Minute)
	old := clock
	clock = func() time.Time { return later }
	t.Cleanup(func() { clock = old })
	if code, _, errb := hyp("status", "-C", e.root, "--no-checks", "--snapshot"); code != 0 {
		t.Fatalf("status --snapshot: code %d, stderr %q", code, errb)
	}
	if got := readSnapshotFile(t, e); !got.Taken.Equal(later) {
		t.Errorf("taken = %s, want %s", got.Taken, later)
	}
	ents, err := os.ReadDir(filepath.Join(e.stateDir, "hyperion", "acme-widgets"))
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range ents {
		if n := en.Name(); n != "snapshot.json" && n != "snapshot.lock" && filepath.Ext(n) != ".jsonl" {
			t.Errorf("unexpected file %s beside the snapshot", n)
		}
	}
}
