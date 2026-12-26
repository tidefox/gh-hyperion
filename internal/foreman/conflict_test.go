package foreman

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// simLane is a lane of the simulated project: every one edits CHANGELOG.md, so a merge puts
// each open pull request that lacks it in conflict.
type simLane struct {
	id, slot             string
	pr                   int
	head                 string
	base                 int // how many merges its branch holds
	turnEnds, green      time.Time
	merged, done, closed bool
}

// Three lanes conflict in one file with two more items Ready. Each is woken once, resolves
// against the base as it is when its turn comes, and merges; the new items wait.
func TestLanesInOneFileTakeTurnsAndNothingNewOvertakes(t *testing.T) {
	const project, turn, ci, review = "acme-widgets", 3 * time.Minute, 5 * time.Minute, 3 * time.Minute
	f := newFakeLoop(2 * time.Hour)
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	jr.Now = func() time.Time { return f.now }
	add := func(item, kind string, fields map[string]any) {
		t.Helper()
		if _, err := jr.Append(project, item, kind, fields); err != nil {
			t.Fatal(err)
		}
	}

	merges := 1
	var lanes []*simLane
	var mergedOrder []string
	claimLane := func(id string, base int) *simLane {
		n := len(lanes) + 1
		l := &simLane{id: id, slot: strconv.Itoa(n), pr: 10 + n, head: id + "-1", base: base}
		add(id, lanerec.KindClaim, map[string]any{"lane": l.slot})
		lanes = append(lanes, l)
		return l
	}
	push := func(l *simLane) {
		add(l.id, lanerec.KindPush, map[string]any{"sha": l.head, "pr": l.pr})
		l.green = f.now.Add(ci)
	}
	// The three that the run began with: pushed, and then something else merged.
	for _, id := range []string{"A", "B", "C"} {
		f.now = f.now.Add(time.Second)
		push(claimLane(id, 0))
	}
	find := func(id string) *simLane {
		return lanes[slices.IndexFunc(lanes, func(l *simLane) bool { return l.id == id })]
	}
	world := func() {
		for _, l := range lanes {
			if !l.turnEnds.IsZero() && !f.now.Before(l.turnEnds) {
				l.turnEnds = time.Time{}
				l.head += "+"
			}
			if !l.merged && l.base == merges && !l.green.IsZero() && !f.now.Before(l.green.Add(review)) && Pushed(mustRead(t, jr, project, l.id)) == l.head {
				l.merged, l.base = true, merges+1
				merges++
				mergedOrder = append(mergedOrder, l.id)
			}
		}
	}

	f.Lanes = func(context.Context) ([]LoopLane, error) {
		world()
		var out []LoopLane
		for _, l := range lanes {
			if !l.done {
				out = append(out, LoopLane{Item: l.id, Headless: true})
			}
		}
		return out, nil
	}
	f.TurnRunning = func(item string) (bool, error) { world(); return !find(item).turnEnds.IsZero(), nil }
	f.Plan = func(_ context.Context, item string) (Step, error) {
		world()
		l := find(item)
		entries := mustRead(t, jr, project, item)
		v := watch.Verdict{PR: l.pr, State: "open", Head: Pushed(entries), Verdict: watch.Pending}
		switch {
		case l.merged:
			v.State, v.Verdict = "merged", watch.Merged
		case Pushed(entries) != "" && l.base < merges:
			v.Verdict, v.Kind, v.Reason = watch.Red, watch.KindConflict, "conflicts with main"
		case !l.green.IsZero() && !f.now.Before(l.green):
			v.Verdict = watch.Green
		}
		facts := Facts{
			Item: board.Item{ID: item, Lane: l.slot, Status: board.InProgress}, Local: true, Dir: "root", Worktree: item,
			Entries: entries, Running: !l.turnEnds.IsZero(), Now: f.now, Ahead: 1, Head: l.head, Pushed: Pushed(entries),
		}
		if facts.Pushed != "" {
			facts.PR = &v
			facts.Rewritten = facts.Head != facts.Pushed
			if err := WritePRSeen(jr, project, SnapshotPRFrom(item, v, f.now)); err != nil {
				t.Fatal(err)
			}
		}
		all, err := ConflictLanes(jr, project, f.now)
		if err != nil {
			t.Fatal(err)
		}
		if ahead, files, ok := ConflictAhead(item, all, f.now); ok {
			facts.ConflictAhead = &ConflictWait{On: ahead.Item, Name: ahead.Name, Files: files}
		}
		s := Plan(facts)
		if s.Wait != nil {
			if err := RecordConflictWait(jr, project, item, *s.Wait); err != nil {
				t.Fatal(err)
			}
		}
		return s, nil
	}
	f.Hyp = func(_ context.Context, argv []string) (string, error) {
		last := argv[len(argv)-1]
		switch {
		case argv[0] == "wake-decision":
			_, err := RecordWake(jr, project, argv[len(argv)-2], last, "conflict")
			return "", err
		case argv[0] == "lane" && argv[1] == "done":
			find(last).done = true
			add(last, lanerec.KindClose, nil)
		case argv[0] == "needs-you":
			t.Errorf("needs you: %v", argv)
		}
		return "", nil
	}
	f.Start = func(_ context.Context, argv []string) Proc {
		l := find(argv[2]) // push|rebase -C <worktree>
		if argv[0] == "push" {
			push(l)
			return &fakeProc{done: true}
		}
		add(l.id, lanerec.KindRebaseStarted, map[string]any{"from": l.head})
		if l.base < merges {
			add(l.id, lanerec.KindRebaseFailed, map[string]any{"failure_kind": watch.KindConflict, "from": l.head,
				"onto": strconv.Itoa(merges), "files": "CHANGELOG.md", "reason": "conflicts in CHANGELOG.md"})
			return &fakeProc{done: true, err: errors.New("conflict")}
		}
		add(l.id, lanerec.KindRebase, nil)
		push(l)
		return &fakeProc{done: true}
	}
	// A lane may not fetch: its turn resolves against what the last rebase fetched.
	f.Reopen = func(_ context.Context, item, _ string, _ bool) error {
		l := find(item)
		for _, e := range mustRead(t, jr, project, item) {
			if e.Kind == lanerec.KindRebaseFailed {
				l.base, _ = strconv.Atoi(str(e, "onto"))
			}
		}
		l.turnEnds = f.now.Add(turn)
		return nil
	}
	f.StopTurn = func(string) error { return nil }

	ready := []string{"D", "E"}
	var claimedAfter []int // the merges there had been at each claim
	claiming := &Claiming{
		Now: func() time.Time { return f.now }, Log: f.Loop.Log,
		Slots: func(running int) (int, string, error) { return 5 - running, strings.Join(ready, ","), nil },
		Gate: func(context.Context, int) (ClaimGate, error) {
			return ClaimGate{ClaimDecision: ClaimDecision{Allow: true}}, nil
		},
		Prepare: func(context.Context) *ClaimHold {
			all, err := ConflictLanes(jr, project, f.now)
			if err != nil {
				t.Fatal(err)
			}
			return ConflictClaimHold(all, f.now)
		},
		Claim: func(context.Context) ClaimResult {
			if len(ready) == 0 {
				return ClaimResult{Outcome: ClaimNone, Text: "no item is Ready"}
			}
			claimedAfter = append(claimedAfter, len(mergedOrder))
			l := claimLane(ready[0], merges)
			ready, l.turnEnds = ready[1:], f.now.Add(turn)
			return ClaimResult{Outcome: ClaimMade, Text: l.id}
		},
	}
	claiming.Start(ClaimGate{ClaimDecision: ClaimDecision{Allow: true}}, time.UTC)
	f.Claim, f.Running = claiming, func() int {
		n := 0
		for _, l := range lanes {
			if !l.done {
				n++
			}
		}
		return n
	}
	f.run(t)

	log := strings.Join(f.logged, "\n")
	if len(mergedOrder) != 5 || strings.Join(mergedOrder[:3], "") != "ABC" {
		t.Fatalf("merged %v\n%s", mergedOrder, log)
	}
	for _, id := range []string{"A", "B", "C"} {
		wakes := 0
		for _, e := range mustRead(t, jr, project, id) {
			if e.Kind == lanerec.KindWake {
				wakes++
			}
		}
		if wakes != 1 {
			t.Errorf("lane %s was woken %d times, want once\n%s", id, wakes, log)
		}
	}
	if len(claimedAfter) != 2 || claimedAfter[0] < 3 {
		t.Errorf("claims after %v merges, want both after the three\n%s", claimedAfter, log)
	}
	for _, want := range []string{"waits for lane 1 to resolve its conflict in CHANGELOG.md", "not claiming: waiting for lane 1", "conflict wait over"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
}

func mustRead(t *testing.T, jr *journal.Journal, project, item string) []journal.Entry {
	t.Helper()
	es, err := jr.Read(project, item)
	if err != nil {
		t.Fatal(err)
	}
	return es
}

// The risk: a pull request that waits for the owner stops the claims and the other lanes for
// good, or a lane the foreman cannot wake does.
func TestConflictWaitsEnd(t *testing.T) {
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	entry := func(after time.Duration, kind string, kv ...string) journal.Entry {
		f := map[string]any{}
		for i := 0; i < len(kv); i += 2 {
			f[kv[i]] = kv[i+1]
		}
		return journal.Entry{Time: at.Add(after), Kind: kind, Fields: f}
	}
	failed := entry(time.Minute, lanerec.KindRebaseFailed, "failure_kind", "conflict", "files", "a.go")
	// The first resolved and pushed: its pull request waits for approval.
	first := []journal.Entry{entry(0, lanerec.KindClaim), failed,
		entry(2*time.Minute, lanerec.KindWake, "failure_kind", "conflict"), entry(3*time.Minute, lanerec.KindPush)}
	second := []journal.Entry{entry(time.Second, lanerec.KindClaim), failed,
		entry(3*time.Minute, KindConflictWait, "on", "first")}
	look := func(now time.Duration, a []journal.Entry) (ahead bool, hold *ClaimHold) {
		var all []Conflict
		for item, es := range map[string][]journal.Entry{"first": a, "second": second} {
			if c, ok := ConflictOf(item, es, SnapshotPR{}, at.Add(now)); ok {
				all = append(all, c)
			}
		}
		sortConflicts(all)
		_, _, ahead = ConflictAhead("second", all, at.Add(now))
		return ahead, ConflictClaimHold(all, at.Add(now))
	}
	if ahead, hold := look(10*time.Minute, first); !ahead || hold == nil || !strings.Contains(hold.Reason, "first") {
		t.Fatalf("within the hold: ahead %v, hold %+v", ahead, hold)
	}
	if ahead, hold := look(2*time.Minute+ConflictHold, first); ahead {
		t.Errorf("after the hold the second still waits (claims: %+v)", hold)
	}
	if _, hold := look(3*time.Minute+ConflictHold, first); hold != nil {
		t.Errorf("claims still wait: %+v", hold)
	}
	for name, end := range map[string]journal.Entry{
		"needs you": entry(4*time.Minute, lanerec.KindNeedsYou),
		"closed":    entry(4*time.Minute, lanerec.KindClose),
		"held":      entry(4*time.Minute, KindHold),
	} {
		if ahead, _ := look(5*time.Minute, append(slices.Clone(first), end)); ahead {
			t.Errorf("%s: the second still waits", name)
		}
	}
	// Other files do not wait for one another.
	other := []journal.Entry{entry(0, lanerec.KindClaim), entry(time.Minute, lanerec.KindRebaseFailed, "failure_kind", "conflict", "files", "b.go")}
	if ahead, _ := look(5*time.Minute, other); ahead {
		t.Error("a lane in another file is waited for")
	}
}

// The line on the issue is cut short, so the pull requests come first in it.
func TestUsedConflictWakesNameWhatMerged(t *testing.T) {
	entries := []journal.Entry{{Kind: lanerec.KindClaim}}
	for range MaxWakes {
		entries = append(entries, journal.Entry{Kind: lanerec.KindWake, Fields: map[string]any{"failure_kind": "conflict"}})
	}
	entries = append(entries, journal.Entry{Kind: lanerec.KindRebaseFailed,
		Fields: map[string]any{"failure_kind": "conflict", "from": "h", "reason": "conflicts in a.go"}})
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := Plan(Facts{
		Item: board.Item{ID: "A", Lane: "1", Status: board.InProgress}, Local: true, Entries: entries, Head: "h", Pushed: "h",
		PR:            &watch.Verdict{PR: 7, Verdict: watch.Red, Kind: watch.KindConflict},
		MergedBetween: MergedPulls(jr, "acme-widgets", "feat: one (#12)\nMerge pull request #14 from x\nfix: none\nfeat: own (#7)", time.Time{}, 7),
		ConflictAhead: &ConflictWait{On: "B"}, // no wake is left to wait for
	})
	if s.Action != ActNeedsYou || !strings.HasPrefix(s.Reason, "merged between its conflict wakes: #12, #14; ") {
		t.Fatalf("%+v", s)
	}
}
