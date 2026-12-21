package usage

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// simSnap is the claude pool's reading one minute before at: weekly reset 84h after t0 (so
// the week is half over at t0), the short window 10% used.
func simSnap(at time.Time, weeklyUsed float64) Snapshot {
	seen := at.Add(-time.Minute)
	return makeSnap(at, weeklyUsed, t0.Add(84*time.Hour), seen, 0.1, t0.Add(3*time.Hour), seen)
}

func simLane(item string, at time.Time, weeklyUsed float64) SimLane {
	return SimLane{Project: "acme-widgets", Item: item, ClaimedAt: at, Harness: "claude", Start: simSnap(at, weeklyUsed), HasStart: true}
}

func simPools() []Pool {
	return []Pool{modesPool("")}
}

func simModeOf(t *testing.T, rep SimReport, mode string) SimModeResult {
	t.Helper()
	if len(rep.Pools) != 1 {
		t.Fatalf("pools = %+v", rep.Pools)
	}
	for _, m := range rep.Pools[0].Modes {
		if m.Mode == mode {
			return m
		}
	}
	t.Fatalf("no mode %s in %+v", mode, rep.Pools[0].Modes)
	return SimModeResult{}
}

func verdicts(m SimModeResult) string {
	var out []string
	for _, d := range m.Decisions {
		out = append(out, d.Item+"="+d.Verdict)
	}
	return strings.Join(out, " ")
}

func simBaseLanes() []SimLane {
	a := simLane("a", t0, 0.20)
	b := simLane("b", t0.Add(time.Hour), 0.30)
	b.ClosedAt = t0.Add(90 * time.Minute)
	b.Cost = &LaneCost{Pool: "claude", Windows: map[string]float64{"seven_day": 0.10}}
	c := simLane("c", t0.Add(2*time.Hour), 0.45)
	return []SimLane{a, b, c}
}

func TestSimulateEachModeDecidesEachClaim(t *testing.T) {
	opt := SimOptions{Since: t0.Add(-time.Hour), Loc: time.UTC}
	rep := Simulate(simBaseLanes(), simPools(), nil, opt)
	if rep.Pools[0].Claims != 3 || rep.Pools[0].Window != "seven_day" {
		t.Fatalf("pool = %+v", rep.Pools[0])
	}
	// Gradual, at the pool's 70% share: the pace line is 35% half way through the week.
	// a: 20% + 7% fits. b: a is running, so 30% + 14% does not. c: 45% less b's 10% is 35%,
	// and with a running 35% + 14% does not.
	g := simModeOf(t, rep, ModeGradual)
	if got := verdicts(g); got != "a=allowed b=refused c=refused" || g.Allowed != 1 || g.Refused != 2 {
		t.Fatalf("gradual = %s (%d allowed, %d refused)", got, g.Allowed, g.Refused)
	}
	if g.Target != 0.70 {
		t.Fatalf("gradual target = %v", g.Target)
	}
	if d := g.Decisions[1]; d.Gate != GateWeeklyPace || d.Running != 1 || !strings.Contains(d.Reason, "exceeds") {
		t.Fatalf("b decision = %+v", d)
	}
	// Race at 70% admits all three: c is 45% + 21% for the two lanes running.
	if r := simModeOf(t, rep, ModeRace); verdicts(r) != "a=allowed b=allowed c=allowed" || r.Refused != 0 {
		t.Fatalf("race = %s", verdicts(r))
	}
	// Off refuses every claim, and says which gate did.
	o := simModeOf(t, rep, ModeOff)
	if verdicts(o) != "a=refused b=refused c=refused" || o.Decisions[0].Gate != GateOff || o.Target != 0 {
		t.Fatalf("off = %s, %+v", verdicts(o), o.Decisions[0])
	}
}

func TestSimulateRaceAtATarget(t *testing.T) {
	opt := SimOptions{Since: t0.Add(-time.Hour), Target: 0.5, Loc: time.UTC}
	rep := Simulate(simBaseLanes(), simPools(), nil, opt)
	// c is 45% + 21% for a and b running: past 50%.
	r := simModeOf(t, rep, ModeRace)
	if verdicts(r) != "a=allowed b=allowed c=refused" || r.Target != 0.5 {
		t.Fatalf("race at 50%% = %s, target %v", verdicts(r), r.Target)
	}
	if d := r.Decisions[2]; d.Gate != GateRace || d.Limit != 0.5 || !strings.Contains(d.Reason, "exceeds 50.0% target") {
		t.Fatalf("c decision = %+v", d)
	}
}

func TestSimulateTakesRefusedLanesOffTheCurve(t *testing.T) {
	now := simSnap(t0.Add(3*time.Hour), 0.50)
	opt := SimOptions{Since: t0.Add(-time.Hour), Loc: time.UTC}
	rep := Simulate(simBaseLanes(), simPools(), map[string]Snapshot{"claude": now}, opt)
	g := simModeOf(t, rep, ModeGradual)
	// Readings: the three claims, then the current snapshot. b was refused with a measured
	// cost of 10%, c with the predicted 7% (c has none measured); both come off later readings.
	want := []struct{ actual, simulated float64 }{{0.20, 0.20}, {0.30, 0.30}, {0.45, 0.35}, {0.50, 0.33}}
	if len(g.Curve) != len(want) {
		t.Fatalf("curve = %+v", g.Curve)
	}
	for i, w := range want {
		if c := g.Curve[i]; !near(c.Actual, w.actual) || !near(c.Simulated, w.simulated) {
			t.Errorf("point %d = %+v, want actual %v simulated %v", i, c, w.actual, w.simulated)
		}
	}
	if !near(g.Avoided, 0.17) {
		t.Errorf("avoided = %v, want 0.17", g.Avoided)
	}
	// Off: every claim refused, so the later readings lose every lane before them.
	o := simModeOf(t, rep, ModeOff)
	if c := o.Curve[3]; !near(c.Simulated, 0.50-0.07-0.10-0.07) {
		t.Errorf("off, last point = %+v", c)
	}
	// Race admits all, so its curve is the readings as they were.
	for _, c := range simModeOf(t, rep, ModeRace).Curve {
		if !near(c.Actual, c.Simulated) {
			t.Errorf("race point %+v differs from the reading", c)
		}
	}
}

func near(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }

func TestSimulateRefusedLaneIsNotRunning(t *testing.T) {
	// a is refused by off-style pace (used far over the line); b then sees nothing running.
	a := simLane("a", t0, 0.40)
	b := simLane("b", t0.Add(time.Minute), 0.20)
	rep := Simulate([]SimLane{a, b}, simPools(), nil, SimOptions{Since: t0.Add(-time.Hour), Loc: time.UTC})
	g := simModeOf(t, rep, ModeGradual)
	if verdicts(g) != "a=refused b=allowed" || g.Decisions[1].Running != 0 {
		t.Fatalf("gradual = %s, %+v", verdicts(g), g.Decisions)
	}
	// In race at 70% both run, so b is decided with a running.
	if r := simModeOf(t, rep, ModeRace); r.Decisions[1].Running != 1 {
		t.Fatalf("race b running = %d", r.Decisions[1].Running)
	}
}

func TestSimulateLearnsCostsOnlyFromLanesThatClosedBefore(t *testing.T) {
	// Three finished lanes of one Size and model cost 20% each. A later claim of that Size is
	// predicted at 20%, not 7%, so 20% + 20% = 40% is past the 35% line.
	var lanes []SimLane
	for i, item := range []string{"x", "y", "z"} {
		at := t0.Add(-time.Duration(30-i) * time.Hour)
		l := simLane(item, at, 0.0)
		l.Size, l.Model = "M", "claude-sonnet-5-5"
		l.ClosedAt = at.Add(time.Hour)
		l.Cost = &LaneCost{Pool: "claude", Model: "claude-sonnet-5-5", Size: "M", Windows: map[string]float64{"seven_day": 0.20, "five_hour": 0.02}}
		lanes = append(lanes, l)
	}
	next := simLane("next", t0, 0.20)
	next.Size, next.Model = "M", "claude-sonnet-5-5"
	lanes = append(lanes, next)
	opt := SimOptions{Since: t0.Add(-48 * time.Hour), Loc: time.UTC}
	rep := Simulate(lanes, simPools(), nil, opt)
	g := simModeOf(t, rep, ModeGradual)
	last := g.Decisions[len(g.Decisions)-1]
	if last.Item != "next" || last.Verdict != SimRefused || !near(last.Cost, 0.20) {
		t.Fatalf("next = %+v", last)
	}
	// The same claim when the three lanes close only after it: nothing to learn from yet, so
	// it is predicted at the pool's 7%: with those three still running, four lanes cost 28%.
	for i := 0; i < 3; i++ {
		lanes[i].ClosedAt = t0.Add(time.Hour)
	}
	g = simModeOf(t, Simulate(lanes, simPools(), nil, opt), ModeGradual)
	if last := g.Decisions[len(g.Decisions)-1]; last.Running != 3 || !near(last.Cost, 0.28) {
		t.Fatalf("next before the lanes closed = %+v", last)
	}
}

func TestSimulateSkipsAClaimWithNoReading(t *testing.T) {
	bare := SimLane{Project: "acme-widgets", Item: "bare", ClaimedAt: t0, Harness: "claude"}
	other := SimLane{Project: "acme-widgets", Item: "other", ClaimedAt: t0, Harness: "agy"}
	rep := Simulate([]SimLane{bare, other, simLane("a", t0, 0.2)}, simPools(), nil, SimOptions{Since: t0.Add(-time.Hour), Loc: time.UTC})
	if len(rep.Skipped) != 1 || rep.Skipped[0].Item != "bare" || !strings.Contains(rep.Skipped[0].Reason, "no usage reading") {
		t.Fatalf("skipped = %+v", rep.Skipped)
	}
	if rep.Pools[0].Claims != 2 || len(simModeOf(t, rep, ModeOff).Decisions) != 1 {
		t.Fatalf("pool = %+v", rep.Pools[0])
	}
}

func TestSimulateOnlyDecidesClaimsInRange(t *testing.T) {
	old := simLane("old", t0.Add(-72*time.Hour), 0.1)
	opt := SimOptions{Since: t0.Add(-time.Hour), Until: t0.Add(30 * time.Minute), Loc: time.UTC}
	late := simLane("late", t0.Add(time.Hour), 0.2)
	rep := Simulate([]SimLane{old, simLane("a", t0, 0.20), late}, simPools(), nil, opt)
	if g := simModeOf(t, rep, ModeGradual); verdicts(g) != "a=allowed" {
		t.Fatalf("gradual = %s", verdicts(g))
	}
	// The old lane never closed, so it is still running when a is decided.
	if g := simModeOf(t, rep, ModeGradual); g.Decisions[0].Running != 1 {
		t.Fatalf("running = %d", g.Decisions[0].Running)
	}
}

func TestSimulateShortWindowMode(t *testing.T) {
	// The short window: reset 3h out means 40% elapsed; race at 30% of it refuses 25% + 7%.
	l := simLane("a", t0, 0.0)
	l.Start = makeSnap(t0, 0.0, t0.Add(84*time.Hour), t0.Add(-time.Minute), 0.25, t0.Add(3*time.Hour), t0.Add(-time.Minute))
	rep := Simulate([]SimLane{l}, simPools(), nil, SimOptions{Since: t0.Add(-time.Hour), Window: WindowShort, Target: 0.30, Loc: time.UTC})
	r := simModeOf(t, rep, ModeRace)
	if rep.Pools[0].Window != "five_hour" || verdicts(r) != "a=refused" || r.Decisions[0].Gate != GateRace {
		t.Fatalf("race = %s, %+v (window %s)", verdicts(r), r.Decisions, rep.Pools[0].Window)
	}
}

func TestSimulateHonoursTheSchedule(t *testing.T) {
	p := modesPool("[pools.claude.schedule]\nstart = \"20:00\"\nend = \"23:00\"\n")
	rep := Simulate([]SimLane{simLane("a", t0, 0.2)}, []Pool{p}, nil, SimOptions{Since: t0.Add(-time.Hour), Loc: time.UTC})
	g := simModeOf(t, rep, ModeRace)
	if verdicts(g) != "a=refused" || g.Decisions[0].Gate != GateSchedule {
		t.Fatalf("race outside hours = %s, %+v", verdicts(g), g.Decisions)
	}
}

func TestSimulateIgnoresShadowAndConfiguredMode(t *testing.T) {
	// A pool set to off in shadow still replays under every mode.
	p := modesPool("mode = \"off\"\nshadow = true\n")
	rep := Simulate([]SimLane{simLane("a", t0, 0.2)}, []Pool{p}, nil, SimOptions{Since: t0.Add(-time.Hour), Loc: time.UTC})
	if g := simModeOf(t, rep, ModeGradual); verdicts(g) != "a=allowed" {
		t.Fatalf("gradual = %s", verdicts(g))
	}
}

func appendJournal(t *testing.T, jr *journal.Journal, item, kind string, at time.Time, fields map[string]any) {
	t.Helper()
	jr.Now = func() time.Time { return at }
	if _, err := jr.Append("acme-widgets", item, kind, fields); err != nil {
		t.Fatal(err)
	}
}

func simStateRoot(t *testing.T) (string, *journal.Journal) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "hyperion")
	return root, &journal.Journal{Root: root}
}

func TestReadSimLanesReadsClaimsClosesAndCosts(t *testing.T) {
	root, jr := simStateRoot(t)
	claim := func(item string, at time.Time, used float64) map[string]any {
		return map[string]any{"harness": "claude", "model": "claude-sonnet-5-5", "size": "M", "usage": simSnap(at, used)}
	}
	// i1 closes with a measured cost; i2's claim is taken back; i3 is closed by force; i4 is
	// still open; i5 is claimed again with no close between.
	appendJournal(t, jr, "i1", lanerec.KindClaim, t0, claim("i1", t0, 0.20))
	appendJournal(t, jr, "i1", lanerec.KindClose, t0.Add(time.Hour), map[string]any{
		"status": "Done",
		"usage":  simSnap(t0.Add(time.Hour), 0.26),
		"cost":   LaneCost{Pool: "claude", Windows: map[string]float64{"seven_day": 0.06}},
	})
	appendJournal(t, jr, "i2", lanerec.KindClaim, t0, claim("i2", t0, 0.2))
	appendJournal(t, jr, "i2", lanerec.KindClaimAborted, t0, nil)
	appendJournal(t, jr, "i3", lanerec.KindClaim, t0, claim("i3", t0, 0.2))
	appendJournal(t, jr, "i3", lanerec.KindClose, t0.Add(time.Hour), map[string]any{"forced": true})
	appendJournal(t, jr, "i4", lanerec.KindClaim, t0.Add(time.Minute), claim("i4", t0, 0.2))
	appendJournal(t, jr, "i5", lanerec.KindClaim, t0.Add(2*time.Minute), claim("i5", t0, 0.2))
	appendJournal(t, jr, "i5", lanerec.KindClaim, t0.Add(3*time.Minute), claim("i5", t0, 0.2))
	// The host journal's pace entries are not lanes.
	appendJournal(t, jr, "pace", KindPace, t0, map[string]any{"pool": "claude"})

	lanes, err := ReadSimLanes(root)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range lanes {
		got = append(got, l.Item)
	}
	if strings.Join(got, ",") != "i1,i3,i4,i5,i5" {
		t.Fatalf("lanes = %v", got)
	}
	i1 := lanes[0]
	if i1.Cost == nil || i1.Cost.Windows["seven_day"] != 0.06 || !i1.HasEnd || !i1.ClosedAt.Equal(t0.Add(time.Hour)) ||
		!i1.HasStart || i1.Start.Pool != "claude" || i1.Size != "M" || i1.Model != "claude-sonnet-5-5" {
		t.Fatalf("i1 = %+v", i1)
	}
	if i3 := lanes[1]; i3.Cost != nil || i3.ClosedAt.IsZero() {
		t.Fatalf("i3 = %+v", i3)
	}
	if i4 := lanes[2]; !i4.ClosedAt.IsZero() {
		t.Fatalf("i4 is still open, got %+v", i4)
	}
	if first := lanes[3]; !first.ClosedAt.Equal(t0.Add(3 * time.Minute)) {
		t.Fatalf("first i5 ended at %v, want the second claim", first.ClosedAt)
	}
	if none, err := ReadSimLanes(filepath.Join(root, "missing")); err != nil || none != nil {
		t.Fatalf("missing root = %v, %v", none, err)
	}
}

// tree lists every file under dir with its size and modification time.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		out = append(out, p+" "+info.Mode().String()+" "+info.ModTime().String()+" "+strconv.FormatInt(info.Size(), 10))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

func TestSimulateHostReadsJournalsAndWritesNothing(t *testing.T) {
	root, jr := simStateRoot(t)
	appendJournal(t, jr, "i1", lanerec.KindClaim, t0, map[string]any{"harness": "claude", "usage": simSnap(t0, 0.20)})
	appendJournal(t, jr, "i2", lanerec.KindClaim, t0.Add(time.Hour), map[string]any{"harness": "claude", "usage": simSnap(t0.Add(time.Hour), 0.30)})
	cur := simSnap(t0.Add(2*time.Hour), 0.40)
	if err := Write(root, "claude", cur.Windows); err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseConfig([]byte("[pools.claude]\nharness = \"claude\"\nweekly_share = 0.70\nwindow_reserve = 0.20\n[pools.idle]\nharness = \"agy\"\nweekly_share = 0.5\nwindow_reserve = 0.2\n"), "pools.toml")
	if err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	opt := SimOptions{Since: t0.Add(-time.Hour), Until: t0.Add(2 * time.Hour), Loc: time.UTC}
	rep, err := SimulateHost(root, cfg, "", opt)
	if err != nil {
		t.Fatal(err)
	}
	if after := tree(t, root); after != before {
		t.Fatalf("the replay changed the state directory:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	// Only the pool with claims is reported; i1 fits the line and i2 does not.
	if len(rep.Pools) != 1 || rep.Pools[0].Pool != "claude" {
		t.Fatalf("pools = %+v", rep.Pools)
	}
	g := simModeOf(t, rep, ModeGradual)
	if verdicts(g) != "i1=allowed i2=refused" {
		t.Fatalf("gradual = %s", verdicts(g))
	}
	// The curve ends at the pool's current snapshot.
	if last := g.Curve[len(g.Curve)-1]; !near(last.Actual, 0.40) || !near(last.Simulated, 0.40-0.07) {
		t.Fatalf("last point = %+v", last)
	}
	// Naming a pool that is not configured is an error that lists the ones that are.
	if _, err := SimulateHost(root, cfg, "nope", opt); err == nil || !strings.Contains(err.Error(), "claude, idle") {
		t.Fatalf("unknown pool error = %v", err)
	}
	// Naming a pool with no claims still reports it, with no decisions.
	idle, err := SimulateHost(root, cfg, "idle", opt)
	if err != nil || len(idle.Pools) != 1 || idle.Pools[0].Claims != 0 {
		t.Fatalf("idle = %+v, %v", idle, err)
	}
}

func TestSimulateHostReportsClaimsOnPoolsNotConfigured(t *testing.T) {
	root, jr := simStateRoot(t)
	s := simSnap(t0, 0.2)
	s.Pool = "gone"
	appendJournal(t, jr, "i1", lanerec.KindClaim, t0, map[string]any{"harness": "other", "usage": s})
	cfg, err := ParseConfig([]byte("[pools.claude]\nharness = \"claude\"\nweekly_share = 0.70\nwindow_reserve = 0.20\n"), "pools.toml")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := SimulateHost(root, cfg, "", SimOptions{Since: t0.Add(-time.Hour), Until: t0.Add(time.Hour), Loc: time.UTC})
	if err != nil || len(rep.Skipped) != 1 || !strings.Contains(rep.Skipped[0].Reason, `pool "gone" is not in pools.toml`) {
		t.Fatalf("report = %+v, %v", rep, err)
	}
}
