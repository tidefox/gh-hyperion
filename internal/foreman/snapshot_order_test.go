package foreman

import (
	"sync"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

func TestReadingsGoIntoTheSnapshotInOrder(t *testing.T) {
	jr := &journal.Journal{Root: t.TempDir(), Now: time.Now}
	const project = "acme-widgets"
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	reading := func(item string, n int, verdict string, after time.Duration) SnapshotPR {
		return SnapshotPR{Item: item, PR: n, State: "open", Verdict: verdict, Seen: at.Add(after)}
	}
	see := func(p SnapshotPR) {
		t.Helper()
		if err := WritePRSeen(jr, project, p); err != nil {
			t.Fatal(err)
		}
	}
	see(reading("I1", 7, watch.Pending, 0))
	if _, err := ReadSnapshot(jr, project); err == nil {
		t.Fatal("a reading made a snapshot, which only a tick does")
	}
	items := []board.Item{{ID: "I1", Lane: "1", Status: board.InProgress}, {ID: "I2", Lane: "2", Status: board.InProgress}, {ID: "I3", Status: board.Ready}}
	if err := WriteSnapshot(jr, BuildSnapshot(project, at, items, nil, ReadPRSeen(jr, project, items))); err != nil {
		t.Fatal(err)
	}
	want := func(prs ...SnapshotPR) {
		t.Helper()
		s, err := ReadSnapshot(jr, project)
		if err != nil || !s.Taken.Equal(at) || len(s.Items) != 3 || len(s.PullRequests) != len(prs) {
			t.Fatalf("%v, %+v", err, s)
		}
		for i, p := range prs {
			if got := s.PullRequests[i]; got.PR != p.PR || got.Verdict != p.Verdict || !got.Seen.Equal(p.Seen) {
				t.Errorf("got %+v, want %+v", got, p)
			}
		}
	}
	green := reading("I1", 7, watch.Green, 30*time.Second)
	see(green)
	want(green)
	see(reading("I1", 7, watch.Pending, 20*time.Second)) // an older one, late
	want(green)
	first := reading("I2", 3, watch.Pending, 40*time.Second)
	see(first)
	see(reading("I3", 9, watch.Pending, 40*time.Second)) // in no lane
	want(first, green)
	merged := reading("I1", 7, watch.Merged, 50*time.Second)
	merged.State = "merged"
	see(merged) // the next tick's to take off
	want(first, green)
	if p, ok := ReadPRSeenOf(jr, project, "I1"); !ok || p.Verdict != watch.Merged {
		t.Errorf("the lane's last reading: %+v", p)
	}
	next := reading("I1", 11, watch.Pending, 45*time.Second) // another pull request
	see(next)
	want(first, next)
}

// Polls and ticks that write at once lose no reading.
func TestReadingsAndSnapshotsWrittenAtOnce(t *testing.T) {
	jr := &journal.Journal{Root: t.TempDir(), Now: time.Now}
	const project = "acme-widgets"
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	items := []board.Item{{ID: "I1", Lane: "1", Status: board.InProgress}, {ID: "I2", Lane: "2", Status: board.InProgress}}
	const last = 20
	var wg sync.WaitGroup
	for i, it := range items {
		wg.Go(func() {
			for s := range last + 1 {
				if err := WritePRSeen(jr, project, SnapshotPR{Item: it.ID, PR: i + 1, State: "open", Verdict: watch.Pending, Seen: at.Add(time.Duration(s) * time.Second)}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Go(func() {
		for range last {
			if err := UpdateSnapshot(jr, project, func() (Snapshot, bool) {
				return BuildSnapshot(project, at, items, nil, ReadPRSeen(jr, project, items)), true
			}); err != nil {
				t.Error(err)
			}
		}
	})
	wg.Wait()
	s, err := ReadSnapshot(jr, project)
	if err != nil || len(s.PullRequests) != 2 {
		t.Fatalf("%v, %+v", err, s)
	}
	for _, p := range s.PullRequests {
		if !p.Seen.Equal(at.Add(last * time.Second)) {
			t.Errorf("%s was last seen at %s", p.Item, p.Seen)
		}
	}
}
