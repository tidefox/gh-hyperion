package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// merging is the drawings' project once the items named were merged.
func merging(ids ...string) view.View {
	v := running(draftView())
	for _, id := range ids {
		for g := range v.Groups {
			i := slices.IndexFunc(v.Groups[g].Items, func(it view.Item) bool { return it.ID == id })
			if i < 0 {
				continue
			}
			it := v.Groups[g].Items[i]
			it.Status, it.DoneAt, it.Merged = "Done", draftNow, true
			v.Groups[g].Items = slices.Delete(slices.Clone(v.Groups[g].Items), i, i+1)
			v.Columns[5].Items = append([]view.Item{it}, v.Columns[5].Items...)
		}
		v.Lanes = slices.DeleteFunc(slices.Clone(v.Lanes), func(l view.Lane) bool { return l.Item == id })
	}
	return v
}

func shownCard(t *testing.T, m Model, id string) mapCard {
	t.Helper()
	c, ok := m.sceneShown().l.find(id)
	if !ok {
		t.Fatalf("%s is not on the map", id)
	}
	return c
}

func TestAMergedCardRamsThePile(t *testing.T) {
	m, at := liveMap(t, 200, 50, running(draftView()))
	from, top := mapCardOf(t, m, "PVTI_39"), mapCardOf(t, m, "PVTI_38")
	start := *at
	m = send(m, viewMsg{v: merging("PVTI_39"), changed: true})
	to, after := mapCardOf(t, m, "PVTI_39"), mapCardOf(t, m, "PVTI_38")

	*at = start.Add(ramBack)
	if c := shownCard(t, m, "PVTI_39"); c.x != from.x-ramDraws {
		t.Errorf("it drew back to %d from %d", c.x, from.x)
	}
	*at = start.Add(ramHits - time.Millisecond)
	if c := shownCard(t, m, "PVTI_38"); c.y != top.y || c.x != top.x {
		t.Errorf("the pile moved to %d,%d before it was hit", c.x, c.y)
	}
	*at = start.Add(ramHits + 20*time.Millisecond)
	if c := shownCard(t, m, "PVTI_39"); c.x <= to.x {
		t.Errorf("it stopped at %d, no further than its place %d", c.x, to.x)
	}
	*at = start.Add(ramFor)
	if c, d := shownCard(t, m, "PVTI_39"), shownCard(t, m, "PVTI_38"); c.x != to.x || c.y != to.y || d.x != after.x || d.y != after.y || after.y <= top.y {
		t.Errorf("at rest it is at %d,%d and the pile at %d,%d", c.x, c.y, d.x, d.y)
	}
}

func TestSeveralMergesAtOnceComeToRest(t *testing.T) {
	m, at := liveMap(t, 200, 50, running(draftView()))
	start := *at
	m = send(m, viewMsg{v: merging("PVTI_39", "PVTI_42"), changed: true})
	for d := time.Duration(0); d < 2*cheerFor; d += 37 * time.Millisecond {
		*at = start.Add(d)
		for i, l := range strings.Split(m.View().Content, "\n") {
			if n := cells.StringWidth(l); n != 200 {
				t.Fatalf("after %s line %d is %d cells", d, i, n)
			}
		}
		m = send(m, frameMsg(m.chart.motion.seq))
	}
	if n := len(m.chart.motion.rams) + len(m.chart.motion.rings); n > 0 {
		t.Errorf("%d things are still going on", n)
	}
	for _, c := range m.mapLaid(m.mainWidth()).cards {
		if s := shownCard(t, m, c.it.ID); s.x != c.x || s.y != c.y {
			t.Errorf("%s is at %d,%d, not at %d,%d", c.it.ID, s.x, s.y, c.x, c.y)
		}
	}
}

func TestZoomingEndsARam(t *testing.T) {
	m, at := liveMap(t, 200, 50, running(draftView()))
	m = send(m, viewMsg{v: merging("PVTI_39"), changed: true})
	*at = at.Add(ramHits / 2)
	m = press(m, "+")
	if len(m.chart.motion.rams)+len(m.chart.motion.rings) > 0 {
		t.Error("it flies on at places of the other level")
	}
	*at = at.Add(glideZoom)
	if c, to := shownCard(t, m, "PVTI_39"), mapCardOf(t, m, "PVTI_39"); c.x != to.x || c.y != to.y {
		t.Errorf("it is at %d,%d, not %d,%d", c.x, c.y, to.x, to.y)
	}
}

func TestEachKindOfNewsSendsItsRing(t *testing.T) {
	kinds := func(m Model) (out []ringKind) {
		for _, r := range m.chart.motion.rings {
			out = append(out, r.kind)
		}
		return out
	}
	m, _ := liveMap(t, 200, 50, running(draftView()))
	if got := kinds(send(m, viewMsg{v: merging("PVTI_39"), changed: true})); !slices.Equal(got, []ringKind{ringMerged}) {
		t.Errorf("a merge: %v", got)
	}

	v := running(draftView())
	it := v.Groups[1].Items[0]
	it.Status = view.GroupNeedsYou
	v.Groups[1].Items = v.Groups[1].Items[1:]
	v.Groups[0].Items = append(v.Groups[0].Items, it)
	asks := send(m, viewMsg{v: v, changed: true})
	if got := kinds(asks); !slices.Equal(got, []ringKind{ringNeedsYou}) {
		t.Errorf("a question: %v", got)
	}
	if got := kinds(send(asks, viewMsg{v: v, changed: true})); len(got) != 1 {
		t.Errorf("the same question again: %v", got)
	}

	v = running(draftView())
	i := slices.IndexFunc(v.Groups, func(g view.Group) bool { return g.Name == view.GroupReady })
	it = v.Groups[i].Items[0]
	it.Status, it.Lane = "In progress", "5"
	v.Groups[i].Items = v.Groups[i].Items[1:]
	v.Groups[1].Items = append(v.Groups[1].Items, it)
	claimed := send(m, viewMsg{v: v, changed: true})
	if got := kinds(claimed); !slices.Equal(got, []ringKind{ringClaimed}) || len(claimed.chart.motion.lit) != 1 {
		t.Errorf("a claim: %v, %d engines lit", got, len(claimed.chart.motion.lit))
	}
}

// Nothing of it is there with motion off, nor anything but ASCII with the plain marks.
func TestSpaceIsStillWithoutMotion(t *testing.T) {
	m, at := liveMap(t, 200, 50, running(draftView()))
	m.chart.motion.on = false
	was := plain(m)
	*at = at.Add(3 * frameWork)
	has(t, was, nil, []string{"\u2593", "\u2592", "\u2591", "\u25cf \u25cf"})
	m = send(m, viewMsg{v: merging("PVTI_39"), changed: true})
	if mo := m.chart.motion; len(mo.rams)+len(mo.rings) > 0 || m.nextFrame() != nil {
		t.Error("a merge moves something")
	}
}

func TestSpaceInPlainMarksIsASCII(t *testing.T) {
	th, err := NamedTheme("tidefox-blue", PlainGlyphs())
	if err != nil {
		t.Fatal(err)
	}
	m, at := liveMap(t, 200, 50, running(draftView()))
	m.theme = th
	m = send(m, viewMsg{v: merging("PVTI_39"), changed: true})
	start := *at
	for _, d := range []time.Duration{0, ramHits - 50*time.Millisecond, ramHits + 200*time.Millisecond, ramFor, 2 * ramFor} {
		*at = start.Add(d)
		g := mapView{}.lines(m, m.mainWidth())
		for _, r := range strings.Join(g, "") {
			if r > 0x7e && r != '\u2192' {
				t.Fatalf("after %s it draws %q", d, r)
			}
		}
	}
}

func idleView() view.View {
	v := running(draftView())
	for i := range 3 {
		v.Groups[i].Items = nil
	}
	v.Lanes = nil
	return v
}

func TestHyperionCruisesOnlyWhileNoLaneWorks(t *testing.T) {
	during := time.UnixMilli(draftNow.UnixMilli() / cruiseEvery.Milliseconds() * cruiseEvery.Milliseconds()).Add(cruiseFor / 2)
	for name, c := range map[string]struct {
		v    view.View
		at   time.Time
		want bool
	}{
		"idle":    {idleView(), during, true},
		"later":   {idleView(), during.Add(cruiseFor), false},
		"at work": {running(draftView()), during, false},
		"no crew": {func() view.View { v := idleView(); v.Foreman.Run.State = view.ForemanStopped; return v }(), during, false},
	} {
		m, at := liveMap(t, 200, 50, c.v)
		*at = c.at
		if ship := m.shipNow(m.sceneShown(), m.mapRows()); (ship != nil) != c.want {
			t.Errorf("%s: the ship is there: %v", name, ship != nil)
		}
	}
}

// What is short is drawn often, and what goes on for hours is not.
func TestFramesAreFastOnlyForWhatIsShort(t *testing.T) {
	m, at := liveMap(t, 200, 50, running(draftView()))
	start := *at
	m = send(m, viewMsg{v: merging("PVTI_39"), changed: true})
	for d, want := range map[time.Duration]time.Duration{ramHits: frameGlide, ramFor + 100*time.Millisecond: frameRing, ringFor + ramHits + time.Second: frameWork} {
		mo := m.chart.motion
		mo.rings = slices.Clone(mo.rings)
		if got := mo.settle(start.Add(d)); got != want {
			t.Errorf("after %s a frame comes every %s, not %s", d, got, want)
		}
	}
}
