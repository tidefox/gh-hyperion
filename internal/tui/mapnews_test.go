package tui

import (
	"strconv"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// factory is a state directory as the foreman and the lanes' commands leave it, step by step, and
// the UI that reads it through the view builder, a second at a time.
type factory struct {
	t     *testing.T
	jr    *journal.Journal
	now   time.Time
	items []foreman.SnapshotItem
	m     Model
}

// newFactory has n lanes in review and an item merged earlier in the day.
func newFactory(t *testing.T, n, w, h int) *factory {
	t.Helper()
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &factory{t: t, jr: jr, now: draftNow}
	jr.Now = func() time.Time { return f.now }
	f.items = append(f.items, foreman.SnapshotItem{ID: "PVTI_1", Ref: "acme/widgets#1", Kind: board.KindIssue, Title: "Show stock", Status: board.InProgress, Lane: "9"})
	f.write("PVTI_1", lanerec.KindClaim, map[string]any{"lane": "9"})
	for i := range n {
		id := "PVTI_" + strconv.Itoa(50+i)
		f.items = append(f.items, foreman.SnapshotItem{ID: id, Ref: "acme/widgets#" + strconv.Itoa(50+i), Kind: board.KindIssue, Title: "Item " + id, Status: board.InReview, Lane: strconv.Itoa(1 + i)})
		f.write(id, lanerec.KindClaim, map[string]any{"lane": strconv.Itoa(1 + i)})
		f.write(id, lanerec.KindReview, nil)
	}
	f.closed("PVTI_1", true)
	f.board("PVTI_1", board.Done, "")

	o := draftOptions(t)
	o.Now = func() time.Time { return f.now }
	o.Source, o.Lanes = view.NewLoader(view.Options{Root: jr.Root, Project: "acme-widgets"}), LaneLogs(jr.Root, "acme-widgets")
	f.m = New(o)
	t.Cleanup(f.m.Close)
	f.m.chart.on, f.m.chart.motion.on = true, true
	f.m = send(f.m, tea.WindowSizeMsg{Width: w, Height: h})
	f.reads()
	return f
}

func (f *factory) write(id, kind string, fields map[string]any) {
	f.t.Helper()
	if _, err := f.jr.Append("acme-widgets", id, kind, fields); err != nil {
		f.t.Fatal(err)
	}
}

// board is what the next status read finds there.
func (f *factory) board(id, status, lane string) {
	f.t.Helper()
	for i := range f.items {
		if f.items[i].ID == id {
			f.items[i].Status, f.items[i].Lane = status, lane
		}
	}
	err := foreman.WriteSnapshot(f.jr, foreman.Snapshot{Version: foreman.SnapshotVersion, Project: "acme-widgets", Taken: f.now, Items: f.items})
	if err != nil {
		f.t.Fatal(err)
	}
}

// closed is the end of `hyp lane done`, of a merged pull request or of one that was not.
func (f *factory) closed(id string, merged bool) {
	fields := map[string]any{}
	if merged {
		fields["status"] = board.Done
	}
	f.write(id, lanerec.KindClose, fields)
}

// reads is the clock's next second, and the messages it brings.
func (f *factory) reads() {
	f.t.Helper()
	f.now = f.now.Add(time.Second)
	f.m = send(f.m, f.m.reload()())
	if cmd := f.m.pollRows(); cmd != nil {
		f.m = talkDeliver(f.m, cmd)
	}
}

func (f *factory) rams(want ...string) {
	f.t.Helper()
	rams := f.m.chart.motion.rams
	if len(rams) != len(want) {
		f.t.Errorf("%d rams, not %d", len(rams), len(want))
	}
	for _, id := range want {
		if _, ok := rams[id]; !ok {
			f.t.Errorf("%s does not ram the pile", id)
		}
	}
}

// The board says Done before the lane's close is journaled: GitHub moves a closed issue's item
// itself, and the foreman moves it before `hyp lane done`. For those reads the item is not on the
// map at all.
func TestAMergeThatLeavesTheMapFirstRams(t *testing.T) {
	f := newFactory(t, 2, 200, 50)
	from := mapCardOf(t, f.m, "PVTI_50")
	f.now = f.now.Add(50 * time.Second)
	f.board("PVTI_50", board.Done, "1")
	for range 9 {
		f.reads()
		if _, on := f.m.mapLaid(f.m.mainWidth()).find("PVTI_50"); on {
			t.Fatal("it is on the map with no close journaled: this test shows nothing")
		}
	}
	f.rams()
	f.closed("PVTI_50", true)
	f.reads()
	f.rams("PVTI_50")
	if r := f.m.chart.motion.rams["PVTI_50"]; r.x != from.x || r.y != from.y {
		t.Errorf("it starts from %d,%d, not from its track at %d,%d", r.x, r.y, from.x, from.y)
	}
	f.board("PVTI_50", board.Done, "")
	for range 5 {
		f.reads()
	}
	f.m = send(f.m, frameMsg(f.m.chart.motion.seq))
	f.rams() // over, and not again
}

// The other order: the close is journaled while the snapshot still says In review.
func TestAMergeThatIsClosedFirstRams(t *testing.T) {
	f := newFactory(t, 1, 200, 50)
	f.closed("PVTI_50", true)
	f.reads()
	f.rams()
	f.board("PVTI_50", board.Done, "")
	f.reads()
	f.rams("PVTI_50")
}

func TestTheMergesOfTheDayDoNotRamAtTheStart(t *testing.T) {
	f := newFactory(t, 1, 200, 50)
	if _, on := f.m.mapLaid(f.m.mainWidth()).find("PVTI_1"); !on {
		t.Fatal("nothing was merged today")
	}
	f.rams()
	f.reads()
	f.rams()
}

func TestALaneClosedWithoutAMergeDoesNotRam(t *testing.T) {
	f := newFactory(t, 1, 200, 50)
	f.closed("PVTI_50", false)
	f.board("PVTI_50", board.Done, "")
	f.reads()
	if _, on := f.m.mapLaid(f.m.mainWidth()).find("PVTI_50"); !on {
		t.Fatal("it is not among the day's")
	}
	f.rams()
}

func TestAMergeWaitsForTheMap(t *testing.T) {
	merge := func(f *factory) {
		f.board("PVTI_50", board.Done, "1")
		f.reads()
		f.closed("PVTI_50", true)
		f.reads()
	}
	f := newFactory(t, 1, 200, 50)
	f.m = press(f.m, "b")
	merge(f)
	f.rams()
	f.m = press(f.m, "b")
	f.rams("PVTI_50")
	if r := f.m.chart.motion.rams["PVTI_50"]; !r.at.After(f.now) {
		t.Error("it is off before the eye is on the map")
	}
	f.now = f.now.Add(10 * time.Second)
	f.m = press(send(f.m, frameMsg(f.m.chart.motion.seq)), "b", "b")
	f.rams() // once

	f = newFactory(t, 1, 200, 50)
	f.m = press(f.m, "b")
	merge(f)
	f.now = f.now.Add(newsKept + time.Second)
	f.m = press(f.m, "b")
	f.rams() // that is no news any more
}

// Merged on GitHub in a browser: the terminal has not the focus, and may be hidden.
func TestAMergeIsShownAgainWhenTheFocusComesBack(t *testing.T) {
	f := newFactory(t, 1, 200, 50)
	f.m = send(f.m, tea.BlurMsg{})
	f.board("PVTI_50", board.Done, "")
	f.closed("PVTI_50", true)
	f.reads()
	f.rams("PVTI_50")
	for range 5 {
		f.reads()
	}
	f.m = send(f.m, frameMsg(f.m.chart.motion.seq))
	f.rams()
	f.m = send(f.m, tea.FocusMsg{})
	f.rams("PVTI_50")
	f.now = f.now.Add(10 * time.Second)
	f.m = send(send(f.m, tea.BlurMsg{}), tea.FocusMsg{})
	f.m = send(f.m, frameMsg(f.m.chart.motion.seq))
	f.rams()
}

func TestMergesTogetherRamOneAfterTheOther(t *testing.T) {
	f := newFactory(t, 3, 200, 60)
	f.board("PVTI_50", board.Done, "")
	f.board("PVTI_52", board.Done, "")
	f.closed("PVTI_50", true)
	f.closed("PVTI_52", true)
	f.reads()
	f.rams("PVTI_50", "PVTI_52")
	a, b := f.m.chart.motion.rams["PVTI_50"], f.m.chart.motion.rams["PVTI_52"]
	if d := b.at.Sub(a.at); d != ramApart {
		t.Errorf("the second is off %s after the first", d)
	}
	if c := shownCard(t, f.m, "PVTI_52"); c.x != b.x || c.y != b.y {
		t.Errorf("until then it is at %d,%d, not on its track at %d,%d", c.x, c.y, b.x, b.y)
	}
}

// Zoomed in, the pile is off the screen: the card hits the screen's edge, and goes on.
func TestAMergeIsSeenWhereThePileIsNot(t *testing.T) {
	f := newFactory(t, 2, 160, 40)
	f.m = press(f.m, "+")
	f.m.chart.sel, f.m.chart.x = "PVTI_51", 0
	f.board("PVTI_50", board.Done, "")
	f.closed("PVTI_50", true)
	f.reads()
	f.rams("PVTI_50")
	to := mapCardOf(t, f.m, "PVTI_50")
	w := f.m.mainWidth()
	if to.x < f.m.chart.x+w {
		t.Fatal("the pile is on the screen: this test shows nothing")
	}
	start := f.now
	for _, d := range []time.Duration{0, ramBack, ramHits - time.Millisecond, ramHits} {
		f.now = start.Add(d)
		if c := shownCard(t, f.m, "PVTI_50"); c.x < f.m.chart.x || c.x+c.w > f.m.chart.x+w {
			t.Errorf("after %s it is at %d to %d, the screen at %d to %d", d, c.x, c.x+c.w, f.m.chart.x, f.m.chart.x+w)
		}
	}
	f.now = start.Add(ramFor)
	if c := shownCard(t, f.m, "PVTI_50"); c.x != to.x || c.y != to.y {
		t.Errorf("at rest it is at %d,%d, not %d,%d", c.x, c.y, to.x, to.y)
	}
}

// An item promoted and claimed between two Views was never in the queue.
func TestAClaimNeverSeenReadySendsItsRing(t *testing.T) {
	f := newFactory(t, 1, 200, 50)
	if n := len(f.m.chart.motion.rings); n != 0 {
		t.Fatalf("%d rings at the start", n)
	}
	f.write("PVTI_60", lanerec.KindClaim, map[string]any{"lane": "4"})
	f.items = append(f.items, foreman.SnapshotItem{ID: "PVTI_60", Ref: "acme/widgets#60", Kind: board.KindIssue, Title: "Sort the list", Status: board.InProgress, Lane: "4"})
	f.board("PVTI_60", board.InProgress, "4")
	f.reads()
	if r := f.m.chart.motion.rings; len(r) != 1 || r[0].kind != ringClaimed {
		t.Errorf("the rings are %v", r)
	}
	f.now = f.now.Add(2 * ringFor)
	f.reads()
	f.m = send(f.m, frameMsg(f.m.chart.motion.seq))
	if n := len(f.m.chart.motion.lit); n != 0 {
		t.Errorf("%d engines still burn longer", n)
	}
}
