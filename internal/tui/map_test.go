package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// mapOn is the drawings' project on the map.
func mapOn(t *testing.T, w, h int, v view.View) Model {
	t.Helper()
	return do(draftModel(t, w, h, v, draftOptions(t)), "M")
}

func mapCardOf(t *testing.T, m Model, id string) mapCard {
	t.Helper()
	c, ok := m.mapLaid(m.mainWidth()).find(id)
	if !ok {
		t.Fatalf("%s is not on the map", id)
	}
	return c
}

func TestGoldenMap(t *testing.T) {
	for _, s := range [][2]int{{160, 44}, {80, 30}} {
		var got strings.Builder
		for _, l := range strings.Split(plain(mapOn(t, s[0], s[1], draftView())), "\n") {
			got.WriteString(strings.TrimRight(l, " ") + "\n")
		}
		path := filepath.Join("testdata", fmt.Sprintf("map_%d.txt", s[0]))
		if *update {
			if err := os.WriteFile(path, []byte(got.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if want, err := os.ReadFile(path); err != nil || got.String() != string(want) {
			t.Errorf("%d columns differ from %s (%v):\n%s", s[0], path, err, got.String())
		}
	}
}

func TestACardStandsWhereItsLaneIs(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	for id, col := range map[string]int{"PVTI_45": mapQueue, "PVTI_44": mapBuilding, "PVTI_41": mapChecks, "PVTI_42": mapYou, "PVTI_39": mapYou, "PVTI_38": mapMerged} {
		if c := mapCardOf(t, m, id); c.col != col {
			t.Errorf("%s is in column %d, not %d", id, c.col, col)
		}
	}
	at := mapCardOf(t, m, "PVTI_44")
	f := m.facts["PVTI_44"]
	f.step, f.pathKnown = stepCI, true
	m.facts["PVTI_44"] = f
	if c := mapCardOf(t, m, "PVTI_44"); c.col != mapChecks || c.y != at.y {
		t.Errorf("pushed, it went from column %d line %d to column %d line %d: it keeps its track", at.col, at.y, c.col, c.y)
	}
}

func TestAFailedStepIsNamedOnTheCard(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	f := m.facts["PVTI_44"]
	f.step, f.failed, f.pathKnown = stepCI, true, true
	m.facts["PVTI_44"] = f
	has(t, plain(m), []string{"CI failed"}, nil)
}

func TestTheReaderSaysWhereEachLaneIs(t *testing.T) {
	jr, _ := streamState(t, lanerec.RunnerHeadless)
	for _, e := range []struct {
		kind   string
		fields map[string]any
	}{{lanerec.KindClaim, nil}, {lanerec.KindVerifyPassed, map[string]any{"sha": "3f2a91c"}}, {lanerec.KindPush, map[string]any{"sha": "3f2a91c"}}} {
		if _, err := jr.Append("acme-widgets", streamItem, e.kind, e.fields); err != nil {
			t.Fatal(err)
		}
	}
	m := openStream(t, 160, jr)
	m.busy = false // the read that the first View started was not run here
	m = send(m, m.pollRows()())
	if f := m.facts[streamItem]; !f.pathKnown || f.step != stepCI || f.failed {
		t.Errorf("the lane is at step %d, failed %v, known %v; it was pushed", f.step, f.failed, f.pathKnown)
	}
}

func TestArrowsReachEveryCardOfTheMap(t *testing.T) {
	for _, w := range []int{160, 80} {
		m := mapOn(t, w, 30, draftView())
		all := m.mapLaid(m.mainWidth()).cards
		seen := map[string]bool{}
		var walk func(m Model)
		walk = func(m Model) {
			if seen[m.chart.sel] {
				return
			}
			seen[m.chart.sel] = true
			c := mapCardOf(t, m, m.chart.sel)
			if x, y := c.x-m.chart.x, c.y-m.chart.y; x < 0 || x+c.w > m.mainWidth() || y < 0 || y+c.h > m.listHeight()-mapHead {
				t.Errorf("%d columns: %s is selected and off the screen", w, m.chart.sel)
			}
			for _, k := range []string{"up", "down", "left", "right"} {
				walk(press(m, k))
			}
		}
		walk(m)
		if len(seen) != len(all) {
			t.Errorf("%d columns: the arrows reach %d of %d cards", w, len(seen), len(all))
		}
	}
}

func TestTheMapOpensALaneAndIsGoneBackTo(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	m.chart.sel = "PVTI_41"
	m = do(m, "enter")
	if !m.reading() || m.pane.log.item != "PVTI_41" {
		t.Fatalf("enter opened no conversation:\n%s", plain(m))
	}
	if m = do(m, "esc"); !m.onMap() || m.entered() || m.chart.sel != "PVTI_41" {
		t.Errorf("esc did not go back to the map on the same item")
	}
	for _, k := range []string{"b", "T"} {
		if m = do(m, k); m.onMap() {
			t.Fatalf("%s left the map in front", k)
		}
		if m = do(m, k); !m.onMap() {
			t.Errorf("%s twice did not come back to the map", k)
		}
	}
	if m = do(m, "M"); m.onMap() || selectedID(t, m) != "PVTI_41" {
		t.Errorf("M went to the lanes on %s", selectedID(t, m))
	}
}

func TestTheConductorGoesBackToTheMap(t *testing.T) {
	m := do(mapOn(t, 160, 44, draftView()), "c")
	if m.onMap() || !m.talk.focus {
		t.Fatalf("c opened no conversation:\n%s", plain(m))
	}
	for range 3 { // out of the text box, then out of the conversation
		if m.talk.focus {
			m = do(m, "esc")
		}
	}
	if !m.onMap() || m.chart.sel != "PVTI_42" {
		t.Errorf("esc did not go back to the map:\n%s", plain(m))
	}
}

func TestNextThatNeedsYouOnTheMap(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	first := m.chart.sel
	m = press(m, "n")
	if it, _ := m.Selected(); !m.onMap() || it.ID == first || it.Status != view.GroupNeedsYou {
		t.Errorf("n went from %s to %s", first, it.ID)
	}
}

func TestAClickOnTheMapSelectsThenOpens(t *testing.T) {
	m := mapOn(t, 80, 30, draftView())
	m = press(m, "left") // the map is scrolled: a click is counted from there
	c := mapCardOf(t, m, "PVTI_41")
	at := leftClick(c.x-m.chart.x+3, bodyTop+mapHead+c.y-m.chart.y+1)
	m.chart.sel = "PVTI_42"
	if m = send(m, at); m.chart.sel != "PVTI_41" || m.entered() {
		t.Fatalf("a click selected %s", m.chart.sel)
	}
	if m = send(m, letGo(at)); m.entered() {
		t.Error("letting go of the click that selected opened the lane")
	}
	if m = send(send(m, at), letGo(at)); !m.entered() {
		t.Error("a second click did not open the lane")
	}
}

func letGo(at tea.MouseClickMsg) tea.MouseReleaseMsg { return tea.MouseReleaseMsg(at) }

func TestTheTopLineOpensTheMap(t *testing.T) {
	m := draftModel(t, 160, 44, draftView(), draftOptions(t))
	x := strings.Index(topOf(m), " Map ")
	if m = send(m, tea.MouseClickMsg{X: x + 2, Y: 0, Button: tea.MouseLeft}); !m.onMap() {
		t.Fatal("a click on Map did not open it")
	}
	x = len([]rune(topOf(m)[:strings.Index(topOf(m), " Lanes ")]))
	if m = send(m, tea.MouseClickMsg{X: x + 2, Y: 0, Button: tea.MouseLeft}); m.onMap() {
		t.Error("a click on Lanes left the map in front")
	}
}

func TestAnEmptyMapSaysSo(t *testing.T) {
	v := testView()
	for i := range v.Groups {
		v.Groups[i].Items = nil
	}
	v.Groups[4].Items = []view.Item{{ID: "PVTI_i1", Title: "an idea", Status: "Inbox"}}
	v.Lanes = nil
	m := press(start(t, 160, 30, v), "M")
	has(t, plain(m), []string{"Nothing is ready", "1 in Inbox", "No lane is running", "Nothing yet"}, nil)
	press(m, "up", "left", "enter", "n") // nothing to choose
}

// What the board says of an item is not to break the map's cells, whatever is in it.
func TestEveryLineOfTheMapFits(t *testing.T) {
	t.Parallel()
	v := draftView()
	titles := []string{"ตะกร้าสินค้าว่างเปล่าน้ำ", "購物車總金額不得低於零元", "family 👨‍👩‍👧‍👦 cart \x1b[31mred", strings.Repeat("long", 30)}
	n := 0
	for _, items := range v.Groups {
		for i := range items.Items {
			items.Items[i].Title = titles[n%len(titles)]
			n++
		}
	}
	for _, w := range []int{200, 160, 121, 97, 80, 41, 12} {
		for _, h := range []int{44, 30, 9} {
			m := mapOn(t, w, h, v)
			for _, k := range []string{"", "left", "left", "down", "right"} {
				if k != "" {
					m = press(m, k)
				}
				ls := strings.Split(m.View().Content, "\n")
				if len(ls) != h {
					t.Fatalf("%dx%d has %d lines", w, h, len(ls))
				}
				if i := slices.IndexFunc(ls, func(l string) bool { return cells.StringWidth(l) != w }); i >= 0 {
					t.Fatalf("%dx%d after %q: line %d is %d cells: %q", w, h, k, i, cells.StringWidth(ls[i]), ansi.Strip(ls[i]))
				}
			}
		}
	}
}

func TestAMergedLaneMovesTheSelectionOn(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	m.chart.sel = "PVTI_gone"
	m = send(m, viewMsg{v: draftView(), changed: true})
	if it, ok := m.Selected(); !ok || it.Status != view.GroupNeedsYou {
		t.Errorf("selected %q", it.ID)
	}
}

func TestACardLeavesOutTheTypeAndScope(t *testing.T) {
	for title, want := range map[string]string{"fix(ui): draw it": "draw it", "feat!: a new way": "a new way",
		"Fix: the cart": "Fix: the cart", "note: ": "note: ", "docs(a, b): both": "both"} {
		if got := shortTitle(title); got != want {
			t.Errorf("%q is drawn as %q, not %q", title, got, want)
		}
	}
}

func TestMapSpent(t *testing.T) {
	m := mapOn(t, 160, 44, draftView())
	it := view.Item{Telemetry: &view.Telemetry{Claimed: draftNow.Add(-3 * time.Minute), CostUSD: .5}, PR: &foreman.SnapshotPR{}}
	if got := m.mapSpent(it); got != "3m  $0.50" {
		t.Errorf("spent %q", got)
	}
}
