package foreman

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/watch"
)

// fakePoll is a CIPoll on a clock that only its beats move, and the GitHub it asks.
type fakePoll struct {
	*CIPoll
	start, now time.Time
	at         map[int]func() // by second from the start, run before that beat

	targets []CITarget
	last    map[string]SnapshotPR
	github  map[int]watch.Snapshot
	rate    CIRate
	cost    int
	err     error // what a read answers
	fullErr error

	asked  map[string][]int // by repository: the seconds it was read at
	fulls  int
	points int
	logged []string
	woken  []string // "second item"
}

const acme = "acme/widgets"

func newFakePoll(targets ...CITarget) *fakePoll {
	start := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	f := &fakePoll{start: start, now: start, at: map[int]func(){}, targets: targets, cost: 1,
		last: map[string]SnapshotPR{}, github: map[int]watch.Snapshot{}, asked: map[string][]int{}}
	for i := range targets {
		f.targets[i].Pushed = start
		f.github[targets[i].PR] = pr(targets[i].PR, targets[i].Head, "queued")
	}
	f.CIPoll = &CIPoll{
		Interval: time.Minute,
		Now:      func() time.Time { return f.now },
		Targets:  func() ([]CITarget, error) { return f.targets, nil },
		Last:     func(item string) (SnapshotPR, bool) { p, ok := f.last[item]; return p, ok },
		Save:     func(p SnapshotPR) error { f.last[p.Item] = p; return nil },
		Read: func(_ context.Context, repo string, prs []int) (CIReading, error) {
			f.asked[repo] = append(f.asked[repo], f.sec())
			f.points += f.cost
			got := CIReading{PRs: map[int]watch.Snapshot{}, Cost: f.cost, Rate: f.rate}
			for _, n := range prs {
				got.PRs[n] = f.github[n]
			}
			return got, f.err
		},
		Full: func(_ context.Context, _ string, n int) (watch.Snapshot, CIRate, error) {
			f.fulls++
			f.points += fullReadCost
			return f.github[n], f.rate, f.fullErr
		},
		Log: func(s string) { f.logged = append(f.logged, s) },
	}
	return f
}

func (f *fakePoll) sec() int { return int(f.now.Sub(f.start) / time.Second) }

// run beats until the second to.
func (f *fakePoll) run(to int) {
	for f.sec() < to {
		f.now = f.now.Add(CIPollBeat)
		if fn := f.at[f.sec()]; fn != nil {
			fn()
		}
		f.step(context.Background())
		for _, item := range f.Changed() {
			f.woken = append(f.woken, fmt.Sprint(f.sec(), " ", item))
		}
	}
}

// between is how many times acme was read in (from, to] seconds.
func (f *fakePoll) between(from, to int) int {
	n := 0
	for _, s := range f.asked[acme] {
		if s > from && s <= to {
			n++
		}
	}
	return n
}

func (f *fakePoll) wantLogs(t *testing.T, part string, want int) {
	t.Helper()
	n := 0
	for _, s := range f.logged {
		if strings.Contains(s, part) {
			n++
		}
	}
	if n != want {
		t.Errorf("%d log lines with %q, want %d: %q", n, part, want, f.logged)
	}
}

// pr is an open pull request with one check for each state: queued, in_progress, or a conclusion.
func pr(n int, head string, states ...string) watch.Snapshot {
	s := watch.Snapshot{Repo: acme, Number: n, State: "open", Head: head, Base: "main", Mergeable: "mergeable"}
	for i, st := range states {
		c := watch.Check{Name: fmt.Sprint("check", i), Source: "check_run", Status: st}
		if st != "queued" && st != "in_progress" {
			c.Status, c.Conclusion = "completed", st
		}
		s.Checks = append(s.Checks, c)
	}
	return s
}

func target(item string, n int) CITarget { return CITarget{Item: item, Repo: acme, PR: n, Head: "aaa"} }

func TestCIPollSlowsAsTheRunGoesOnAndLeavesTheRestToTheTick(t *testing.T) {
	f := newFakePoll(target("A", 7))
	f.run(3600)
	for _, w := range []struct{ from, to, want int }{
		{0, 240, 24}, {240, 600, 18}, {600, 1200, 20}, {1210, 3600, 0},
	} {
		if n := f.between(w.from, w.to); n < w.want-1 || n > w.want+1 {
			t.Errorf("%d reads from %d s to %d s, want about %d", n, w.from, w.to, w.want)
		}
	}
	if len(f.logged) != 0 || len(f.woken) != 0 {
		t.Errorf("log %q, woken %q: want neither for polls that saw no change", f.logged, f.woken)
	}
}

// With ticks further apart the poll goes on at its slowest pace; one as often as it, or no
// pull request, leaves it nothing to do.
func TestCIPollIsNeverMoreThanTheIntervalLeavesIt(t *testing.T) {
	f := newFakePoll(target("A", 7))
	f.Interval = 5 * time.Minute
	f.run(3600)
	if n := f.between(1300, 3600); n < 36 || n > 39 {
		t.Errorf("%d reads in the last 2300 s, want about 38", n)
	}
	f = newFakePoll(target("A", 7))
	f.Interval = 10 * time.Second
	f.run(600)
	g := newFakePoll()
	g.run(600)
	if len(f.asked)+len(g.asked) != 0 {
		t.Errorf("reads: %v with a tick every 10 s, %v with no pull request", f.asked, g.asked)
	}
}

func TestCIPollIsFastAgainAfterAPushAndWhenChecksBegin(t *testing.T) {
	f := newFakePoll(target("A", 7))
	f.at[1500] = func() {
		f.targets[0].Head, f.targets[0].Pushed = "bbb", f.now // GitHub still answers with aaa for a while
	}
	f.at[1530] = func() { f.github[7] = pr(7, "bbb", "queued") }
	f.at[3000] = func() { // a tick sees the run begin
		f.github[7] = pr(7, "bbb", "in_progress")
		f.last["A"] = SnapshotPRFrom("A", watch.Verdict{Verdict: watch.Pending, PR: 7, State: "open", Head: "bbb", Counted: 1, Pending: []string{"check0"}}, f.now)
	}
	f.run(3100)
	if a, b, c := f.between(1210, 1498), f.between(1498, 1600), f.between(3000, 3100); a != 0 || b < 9 || c < 8 {
		t.Errorf("reads: %d before the push, %d and %d in the 100 s after the push and the start", a, b, c)
	}
}

func TestCIPollNamesALaneOnceForEachNewVerdict(t *testing.T) {
	f := newFakePoll(target("A", 7), target("B", 8))
	f.at[100] = func() { f.github[7] = pr(7, "aaa", "failure", "in_progress") }
	f.at[130] = func() { f.github[7] = pr(7, "aaa", "failure", "failure") } // more of the same
	f.at[200] = func() { f.github[8] = pr(8, "aaa", "success") }
	f.at[300] = func() { s := pr(8, "aaa", "success"); s.Mergeable = "conflicting"; f.github[8] = s }
	f.at[340] = func() { s := pr(8, "aaa", "success"); s.Mergeable = "unknown"; f.github[8] = s } // no news
	f.at[400] = func() { f.targets[1].Head, f.targets[1].Pushed = "ccc", f.now; f.github[8] = pr(8, "ccc", "success") }
	f.at[500] = func() { s := pr(8, "ccc", "success"); s.State = "merged"; f.github[8] = s }
	f.run(700)
	var at []int
	var items string
	for _, w := range f.woken {
		var s int
		var item string
		fmt.Sscan(w, &s, &item)
		at, items = append(at, s), items+item
	}
	if items != "ABBBB" {
		t.Fatalf("woken %q, want A once (red) and B four times (green, conflict, green, merged)", f.woken)
	}
	for i, happened := range []int{100, 200, 300, 400, 500} {
		if late := at[i] - happened; late < 0 || late > 32 {
			t.Errorf("woken %d s after what happened at %d", late, happened)
		}
	}
	if f.last["B"].State != "merged" || f.between(540, 700) != 0 {
		t.Errorf("a merged pull request is still read: %+v", f.last["B"])
	}
	f.wantLogs(t, "looking at its lane now", 5)
}

// A tick that saw the verdict first leaves the poll nothing to tell.
func TestCIPollIsQuietAboutWhatATickSaw(t *testing.T) {
	f := newFakePoll(target("A", 7))
	f.at[32] = func() {
		f.github[7] = pr(7, "aaa", "success")
		f.last["A"] = SnapshotPRFrom("A", watch.Evaluate(f.github[7], watch.Limits{}, watch.Since{}, f.now), f.now)
	}
	f.run(300)
	if len(f.woken) != 0 || f.between(32, 300) < 8 || f.between(32, 300) > 9 {
		t.Errorf("woken %q, read at %v", f.woken, f.asked)
	}
}

// The failure's reason is the full reading's, read once, and the deadlines are the tick's.
func TestCIPollKeepsWhatOnlyTheTickCanSay(t *testing.T) {
	f := newFakePoll(target("A", 7), target("B", 8))
	late := SnapshotPRFrom("B", watch.Evaluate(f.github[8], watch.Limits{}, watch.Since{Time: f.start}, f.start.Add(time.Minute)), f.start)
	if late.Verdict != watch.NoStart {
		t.Fatal(late.Verdict)
	}
	f.last["B"] = late
	f.at[20] = func() {
		s := pr(7, "aaa", "failure", "in_progress")
		s.Checks[0].NeverStarted = "The job was not started because of a limit"
		f.github[7] = s
	}
	f.run(100)
	a, b := f.last["A"], f.last["B"]
	if f.fulls != 1 || !a.DidNotRun() || a.Verdict != watch.Red {
		t.Errorf("%d full reads, %+v", f.fulls, a)
	}
	if b.Verdict != watch.NoStart || b.Reason != late.Reason || !b.Seen.After(late.Seen) || slices.ContainsFunc(f.woken, func(w string) bool { return strings.HasSuffix(w, "B") }) {
		t.Errorf("past its deadline: %+v, woken %q", b, f.woken)
	}
}

// Without the full reading nothing is kept, and the tick is still asked for, once.
func TestCIPollAsksForATickWhenTheFullReadingFails(t *testing.T) {
	f := newFakePoll(target("A", 7))
	f.fullErr = errors.New("502")
	f.at[20] = func() { f.github[7] = pr(7, "aaa", "failure") }
	f.run(60)
	if len(f.woken) != 1 || f.last["A"].Verdict == watch.Red {
		t.Errorf("woken %q, kept %+v", f.woken, f.last["A"])
	}
}

func TestCIPollSlowsAndStopsAsTheBudgetFalls(t *testing.T) {
	reads := func(left int) (*fakePoll, int) {
		f := newFakePoll(target("A", 7))
		f.rate = CIRate{Limit: 5000, Remaining: left, Reset: f.start.Add(220 * time.Second)}
		f.run(200)
		return f, f.between(20, 200)
	}
	_, usual := reads(4000)
	half, slower := reads(2400)
	if usual < 17 || slower < 8 || slower > 10 {
		t.Errorf("%d reads with 4000 left and %d with 2400", usual, slower)
	}
	half.rate.Remaining = 2500 // it wavers: no news
	half.run(210)
	half.wantLogs(t, "times slower", 1)

	f, n := reads(900)
	if n != 0 {
		t.Errorf("%d reads below the floor", n)
	}
	f.wantLogs(t, "stop until 10:03:40Z", 1)
	f.rate.Remaining, f.rate.Reset = 5000, f.start.Add(time.Hour)
	f.run(300)
	if n := f.between(218, 300); n < 4 {
		t.Errorf("%d reads after the limit was renewed", n)
	}
	f.wantLogs(t, "usual pace", 1)
}

func TestCIPollBacksOffAsGitHubSays(t *testing.T) {
	f := newFakePoll(target("A", 7))
	f.err = &CIRateError{Until: f.start.Add(100 * time.Second), Err: errors.New("429")}
	f.at[98] = func() { f.err = &CIRateError{Err: errors.New("secondary rate limit")} } // and no time told
	f.run(400)
	at := f.asked[acme]
	// Told until 100, then at least a minute, which doubles: 120 s for the second in a row.
	if len(at) < 3 || at[0] != 2 || at[1] != 100 || at[2]-at[1] < 60 || len(at) > 4 {
		t.Errorf("asked at %v", at)
	}
	f.wantLogs(t, "refused a CI poll", 1)
	f.err = nil
	f.run(1000)
	f.wantLogs(t, "work again", 1)
}

func TestCIPollTriesAFailingRepositoryLessOftenAndTheOthersAsBefore(t *testing.T) {
	f := newFakePoll(target("A", 7), CITarget{Item: "B", Repo: "acme/gadgets", PR: 8, Head: "aaa"})
	read := f.Read
	f.Read = func(ctx context.Context, repo string, prs []int) (CIReading, error) {
		got, err := read(ctx, repo, prs)
		if repo != acme {
			err = errors.New("not found")
		}
		return got, err
	}
	f.run(240)
	if bad, good := len(f.asked["acme/gadgets"]), f.between(0, 240); bad > 4 || good < 20 {
		t.Errorf("%d reads of the failing repository, %d of the other", bad, good)
	}
	f.wantLogs(t, "acme/gadgets failed", 1)
}

// The cap holds whatever there is to read: here 16 lanes that never stop pushing, in one
// repository and in 16.
func TestCIPollNeverPassesItsCap(t *testing.T) {
	for _, repos := range []int{1, 16} {
		var ts []CITarget
		for i := range 16 {
			ts = append(ts, CITarget{Item: fmt.Sprint("I", i), Repo: fmt.Sprint("acme/r", i%repos), PR: i + 1, Head: "0"})
		}
		f := newFakePoll(ts...)
		for s := 60; s < 3600; s += 60 {
			f.at[s] = func() {
				for i := range f.targets {
					head := fmt.Sprint(f.sec())
					f.targets[i].Head, f.targets[i].Pushed = head, f.now
					f.github[i+1] = pr(i+1, head, "queued")
				}
			}
		}
		f.run(3600)
		if f.points > ciPollPerHour+ciPollBurst || repos == 1 && f.points > 360 {
			t.Errorf("%d repositories: %d points in an hour", repos, f.points)
		}
		for repo, at := range f.asked {
			if repos == 16 && len(at) < 20 {
				t.Errorf("%s was read %d times: starved", repo, len(at))
			}
		}
	}
}

// A request that hangs ends with the foreman, and is never the loop's to wait for.
func TestCIPollThatHangsEndsWithItsContext(t *testing.T) {
	f := newFakePoll(target("A", 7))
	reading := make(chan struct{})
	f.Read = func(ctx context.Context, _ string, _ []int) (CIReading, error) {
		close(reading)
		<-ctx.Done()
		return CIReading{}, ctx.Err()
	}
	f.Sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.Run(ctx) }()
	<-reading
	if got := f.Changed(); len(got) != 0 { // the loop's call, beside the request
		t.Error(got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the poll outlived its context")
	}
	f.wantLogs(t, "", 0)
}

func TestCIPollPanicLeavesTheForeman(t *testing.T) {
	f := newFakePoll(target("A", 7))
	f.Sleep = func(context.Context, time.Duration) error { return nil }
	f.Read = func(context.Context, string, []int) (CIReading, error) { panic("oops") }
	f.Run(context.Background())
	f.wantLogs(t, "CI polls stopped, the ticks go on: oops", 1)
}

// The loop's side: one look at the lane at once, through the plan, and no tick of all lanes.
func TestLoopLooksAtALaneWhoseVerdictChanged(t *testing.T) {
	f := newFakeLoop(50 * time.Second)
	f.lanes = []LoopLane{{Item: "A"}, {Item: "B"}}
	var changed []string
	f.at[20] = func() { changed = []string{"A", "gone"} }
	f.Changed = func() []string { c := changed; changed = nil; return c }
	var before int
	f.at[21] = func() { before = len(f.acts) }
	f.run(t)
	if got := strings.Join(f.acts, ","); got != "plan A,plan B,plan A" || len(f.ticks) != 1 || before > 3 {
		t.Fatalf("acts %q, ticks at %v", got, f.ticks)
	}
}

// A closed lane is followed by one tick, which shows its item as it is now and fills its slot.
func TestLoopTicksSoonAfterALaneIsClosed(t *testing.T) {
	f := newFakeLoop(50 * time.Second)
	f.lanes = []LoopLane{{Item: "A"}}
	f.steps["A"] = []Step{{Item: "A", Action: ActNone}, {Item: "A", Action: ActClose, Ops: []Op{hypOp("lane", "done", "A")}}}
	merged := true
	f.Changed = func() []string {
		if f.now.Sub(f.start) >= 20*time.Second && merged {
			merged = false
			return []string{"A"}
		}
		return nil
	}
	f.run(t)
	if want := []int{0, 30}; !slices.Equal(f.ticks, want) {
		t.Fatalf("ticks at %v, want %v", f.ticks, want)
	}
}
