//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
)

// runEnv is a claimed headless lane with no Rex on PATH, on a clock that only the foreman's
// sleeping moves. Its hyp ops run in this process and are recorded, as are its reopens.
type runEnv struct {
	*laneEnvT
	now     time.Time
	ops     []string
	reopens []string
	hold    func() func()
}

func newRunEnv(t *testing.T) *runEnv {
	e, hold := headlessHeld(t)
	r := &runEnv{laneEnvT: e, hold: hold, now: time.Now().UTC().Add(time.Minute)} // strictly after the claim
	clock = func() time.Time { return r.now }
	e.jr.Now = clock
	// git alone is on PATH: the lane's checks need it, and there is no rex to find.
	git, err := lookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	oldSleep, oldHyp, oldReopen := foremanSleep, foremanHyp, foremanReopen
	t.Cleanup(func() {
		clock, foremanSleep, foremanHyp, foremanReopen = time.Now, oldSleep, oldHyp, oldReopen
	})
	foremanSleep = func(_ context.Context, d time.Duration) error { return errors.New("over") }
	foremanHyp = func(_ context.Context, argv []string) (string, error) {
		r.ops = append(r.ops, argv[0])
		code, out, errb := hyp(argv...)
		if code != 0 {
			return "", errors.New(errb)
		}
		return out, nil
	}
	foremanReopen = func(_, item, prompt string, _ bool) error {
		r.reopens = append(r.reopens, prompt)
		return nil
	}
	return r
}

func (r *runEnv) foreman(t *testing.T, args ...string) string {
	t.Helper()
	// No plan unless a test asks for one (foreman_run_background_test.go).
	code, out, errb := hyp(append([]string{"foreman", "run", "-C", r.root, "--plan=false"}, args...)...)
	if code != 0 {
		t.Fatalf("foreman run: code %d, out %q, err %q", code, out, errb)
	}
	return out
}

func TestForemanRunWakesAHeadlessLaneAndWritesItsLogAndSnapshot(t *testing.T) {
	r := newRunEnv(t)
	head := r.commit(t)
	r.pushed(t, head, 7) // the fake pull request is red
	r.beat(t, hook.Beat{Event: "Stop", Time: r.now})

	out := r.foreman(t, "--dry", "--once")
	if !strings.Contains(out, "dry run") || !strings.Contains(out, "op 1: hyp") || len(r.ops)+len(r.reopens) != 0 {
		t.Fatalf("dry: ops %v, reopens %v, out:\n%s", r.ops, r.reopens, out)
	}
	state := filepath.Join(r.jr.Root, "acme-widgets")
	if _, err := os.Stat(filepath.Join(state, "snapshot.json")); err == nil {
		t.Error("a dry run wrote the snapshot")
	}

	// While its turn runs, the lane is left alone.
	release := r.hold()
	r.foreman(t, "--once")
	if len(r.ops)+len(r.reopens) != 0 {
		t.Fatalf("a running turn: ops %v, reopens %v", r.ops, r.reopens)
	}
	release()

	out = r.foreman(t, "--once")
	if len(r.reopens) != 1 || !strings.Contains(strings.Join(r.ops, " "), "wake-decision") {
		t.Fatalf("wake: ops %v, reopens %d, out:\n%s", r.ops, len(r.reopens), out)
	}
	log, err := os.ReadFile(filepath.Join(state, "foreman.log"))
	if err != nil || !strings.Contains(string(log), " foreman: PVTI_claim0102 ") || !strings.Contains(string(log), " wake ci_failed ") {
		t.Errorf("foreman.log: %v\n%s", err, log)
	}
	if _, err := os.Stat(filepath.Join(state, "snapshot.json")); err != nil {
		t.Error("no snapshot:", err)
	}
}

func TestForemanRunClosesAMergedHeadlessLane(t *testing.T) {
	r := newRunEnv(t)
	head := r.commit(t)
	r.pushed(t, head, 7)
	r.gh.pr = "pr_merged.json"
	r.s.On("SetStatus", "set-status-in-progress.json")
	var closed []string
	foremanHyp = func(_ context.Context, argv []string) (string, error) {
		closed = append(closed, argv[0]+" "+argv[1])
		return "", nil
	}
	out := r.foreman(t, "--once")
	if got := strings.Join(closed, ","); got != "board move,lane done" || !strings.Contains(out, "op 3: close_pane") || strings.Contains(out, "stopped:") {
		t.Fatalf("ops %q, out:\n%s", got, out)
	}
}

// One foreman per project: the second is refused by name, rex/foreman.lua gets nothing to do,
// and status and next find the first by its lock.
func TestForemanRunHoldsItsProject(t *testing.T) {
	r := newRunEnv(t)
	release, err := foreman.HoldRun(r.jr, "acme-widgets", foreman.RunInfo{PID: 4242, Since: r.now, Dir: r.root})
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	if code, _, errb := hyp("foreman", "run", "-C", r.root, "--once"); code != 1 || !strings.Contains(errb, "pid 4242") {
		t.Fatalf("second foreman: code %d, err %q", code, errb)
	}
	if s := r.tick(t, "exited", ""); s.Action != foreman.ActNone || len(s.Ops) != 0 || !strings.Contains(s.Reason, "pid 4242") {
		t.Errorf("tick: %+v", s)
	}
	if _, out, errb := hyp("foreman", "can-claim", "-C", r.root); !strings.Contains(out, "stop: hyp foreman run") {
		t.Errorf("can-claim: %q %q", out, errb)
	}
	if _, out, errb := hyp("status", "-C", r.root, "--no-checks"); !strings.Contains(out, "foreman: running (pid 4242)") {
		t.Errorf("status: %q %q", out, errb)
	}
	if f := detectForeman(r.root, "acme-widgets", r.now.Add(time.Minute)); !f.Running || f.PID != 4242 || f.AgeSecs != 60 {
		t.Errorf("next: %+v", f)
	}
}
