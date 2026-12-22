package view

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReloadBuildsOnceThenOnlyOnAChange(t *testing.T) {
	root := stateDir(t)
	l := NewLoader(options(t, root))
	v, changed, err := l.Reload()
	if err != nil || !changed || len(v.Groups) != 5 {
		t.Fatalf("first reload: changed %v, err %v", changed, err)
	}
	v2, changed, err := l.Reload()
	if err != nil || changed {
		t.Fatalf("reload of an unchanged directory: changed %v, err %v", changed, err)
	}
	if v2.Built != v.Built {
		t.Error("an unchanged reload built a new View")
	}
}

func moveV5ToInbox(t *testing.T, root string) {
	t.Helper()
	p := filepath.Join(root, "acme-widgets", "snapshot.json")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(string(b), `"title": "feat: widget sizes", "status": "Ready"`, `"title": "feat: widget sizes", "status": "Inbox"`, 1)
	if next == string(b) {
		t.Fatal("fixture has changed: the edit matched nothing")
	}
	// Replace the way the foreman does: write beside, then rename. The edit keeps the file's
	// size ("Ready" and "Inbox" are both five bytes), and the new file is given the old one's
	// modification time, as two writes within a coarse clock's resolution would have.
	old, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(root, "acme-widgets", ".snapshot-test")
	if err := os.WriteFile(tmp, []byte(next), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, old.ModTime(), old.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, p); err != nil {
		t.Fatal(err)
	}
	now, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if now.Size() != old.Size() || !now.ModTime().Equal(old.ModTime()) {
		t.Fatalf("size %d to %d, time %v to %v: want both unchanged", old.Size(), now.Size(), old.ModTime(), now.ModTime())
	}
}

func TestReloadSeesAReplacedSnapshot(t *testing.T) {
	root := stateDir(t)
	l := NewLoader(options(t, root))
	if _, _, err := l.Reload(); err != nil {
		t.Fatal(err)
	}
	moveV5ToInbox(t, root)
	v, changed, err := l.Reload()
	if err != nil || !changed {
		t.Fatalf("changed %v, err %v", changed, err)
	}
	ready, _ := v.Group("Ready")
	inbox, _ := v.Group("Inbox")
	if len(ready.Items) != 1 || len(inbox.Items) != 2 {
		t.Errorf("ready %v, inbox %v", ids(ready.Items), ids(inbox.Items))
	}
}

func TestReloadSeesAJournalAppendAndAUsageChange(t *testing.T) {
	root := stateDir(t)
	l := NewLoader(options(t, root))
	if _, _, err := l.Reload(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(root, "acme-widgets", "PVTI_v2.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"time":"2026-12-20T11:45:00Z","kind":"needs_you","fields":{"reason":"stuck"}}` + "\n")
	f.Close()
	if _, changed, err := l.Reload(); err != nil || !changed {
		t.Fatalf("journal append: changed %v, err %v", changed, err)
	}
	if _, changed, _ := l.Reload(); changed {
		t.Fatal("a second reload without a change reported one")
	}
	p := filepath.Join(root, "usage-claude.json")
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), `"used": 0.25`, `"used": 0.30`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := l.Reload(); err != nil || !changed {
		t.Fatalf("usage change: changed %v, err %v", changed, err)
	}
}

// A writer's temporary file appears and goes before its rename; it is not state and must not
// cost a rebuild.
func TestReloadIgnoresAWritersTemporaryFile(t *testing.T) {
	root := stateDir(t)
	l := NewLoader(options(t, root))
	if _, _, err := l.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "acme-widgets", ".snapshot-123"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := l.Reload(); err != nil || changed {
		t.Fatalf("changed %v, err %v", changed, err)
	}
}

func TestReloadKeepsTheLastViewWhenABuildFails(t *testing.T) {
	root := stateDir(t)
	o := options(t, root)
	l := NewLoader(o)
	first, _, err := l.Reload()
	if err != nil {
		t.Fatal(err)
	}
	l.Options.Project = "../bad"
	v, changed, err := l.Reload()
	if err == nil || changed || v.Built != first.Built {
		t.Fatalf("v.Built %v, changed %v, err %v", v.Built, changed, err)
	}
}

func TestReloadWorksBeforeTheProjectDirectoryExists(t *testing.T) {
	o := options(t, t.TempDir())
	l := NewLoader(o)
	v, changed, err := l.Reload()
	if err != nil || !changed || v.Snapshot.Present {
		t.Fatalf("changed %v, err %v, snapshot %+v", changed, err, v.Snapshot)
	}
	if _, changed, _ := l.Reload(); changed {
		t.Fatal("an empty directory reported a change")
	}
}

// startWatch runs Watch until the test ends, and waits for it to stop before the test's state
// directory is removed: a build still under way makes the project directory again.
func startWatch(t *testing.T, ctx context.Context, l *Loader, every time.Duration, out chan<- View, errs chan<- error) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		l.Watch(ctx, every, out, errs)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

func TestWatchSendsTheFirstViewAndThenEachChange(t *testing.T) {
	root := stateDir(t)
	l := NewLoader(options(t, root))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out := make(chan View)
	startWatch(t, ctx, l, 5*time.Millisecond, out, nil)

	recv := func() View {
		t.Helper()
		select {
		case v := <-out:
			return v
		case <-ctx.Done():
			t.Fatal("no View arrived")
			return View{}
		}
	}
	if v := recv(); len(v.Groups[3].Items) != 2 {
		t.Fatalf("first View: Ready = %v", ids(v.Groups[3].Items))
	}
	moveV5ToInbox(t, root)
	if v := recv(); len(v.Groups[3].Items) != 1 {
		t.Fatalf("View after the change: Ready = %v", ids(v.Groups[3].Items))
	}
	select {
	case v := <-out:
		t.Fatalf("a View with no change behind it: %+v", v.Built)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestWatchStopsWhenTheContextIsDone(t *testing.T) {
	l := NewLoader(options(t, stateDir(t)))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		l.Watch(ctx, time.Millisecond, make(chan View), nil) // nobody receives: it must still stop
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Watch did not stop")
	}
}

func TestWatchReportsABuildErrorOnErrs(t *testing.T) {
	o := options(t, stateDir(t))
	o.Project = "../bad"
	l := NewLoader(o)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	errs := make(chan error)
	startWatch(t, ctx, l, time.Millisecond, make(chan View), errs)
	select {
	case err := <-errs:
		if err == nil {
			t.Fatal("nil error")
		}
	case <-ctx.Done():
		t.Fatal("no error arrived")
	}
}
