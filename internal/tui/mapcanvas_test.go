package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/opbrief"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// liveMap is the map in movement, on a clock the test sets.
func liveMap(t *testing.T, w, h int, v view.View) (Model, *time.Time) {
	t.Helper()
	at := draftNow
	o := draftOptions(t)
	o.Now = func() time.Time { return at }
	m := do(draftModel(t, w, h, v, o), "M")
	m.chart.motion.on = true
	return m, &at
}

func running(v view.View) view.View {
	v.Foreman.Run = view.ForemanRun{State: view.ForemanRunning, PID: 1, Since: draftNow.Add(-time.Hour)}
	return v
}

func wheelAt(m Model, x, line int, b tea.MouseButton) Model {
	return send(m, tea.MouseWheelMsg{X: x, Y: bodyTop + mapHead + line, Button: b})
}

func TestTheWheelZoomsOnWhatIsUnderThePointer(t *testing.T) {
	for _, id := range []string{"PVTI_41", "PVTI_39", "PVTI_46", "PVTI_38"} {
		m := mapOn(t, 160, 44, draftView())
		c := mapCardOf(t, m, id)
		x, y := c.x-m.chart.x+3, c.y-m.chart.y+1
		for _, b := range []tea.MouseButton{tea.MouseWheelUp, tea.MouseWheelUp, tea.MouseWheelDown, tea.MouseWheelDown, tea.MouseWheelDown, tea.MouseWheelDown} {
			was := m.chart.zoom
			m = wheelAt(m, x, y, b)
			if m.chart.zoom == was {
				t.Fatalf("%s: the wheel left level %d", id, was)
			}
			now := mapCardOf(t, m, id)
			fx, fw := now.focus()
			if px, py := x+m.chart.x, y+m.chart.y; px < fx || px >= fx+fw || py < now.y || py >= now.y+now.h {
				t.Errorf("%s at level %d is at %d,%d %dx%d, the pointer at %d,%d", id, m.chart.zoom, fx, now.y, fw, now.h, px, py)
			}
		}
	}
}

func TestAMapThatFitsIsDraggedToo(t *testing.T) {
	m := mapOn(t, 200, 60, draftView())
	at := leftClick(60, 50)
	m = dragTo(send(m, at), 90, 40)
	if m.chart.x != -30 || m.chart.y != 10 {
		t.Fatalf("dragged to %d, %d", m.chart.x, m.chart.y)
	}
	m = send(send(m, letGo(at)), viewMsg{v: draftView(), changed: true})
	if m.chart.x != -30 || m.chart.y != 10 {
		t.Errorf("it went back to %d, %d", m.chart.x, m.chart.y)
	}
	if m = press(m, "0"); m.chart.x != 0 || m.chart.y != 0 || m.chart.free {
		t.Errorf("0 left it at %d, %d", m.chart.x, m.chart.y)
	}
}

func TestASidewaysWheelMovesTheMap(t *testing.T) {
	m := wheelAt(mapOn(t, 160, 44, draftView()), 5, 5, tea.MouseWheelRight)
	if m.chart.x != panX || m.chart.zoom != zoomCards {
		t.Errorf("at %d, level %d", m.chart.x, m.chart.zoom)
	}
}

func TestAClickLeavesTheMapWhereItIs(t *testing.T) {
	m := send(mapOn(t, 160, 44, draftView()), leftClick(60, 50)) // on nothing
	m = press(m, "L", "L", "L")
	x := m.chart.x
	c := mapCardOf(t, m, "PVTI_44")
	m = send(m, leftClick(c.x+c.w-1-x, bodyTop+mapHead+c.y+1-m.chart.y))
	if m.chart.sel != "PVTI_44" || m.chart.x != x {
		t.Errorf("selected %s, the map went from %d to %d", m.chart.sel, x, m.chart.x)
	}
}

func TestTheSmallMapTakesTheScreenThere(t *testing.T) {
	m := press(mapOn(t, 160, 44, draftView()), "+", "+")
	o, ok := m.overviewOf(m.mapLaid(m.mainWidth()))
	if !ok {
		t.Fatal("there is no small map")
	}
	line := bodyTop + mapHead + o.top
	left := send(m, leftClick(o.left, line))
	right := dragTo(left, o.left+overviewW-1, line)
	if left.chart.x >= right.chart.x || left.chart.sel != m.chart.sel || right.entered() {
		t.Errorf("pressed at its left the map is at %d, dragged to its right at %d", left.chart.x, right.chart.x)
	}
}

func TestEveryLevelFitsItsScreenWhereverTheMapIs(t *testing.T) {
	t.Parallel()
	for _, w := range []int{160, 97, 12} {
		for _, h := range []int{44, 30, 14, 9} {
			m := press(mapOn(t, w, h, draftView()), "-", "-")
			for range 5 {
				for _, k := range []string{"H", "K", "L", "J", "J"} {
					m = press(m, k, k, k, k)
					ls := strings.Split(m.View().Content, "\n")
					if i := slices.IndexFunc(ls, func(l string) bool { return cells.StringWidth(l) != w }); len(ls) != h || i >= 0 {
						t.Fatalf("%dx%d level %d: %d lines, line %d: %q", w, h, m.chart.zoom, len(ls), i, ansi.Strip(ls[max(0, i)]))
					}
				}
				m = press(m, "+")
			}
		}
	}
}

func TestALargeCardHasTheLatestSteps(t *testing.T) {
	m := press(mapOn(t, 160, 44, draftView()), "+")
	if m.chart.zoom != zoomLarge {
		t.Fatalf("level %d", m.chart.zoom)
	}
	has(t, cardText(t, m, "PVTI_41"), []string{"Cart total with coupons", "Running the local verify", "Committed", "Local verify", "#41  lane 1"}, nil)
}

// What moves is at work: a lane in a turn, not one that waits for the operator nor a merged one.
func TestOnlyWhatWorksMoves(t *testing.T) {
	m, at := liveMap(t, 160, 44, running(draftView()))
	card := func(m Model, id string) string {
		c := mapCardOf(t, m, id)
		var out strings.Builder
		for _, l := range strings.Split(plain(m), "\n")[bodyTop+mapHead+c.y-m.chart.y:][:c.h] {
			r := []rune(l)
			out.WriteString(string(r[c.x-m.chart.x:min(len(r), c.x+c.w-m.chart.x)]) + "\n")
		}
		return out.String()
	}
	was := m
	then := map[string]string{}
	for _, id := range []string{"PVTI_41", "PVTI_44", "PVTI_42", "PVTI_39", "PVTI_46"} {
		then[id] = card(was, id)
	}
	*at = at.Add(3 * frameWork)
	for id, s := range then {
		works := id == "PVTI_41" || id == "PVTI_44"
		if moved := card(m, id) != s; moved != works {
			t.Errorf("%s at work is %v, its card moved: %v\n%s", id, works, moved, card(m, id))
		}
	}
}

func TestFramesAreAskedForOnlyWhileTheMapMoves(t *testing.T) {
	wants := func(m Model) bool {
		m.chart.motion.due = false
		return m.nextFrame() != nil
	}
	m, _ := liveMap(t, 160, 44, running(draftView()))
	if !wants(m) {
		t.Error("none with lanes at work")
	}
	for _, k := range []string{"b", "T", "?", "f", "ctrl+p", "enter"} {
		if wants(do(m, k)) {
			t.Errorf("%s: the map is not in front", k)
		}
	}
	m.chart.motion.on = false
	if wants(m) {
		t.Error("with motion off")
	}
	idle := draftView()
	for i := range idle.Groups {
		idle.Groups[i].Items = nil
	}
	idle.Lanes = nil
	if m, _ := liveMap(t, 160, 44, idle); wants(m) {
		t.Error("with no foreman and no lane")
	}

	// One frame is on its way at a time, and an old one asks for no other.
	m, _ = liveMap(t, 160, 44, running(draftView()))
	if m.nextFrame() == nil || m.nextFrame() != nil {
		t.Error("two frames at once")
	}
	if _, cmd := m.Update(frameMsg(m.chart.motion.seq - 1)); cmd != nil {
		t.Error("an old frame asked for another")
	}
}

func TestAMergedCardGlidesToTheBaseBranch(t *testing.T) {
	m, at := liveMap(t, 160, 44, running(draftView()))
	from := mapCardOf(t, m, "PVTI_39")
	v := running(draftView())
	it := v.Groups[0].Items[1]
	it.Status, it.DoneAt, it.Merged = "Done", draftNow, true
	v.Groups[0].Items = v.Groups[0].Items[:1]
	v.Columns[4].Items = v.Groups[0].Items
	v.Columns[5].Items = append([]view.Item{it}, v.Columns[5].Items...)
	v.Lanes = v.Lanes[:3]
	m = send(m, viewMsg{v: v, changed: true})

	to := mapCardOf(t, m, "PVTI_39")
	place := func() mapCard { c, _ := m.sceneShown().l.find("PVTI_39"); return c }
	if c := place(); to.col != mapMerged || c.x != from.x || c.y != from.y {
		t.Fatalf("it starts at %d,%d, was at %d,%d", c.x, c.y, from.x, from.y)
	}
	*at = at.Add((ramBack + ramHits) / 2)
	if c := place(); c.x <= from.x || c.x >= to.x {
		t.Errorf("on its way it is at %d, from %d to %d", c.x, from.x, to.x)
	}
	*at = at.Add(ramFor)
	if c := place(); c.x != to.x || c.y != to.y {
		t.Errorf("it ends at %d,%d, not %d,%d", c.x, c.y, to.x, to.y)
	}
	if !strings.Contains(plain(m), "✦") {
		t.Error("nothing cheers")
	}
	*at = at.Add(cheerFor)
	if strings.Contains(plain(m), "✦") {
		t.Error("it goes on cheering")
	}
}

func TestABurstOfTheWheelIsOneLevel(t *testing.T) {
	m, at := liveMap(t, 160, 44, draftView())
	for range 5 {
		m = wheelAt(m, 40, 10, tea.MouseWheelUp)
	}
	if m.chart.zoom != zoomLarge {
		t.Errorf("five turns at once went to level %d", m.chart.zoom)
	}
	*at = at.Add(zoomEvery)
	if m = wheelAt(m, 40, 10, tea.MouseWheelUp); m.chart.zoom != zoomClose {
		t.Errorf("a later one went to level %d", m.chart.zoom)
	}
}

func TestTheFootSaysWhatHyperionDoes(t *testing.T) {
	quiet := func(v view.View) view.View {
		for i := range v.Groups {
			v.Groups[i].Items = nil
		}
		v.Lanes = nil
		return v
	}
	for name, c := range map[string]struct {
		change func(v *view.View)
		want   string
	}{
		"at work": {func(*view.View) {}, "2 lanes at work, 1 blocked, 1 to review"},
		"halted":  {func(v *view.View) { v.Foreman.Halted = &foreman.Pause{Reason: "a leak"} }, "Halted: a leak. 2 lanes at work"},
		"paused":  {func(v *view.View) { v.Foreman.Paused = &foreman.Pause{} }, "Paused. 2 lanes at work"},
		"stopped": {func(v *view.View) { *v = quiet(*v); v.Foreman.Run.State = view.ForemanStopped }, "The foreman is not running"},
		"ended":   {func(v *view.View) { *v = quiet(*v); v.Foreman.Run.State = view.ForemanEnded }, "ended without a stop"},
		"empty":   {func(v *view.View) { *v = quiet(*v) }, "Nothing is ready to claim"},
		"holding": {func(v *view.View) {
			ready := v.Groups[3].Items
			*v = quiet(*v)
			v.Groups[3].Items = ready
			v.Foreman.Run.NoClaim = &view.NoClaim{Reason: "the quota is ahead of pace"}
		}, "Claims nothing: the quota is ahead of pace"},
	} {
		v := running(draftView())
		c.change(&v)
		m := mapOn(t, 160, 44, v)
		foot := strings.Split(plain(m), "\n")[bodyTop+m.listHeight()-1]
		if !strings.Contains(foot, "Hyperion  "+c.want) && !strings.Contains(foot, c.want) {
			t.Errorf("%s: %q does not say %q", name, foot, c.want)
		}
	}

	v := running(draftView())
	v.Events = []view.Event{{Event: opbrief.Event{Item: "PVTI_41", Kind: view.EventCommitted, Time: draftNow.Add(-2 * time.Minute)}}}
	m := mapOn(t, 160, 44, v)
	has(t, plain(m), []string{"#41 committed  2m ago"}, nil)
	if m = send(m, leftClick(20, bodyTop+m.listHeight()-1)); !m.fm.open {
		t.Error("a click on it did not open the foreman's panel")
	}
}

func TestABarPartsEachTwoColumnsOfTheBoard(t *testing.T) {
	for _, w := range []int{180, 160, 120, 80} {
		m := press(draftModel(t, w, 44, draftView(), draftOptions(t)), "b")
		_, n, cw := m.boardLayout(m.mainWidth())
		if w >= 120 && n != 5 {
			t.Errorf("%d columns show %d of the board's", w, n)
		}
		for y, l := range strings.Split(plain(m), "\n")[bodyTop+1 : bodyTop+m.listHeight()] {
			for i := 1; i < n; i++ {
				if r := []rune(l)[i*(cw+colGap)-1]; r != '│' && r != '┼' {
					t.Fatalf("%d columns, line %d: %q between columns %d and %d", w, y, r, i, i+1)
				}
			}
		}
	}
}

func TestTheVersionIsOnTheScreen(t *testing.T) {
	o := draftOptions(t)
	o.Version = "v9.8.7+abc1234"
	for _, k := range []string{"", "M", "b", "T"} {
		m := draftModel(t, 160, 44, draftView(), o)
		if k != "" {
			m = do(m, k)
		}
		ls := strings.Split(plain(m), "\n")
		if last := ls[len(ls)-1]; !strings.HasSuffix(strings.TrimRight(last, " "), "   "+o.Version) {
			t.Errorf("%q: the bottom line is %q", k, last)
		}
	}
	narrow := draftModel(t, 80, 30, draftView(), o)
	has(t, plain(narrow), nil, []string{o.Version})
	has(t, plain(press(narrow, "?")), []string{"hyperion " + o.Version}, nil)
}
