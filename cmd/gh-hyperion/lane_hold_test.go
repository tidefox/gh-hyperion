package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/hook"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

const holdItem = "PVTI_claim0102"

// fakePanes stands in for Rex: the panes it was asked to close, and the error it answers.
type fakePanes struct {
	closed []string
	err    error
}

func stubPanes(t *testing.T) *fakePanes {
	t.Helper()
	f := &fakePanes{}
	old := closeLanePane
	closeLanePane = func(_ context.Context, item string) error {
		if f.err != nil {
			return f.err
		}
		f.closed = append(f.closed, item)
		return nil
	}
	t.Cleanup(func() { closeLanePane = old })
	return f
}

// kinds lists the journal's kinds from the latest claim on.
func holdKinds(t *testing.T, e *laneEnvT) []string {
	t.Helper()
	es, err := e.jr.Read("acme-widgets", holdItem)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, en := range foreman.Run(es) {
		switch en.Kind {
		case foreman.KindHold, foreman.KindRelease, foreman.KindStop, lane.KindClose:
			out = append(out, en.Kind)
		}
	}
	return out
}

func sameKinds(got []string, want ...string) bool {
	return strings.Join(got, ",") == strings.Join(want, ",")
}

func TestLaneHoldStopsTheForemanActingOnTheLane(t *testing.T) {
	e := newLaneEnv(t)
	// A turn that ended with no commit goes to Needs you.
	e.beat(t, hook.Beat{Event: "Stop"})

	code, out, errb := hyp("lane", "hold", "-C", e.root, holdItem)
	if code != 0 {
		t.Fatalf("hold: code %d, out %q, stderr %q", code, out, errb)
	}
	if got := holdKinds(t, e); !sameKinds(got, foreman.KindHold) {
		t.Fatalf("journal = %v, want one hold", got)
	}
	if s := e.tick(t, "alive", "done\n"); s.Action != "none" || !strings.Contains(s.Reason, "held") || len(s.Ops) != 0 {
		t.Fatalf("a held lane: %+v", s)
	}
	// A dead pane would be reopened; a held one is left.
	if s := e.tick(t, "missing", ""); s.Action != "none" || len(s.Ops) != 0 {
		t.Fatalf("a held lane with no pane: %+v", s)
	}
	code, out, errb = hyp("status", "-C", e.root, "--no-checks")
	if code != 0 || !strings.Contains(out, "held") {
		t.Fatalf("status shows no hold: code %d, out %q, stderr %q", code, out, errb)
	}

	if code, out, errb = hyp("lane", "release", "-C", e.root, holdItem); code != 0 {
		t.Fatalf("release: code %d, out %q, stderr %q", code, out, errb)
	}
	if got := holdKinds(t, e); !sameKinds(got, foreman.KindHold, foreman.KindRelease) {
		t.Fatalf("journal = %v", got)
	}
	if s := e.tick(t, "alive", "done\n"); s.Action != "needs-you" || s.Kind != "no_commits" {
		t.Fatalf("after the release, normal ticks: %+v", s)
	}
	if code, out, _ = hyp("status", "-C", e.root, "--no-checks"); code != 0 || strings.Contains(out, "held") {
		t.Fatalf("status still shows a hold: %q", out)
	}
}

func TestLaneHoldAndReleaseAreIdempotent(t *testing.T) {
	e := newLaneEnv(t)
	// Releasing a lane that is not held changes nothing.
	if code, out, errb := hyp("lane", "release", "-C", e.root, holdItem); code != 0 || !strings.Contains(out, "not held") {
		t.Fatalf("release of a free lane: code %d, out %q, stderr %q", code, out, errb)
	}
	for i := 0; i < 2; i++ {
		if code, out, errb := hyp("lane", "hold", "-C", e.root, holdItem); code != 0 {
			t.Fatalf("hold %d: code %d, out %q, stderr %q", i, code, out, errb)
		} else if i == 1 && !strings.Contains(out, "already held") {
			t.Errorf("second hold says %q", out)
		}
	}
	if got := holdKinds(t, e); !sameKinds(got, foreman.KindHold) {
		t.Fatalf("two holds journaled %v, want one", got)
	}
	for i := 0; i < 2; i++ {
		if code, out, errb := hyp("lane", "release", "-C", e.root, holdItem); code != 0 {
			t.Fatalf("release %d: code %d, out %q, stderr %q", i, code, out, errb)
		}
	}
	if got := holdKinds(t, e); !sameKinds(got, foreman.KindHold, foreman.KindRelease) {
		t.Fatalf("journal = %v", got)
	}
}

func TestLaneHoldJSON(t *testing.T) {
	e := newLaneEnv(t)
	var res struct {
		Item    string
		Held    bool
		Changed bool
	}
	code, out, errb := hyp("lane", "hold", "-C", e.root, "--json", holdItem)
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || res.Item != holdItem || !res.Held || !res.Changed {
		t.Fatalf("hold: code %d, out %q, stderr %q", code, out, errb)
	}
	code, out, errb = hyp("lane", "hold", "-C", e.root, "--json", holdItem)
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || !res.Held || res.Changed {
		t.Fatalf("hold again: code %d, out %q, stderr %q", code, out, errb)
	}
}

func TestLaneHoldReleaseAndStopRefuse(t *testing.T) {
	e := newLaneEnv(t)
	panes := stubPanes(t)
	for _, verb := range []string{"hold", "release", "stop"} {
		for _, c := range []struct {
			name string
			args []string
			code int
			want string
		}{
			{"an item with no lane", []string{"-C", e.root, "PVTI_claim0103"}, 1, "no running lane"},
			{"an unknown item", []string{"-C", e.root, "PVTI_nope"}, 1, "PVTI_nope"},
			{"no item", []string{"-C", e.root}, 2, "usage"},
			{"two items", []string{"-C", e.root, holdItem, "PVTI_claim0103"}, 2, "usage"},
			// A lane does not hold, release or stop itself or another lane.
			{"a lane's own worktree", []string{"-C", e.info.Worktree, holdItem}, 1, "a lane does not"},
		} {
			code, out, errb := hyp(append([]string{"lane", verb}, c.args...)...)
			if code != c.code || !strings.Contains(errb, c.want) || out != "" {
				t.Errorf("%s, %s: code %d, out %q, stderr %q", verb, c.name, code, out, errb)
			}
		}
	}
	if got := holdKinds(t, e); len(got) != 0 {
		t.Errorf("a refusal journaled %v", got)
	}
	if len(panes.closed) != 0 {
		t.Errorf("a refusal closed panes %v", panes.closed)
	}
	if _, freed := e.s.Last("ClearField"); freed {
		t.Errorf("a refusal freed the slot")
	}
}

func TestLaneHoldRefusesALaneThatIsNoMore(t *testing.T) {
	e := newLaneEnv(t)
	stubPanes(t)
	if code, out, errb := hyp("lane", "stop", "-C", e.root, holdItem); code != 0 {
		t.Fatalf("stop: code %d, out %q, stderr %q", code, out, errb)
	}
	for _, verb := range []string{"hold", "release", "stop"} {
		if code, _, errb := hyp("lane", verb, "-C", e.root, holdItem); code != 1 || !strings.Contains(errb, "no running lane") {
			t.Errorf("%s of a stopped lane: code %d, stderr %q", verb, code, errb)
		}
	}
}

func TestLaneHoldRefusesAnOperatorRunLane(t *testing.T) {
	e := newClaimEnv(t, claimAdapter, "claim-items.json", writeOps)
	if code, _, errb := hyp("claim", "-C", e.root, "--self", "--harness", "claude-code", "--model", "claude-sonnet-5-5"); code != 0 {
		t.Fatalf("claim: code %d, stderr %q", code, errb)
	}
	code, out, errb := hyp("lane", "hold", "-C", e.root, holdItem)
	if code != 1 || out != "" || !strings.Contains(errb, "operator-run") {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
	if es, _ := e.jr.Read("acme-widgets", holdItem); len(es) == 0 {
		t.Fatal("no journal")
	} else if es[len(es)-1].Kind == foreman.KindHold {
		t.Error("the hold was journaled")
	}
}

func stopped(t *testing.T, e *laneEnvT, to string) {
	t.Helper()
	panes := stubPanes(t)
	before := statusWrites(e.s)
	args := []string{"lane", "stop", "-C", e.root}
	want := "opt_ready"
	if to != "" {
		args = append(args, "--to", to)
		want = "opt_" + strings.ToLower(to)
	}
	code, out, errb := hyp(append(args, holdItem)...)
	if code != 0 {
		t.Fatalf("stop: code %d, out %q, stderr %q", code, out, errb)
	}
	if len(panes.closed) != 1 || panes.closed[0] != holdItem {
		t.Errorf("panes closed = %v", panes.closed)
	}
	if got := statusWrites(e.s); got != before+1 {
		t.Fatalf("Status writes = %d, want %d; board calls: %v", got, before+1, e.s.Ops())
	}
	if set, _ := e.s.Last("SetStatus"); set.Vars["item"] != holdItem || set.Vars["option"] != want {
		t.Errorf("SetStatus vars = %v, want the item moved to %s", set.Vars, want)
	}
	if _, freed := e.s.Last("ClearField"); !freed {
		t.Errorf("the slot was not freed; board calls: %v", e.s.Ops())
	}
}

func TestLaneStopKeepsTheWorktreeAndBranchAndReturnsTheItem(t *testing.T) {
	e := newLaneEnv(t)
	e.commit(t)
	stopped(t, e, "")

	if _, err := os.Stat(e.info.Worktree); err != nil {
		t.Errorf("the worktree is gone: %v", err)
	}
	if !(lane.Repo{Dir: e.root}).BranchExists(context.Background(), e.info.Branch) {
		t.Error("the branch is gone")
	}
	es, _ := e.jr.Read("acme-widgets", holdItem)
	n := len(es)
	if n < 2 || es[n-2].Kind != foreman.KindStop || es[n-1].Kind != lane.KindClose {
		t.Fatalf("journal ends with %+v, want a stop and a close", es[n-2:])
	}
	if es[n-2].Fields["to"] != "Ready" || es[n-2].Fields["worktree"] != e.info.Worktree || es[n-2].Fields["branch"] != e.info.Branch {
		t.Errorf("stop entry = %+v", es[n-2].Fields)
	}
	if es[n-1].Fields["stopped"] != true || es[n-1].Fields["branch_deleted"] != false {
		t.Errorf("close entry = %+v", es[n-1].Fields)
	}
	if _, err := lanerec.ReadState(e.jr, "acme-widgets", holdItem); err == nil {
		t.Error("the lane's record is still in the state directory")
	}
	// The hooks in the kept worktree find no lane.
	if _, err := lanerec.FindState(e.jr, e.info.Worktree); !errors.Is(err, lanerec.ErrNoLane) {
		t.Errorf("the worktree still names a lane: %v", err)
	}
}

func TestLaneStopToInbox(t *testing.T) {
	e := newLaneEnv(t)
	stopped(t, e, "Inbox")
	es, _ := e.jr.Read("acme-widgets", holdItem)
	if es[len(es)-2].Fields["to"] != "Inbox" {
		t.Errorf("stop entry = %+v", es[len(es)-2].Fields)
	}
}

func TestLaneStopEndsAHeldLane(t *testing.T) {
	e := newLaneEnv(t)
	if code, _, errb := hyp("lane", "hold", "-C", e.root, holdItem); code != 0 {
		t.Fatalf("hold: %q", errb)
	}
	stopped(t, e, "")
	// The hold ended with the run: a later claim of the item starts free.
	es, _ := e.jr.Read("acme-widgets", holdItem)
	if foreman.Held(append(es, journal.Entry{Kind: lane.KindClaim})) {
		t.Error("a new claim starts held")
	}
}

func TestLaneStopRefusesOtherStatuses(t *testing.T) {
	e := newLaneEnv(t)
	panes := stubPanes(t)
	before := statusWrites(e.s)
	for _, to := range []string{"Done", "In progress", "Needs you", "nowhere", ""} {
		code, _, errb := hyp("lane", "stop", "-C", e.root, "--to", to, holdItem)
		if code != 2 || !strings.Contains(errb, "--to") {
			t.Errorf("--to %q: code %d, stderr %q", to, code, errb)
		}
	}
	if len(panes.closed) != 0 || statusWrites(e.s) != before {
		t.Errorf("a refused stop changed something: panes %v, board %v", panes.closed, e.s.Ops())
	}
}

// The risk: the lane's session is still running when its slot is freed. A pane that cannot be
// looked up or closed stops the whole command, and nothing is changed.
func TestLaneStopChangesNothingWhenThePaneCannotBeClosed(t *testing.T) {
	e := newLaneEnv(t)
	panes := stubPanes(t)
	panes.err = errors.New("rex block close failed")
	before := statusWrites(e.s)

	code, out, errb := hyp("lane", "stop", "-C", e.root, holdItem)
	if code != 1 || out != "" || !strings.Contains(errb, "rex block close failed") {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errb)
	}
	if got := holdKinds(t, e); len(got) != 0 {
		t.Errorf("journaled %v", got)
	}
	if _, freed := e.s.Last("ClearField"); freed || statusWrites(e.s) != before {
		t.Errorf("the board changed: %v", e.s.Ops())
	}
	if _, err := lanerec.ReadState(e.jr, "acme-widgets", holdItem); err != nil {
		t.Errorf("the lane's record is gone: %v", err)
	}
	// Once the pane can be closed, the same command finishes.
	panes.err = nil
	if code, _, errb = hyp("lane", "stop", "-C", e.root, holdItem); code != 0 {
		t.Fatalf("second stop: code %d, stderr %q", code, errb)
	}
}
